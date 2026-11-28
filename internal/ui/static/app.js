// ORBYTE desktop UI. Plain JavaScript; every value from the daemon is
// inserted as text (never as HTML), because tickets and agents write it.
"use strict";

const $ = (id) => document.getElementById(id);
let sessions = [];
let plans = [];
let info = {};
let openId = null;
let screenTimer = null;

// h builds an element: h("div", {class: "x", onclick: fn}, "text", child).
function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
    else if (k === "style") el.style.cssText = v; // CSSOM: allowed by the page's CSP, unlike a style attribute
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const kid of kids.flat()) {
    if (kid === null || kid === undefined || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}

async function api(method, path, body) {
  const opts = { method, headers: {} };
  if (method !== "GET") {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body || {});
  }
  const res = await fetch(path, opts);
  const text = await res.text();
  const data = text ? JSON.parse(text) : {};
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

const store = {
  get(k, d) { try { return localStorage.getItem(k) ?? d; } catch { return d; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch { /* storage unavailable */ } },
};

// ----- derived display -----

const STATUS = {
  starting: ["Starting", ""], working: ["Working", ""], idle: ["Idle, waiting for a task", ""],
  needs_input: ["Needs you", "attn"], exited: ["Agent exited", "bad"], done: ["Stopped", ""],
  pr_open: ["PR open", ""], ci_pending: ["CI running", ""], ci_failed: ["CI failed, sent back to the agent", "bad"],
  pr_ready: ["CI green, ready for review or merge", "good"], merged: ["Merged", "good"],
  merge_conflict: ["Merge conflict, rebase requested", "bad"],
};

function column(s) {
  if (s.status === "merged" || s.terminated) return "done";
  if (s.pr && s.pr.state === "open") return s.status === "pr_ready" ? "ready" : "review";
  if (s.role === "qa") return "qa";
  if (s.role === "review") return "review";
  return "dev";
}

const COLUMNS = [
  ["plan", "Planning", "core"], ["dev", "Dev", "dev"], ["qa", "QA", "qa"], ["review", "Review & CI", "rev"],
  ["ready", "Ready to merge", "ok"], ["done", "Done", "mu"],
];

function roleLetter(r) { return { dev: "D", qa: "Q", review: "R", core: "C" }[r] || "D"; }

function title(s) {
  // QA and Review agents work on a Dev agent's task: show that task.
  if (s.reviewOf) {
    const dev = sessions.find((x) => x.id === s.reviewOf);
    if (dev) return title(dev);
  }
  let t = (s.prompt || "").split("\n")[0];
  t = t.replace(/^Jira ticket [A-Z][A-Z0-9]+-\d+:\s*/, "").replace(/^Review the work of /, "Review: ");
  return t || "(no task)";
}

function fmtTok(n) {
  if (!n) return "0";
  if (n < 1000) return String(n);
  if (n < 1e6) return (n / 1e3).toFixed(1) + "k";
  return (n / 1e6).toFixed(1) + "M";
}

function usageText(u) {
  if (!u || !u.messages) return "No usage reported yet";
  const input = u.input + u.cacheWrite + u.cacheRead;
  return fmtTok(input + u.output) + " tokens · " + fmtTok(input) + " in (" + fmtTok(u.cacheRead) + " from cache) · " + fmtTok(u.output) + " out" +
    (u.models && u.models.length ? " · " + u.models.join(", ") : "");
}

function missionUsage(key) {
  const u = { input: 0, output: 0, cacheWrite: 0, cacheRead: 0, messages: 0, models: [] };
  for (const s of sessions) {
    if (s.mission !== key || !s.usage) continue;
    u.input += s.usage.input; u.output += s.usage.output; u.cacheWrite += s.usage.cacheWrite;
    u.cacheRead += s.usage.cacheRead; u.messages += s.usage.messages;
    for (const m of s.usage.models || []) if (!u.models.includes(m)) u.models.push(m);
  }
  return u;
}

function prLabel(pr) { return (pr.provider === "gitlab" ? "!" : "#") + pr.number; }

function ago(iso) {
  const d = (Date.now() - new Date(iso).getTime()) / 1000;
  if (!isFinite(d) || d < 0) return "";
  if (d < 60) return Math.round(d) + "s";
  if (d < 3600) return Math.round(d / 60) + " min";
  return Math.round(d / 3600) + " h";
}

// ----- rendering -----

function initial(name) { return ((name || "?").trim()[0] || "?").toUpperCase(); }
const ROLE_CLASS = { dev: "r-dev", qa: "r-qa", review: "r-review", core: "r-core" };

// av is an agent's square avatar: its initial on its role's tint.
function av(x, cls) {
  return h("span", { class: "av " + (cls || ROLE_CLASS[x.role] || "r-core"), "aria-hidden": "true" }, x.letter || initial(x.name));
}

// What an agent is doing, in a few words, and whether it is waiting on you.
function doing(s) {
  if (s.status === "needs_input") return { text: "Waiting on you", you: true };
  if (s.status === "pr_ready") return { text: "Ready to merge", you: true };
  if (s.status === "ci_failed") return { text: "Fixing CI", bad: true };
  if (s.status === "merge_conflict") return { text: "Resolving a conflict", bad: true };
  if (s.status === "exited") return { text: "Exited", bad: true };
  if (s.status === "working") return { text: "Working", ok: true };
  if (s.status === "ci_pending") return { text: "CI running", ok: true };
  if (s.status === "starting") return { text: "Starting" };
  return { text: statusLabel(s) };
}

function needItems() {
  const items = [];
  for (const p of plans) if (p.status === "proposed") items.push({ kind: "plan", p, at: p.updatedAt || p.createdAt });
  for (const s of visible()) {
    if (s.terminated) continue;
    if (s.status === "needs_input") items.push({ kind: "agent", s, at: s.activityAt });
    else if (s.status === "pr_ready" && s.pr) items.push({ kind: "merge", s, at: s.activityAt });
  }
  return items.sort((a, b) => new Date(a.at) - new Date(b.at));
}

// Archived agents stay in sessions (their history is still readable) but
// leave the board, the crew and the Needs you list.
function visible() { return sessions.filter((s) => !s.archived); }

let dragId = null, renderPending = false;

function render() {
  // Re-rendering mid-drag would drop the card being dragged.
  if (dragId) { renderPending = true; return; }
  const live = visible().filter((s) => !s.terminated);
  const core = live.find((s) => s.resident);
  const workers = live.filter((s) => s.role !== "core");

  // Crew: Core first, then the workers with what each is doing.
  const crewRow = (x, line) => h("li", {}, h("button", { class: "crew-item" + (x.id === openId ? " on" : ""), type: "button", onclick: () => openDrawer(x.id) },
    av(x),
    h("span", { class: "who" },
      h("span", {}, h("span", { class: "name" }, x.name), h("span", { class: "role" }, x.resident ? "Orchestrator" : x.roleLabel)),
      line)));
  const rows = [];
  if (core) {
    rows.push(crewRow(core, h("span", { class: "line" + (core.status === "needs_input" ? " you" : "") },
      h("span", {}, core.status === "needs_input" ? "Waiting on you" : "Watching " + workers.length + (workers.length === 1 ? " agent" : " agents")))));
  } else {
    rows.push(h("li", {}, h("button", { class: "crew-item", type: "button", id: "core-start", onclick: startCore },
      av({ name: "Core", role: "core" }),
      h("span", { class: "who" }, h("span", {}, h("span", { class: "name" }, "Core"), h("span", { class: "role" }, "Orchestrator")),
        h("span", { class: "line" }, h("span", {}, "Not running · start Core"))))));
  }
  for (const x of workers) {
    const d = doing(x);
    rows.push(crewRow(x, h("span", { class: "line" + (d.you ? " you" : "") },
      h("span", { class: "dot", style: d.you ? "background: var(--acct)" : d.bad ? "background: var(--bad)" : d.ok ? "background: var(--ok)" : "" }),
      h("span", {}, d.text + (x.mission ? " · " + x.mission : "")))));
  }
  $("crew").replaceChildren(...rows);
  if (!workers.length) $("crew").append(h("li", { class: "crew-empty" }, "No agents yet. Plan with Core or start one."));

  // Needs you.
  const needs = needItems();
  $("needs").hidden = !needs.length;
  $("needs-count").textContent = String(needs.length);
  $("needs-oldest").textContent = needs.length ? "Oldest waiting " + ago(needs[0].at) : "";
  $("needs-rows").replaceChildren(...needs.map(needRow));

  const archived = sessions.filter((s) => s.archived).length;
  $("archived-btn").hidden = !archived;
  $("archived-label").textContent = "Archived · " + archived;

  // Board.
  const shown = visible();
  const hasDone = shown.some((x) => column(x) === "done" && x.role !== "core");
  $("board").classList.toggle("with-done", hasDone);
  $("board").replaceChildren(...COLUMNS.filter(([key]) => key !== "done" || hasDone).map(([key, label, color]) => {
    let items;
    if (key === "plan") {
      items = plans.filter((p) => p.status === "drafting" || p.status === "proposed" || p.status === "approved").reverse().map(planCard);
    } else {
      let ss = shown.filter((s) => column(s) === key && s.role !== "core");
      if (key === "done") ss = ss.slice(-12).reverse();
      items = ss.map(card);
    }
    const drop = DROP[key];
    const col = h("section", { class: "col", "aria-label": label, "data-col": key },
      h("div", { class: "col-h" }, h("span", { class: "dot", style: "background: var(--" + color + ")" }), label, h("span", { class: "n" }, String(items.length)),
        key === "done" && items.length ? h("button", { class: "col-act", type: "button", onclick: archiveDone }, "Archive all") : null),
      drop ? h("div", { class: "drop-hint" }, drop.hint) : null,
      items.length ? items : h("div", { class: "empty" }, key === "plan" ? "No plans yet" : "Nothing here"));
    if (drop) wireDrop(col, drop.role);
    return col;
  }));
  if (openId) fillDrawer();
}

function needRow(n) {
  if (n.kind === "plan") {
    const p = n.p;
    return h("div", { class: "needs-row" },
      h("span", { class: "kind" }, av({ name: "Core", role: "core" }), "Plan review"),
      h("div", { class: "what" },
        h("span", {}, "Core split ", h("b", {}, p.summary || p.key), " into " + (p.tasks || []).length + " tasks"),
        h("span", { class: "meta" }, h("span", { class: "mono" }, p.key), " · waiting " + ago(n.at))),
      h("div", { class: "acts" }, h("button", { class: "btn", type: "button", onclick: () => planDialog(p.key) }, "Review plan")));
  }
  const s = n.s;
  if (n.kind === "merge") {
    return h("div", { class: "needs-row" },
      h("span", { class: "kind" }, av({ letter: "✓" }, "r-ok"), "Merge"),
      h("div", { class: "what" },
        h("span", {}, prLabel(s.pr) + " · " + (s.pr.title || title(s))),
        h("span", { class: "meta" }, (s.mission ? h("span", { class: "mono" }, s.mission) : s.name), " · CI passed · waiting " + ago(n.at))),
      h("div", { class: "acts" },
        h("button", { class: "btn", type: "button", onclick: () => openDrawer(s.id) }, "Open mission"),
        h("a", { class: "btn", href: s.pr.url, target: "_blank", rel: "noopener" }, "Merge on " + (s.pr.provider === "gitlab" ? "GitLab" : "GitHub"))));
  }
  const need = needsOf(s);
  return h("div", { class: "needs-row" },
    h("span", { class: "kind" }, av(s), need.permission ? "Permission" : "Question"),
    h("div", { class: "what" },
      h("span", {}, need.why),
      h("span", { class: "meta" }, s.name + (s.mission ? " · " : ""), s.mission ? h("span", { class: "mono" }, s.mission) : null, " · waiting " + ago(n.at))),
    h("div", { class: "acts" }, need.permission
      ? [answerBtn(s, "Escape", "Deny"), answerBtn(s, "1", "Allow once", "btn-p")]
      : [h("button", { class: "btn", type: "button", onclick: () => { openDrawer(s.id); $("d-msg").focus(); } }, "Answer")]));
}

function answerBtn(s, key, label, cls) {
  return h("button", { class: "btn" + (cls ? " " + cls : ""), type: "button",
    onclick: () => act(async () => { await api("POST", `/api/v1/sessions/${s.id}/keys`, { key }); if (openId) pollScreen(); }, label + " sent to " + s.name) }, label);
}

const PLAN_STATE = {
  drafting: ["Core is planning", ""], proposed: ["Plan needs review", "attn"],
  approved: ["Crew at work", ""], done: ["Done", "good"], failed: ["Failed", "bad"], rejected: ["Cancelled", ""],
};

function planCard(p) {
  const [label, tone] = PLAN_STATE[p.status] || [p.status, ""];
  const done = (p.tasks || []).filter((t) => t.status === "done").length;
  return h("button", { class: "card" + (tone === "attn" ? " attn" : ""), type: "button", onclick: () => planDialog(p.key) },
    h("span", { class: "key" }, p.key),
    h("span", { class: "ttl" }, p.summary || p.ticket.split("\n")[0].replace(/^Jira ticket [A-Z][A-Z0-9]+-\d+:\s*/, "")),
    tone === "attn" ? h("span", { class: "tag tag-you" }, h("span", { class: "dot" }), label) : null,
    h("span", { class: "foot" }, av({ name: "Core", role: "core" }),
      h("span", {}, "Core · " + (p.tasks && p.tasks.length ? (p.status === "approved" ? done + " of " + p.tasks.length + " tasks done" : p.tasks.length + " tasks proposed") : label))));
}

function planDialog(key) {
  const p = plans.find((x) => x.key === key);
  if (!p) return;
  const [label] = PLAN_STATE[p.status] || [p.status];
  const rows = (p.tasks || []).map((t) => {
    const agent = t.session ? sessions.find((s) => s.id === t.session) : null;
    return h("li", {},
      av({ letter: roleLetter(t.role), role: t.role }),
      h("div", {},
        h("span", { class: "key" }, t.id + " · " + t.role + " · " + t.status + (t.dependsOn && t.dependsOn.length ? " · after " + t.dependsOn.join(", ") : "") + (agent ? " · " + agent.name : "")),
        h("b", {}, t.title),
        h("span", { class: "meta" }, t.prompt),
        t.note ? h("span", { class: "meta bad-tx" }, t.note) : null));
  });
  const body = [
    h("p", { class: "meta" }, label + (p.revisions ? " · revision " + p.revisions : "") + ((p.skip || []).length ? " · skipping " + p.skip.join(", ") : "") + " · " + usageText(missionUsage(p.key))),
    p.summary ? h("p", {}, p.summary) : h("p", { class: "meta" }, "Core is reading the ticket and the code. The plan appears here when it is ready."),
    rows.length ? h("ul", { class: "issues" }, rows) : null,
  ];
  if (p.status === "proposed" || p.status === "drafting") {
    const fb = h("textarea", { id: "f-feedback", placeholder: "Optional: what Core should change" });
    body.push(field("f-feedback", "Ask Core for changes", fb));
    const hasRole = (r) => (p.tasks || []).some((t) => t.role === r);
    body.push(h("div", { class: "actions" },
      h("button", { class: "btn", type: "button", onclick: () => act(async () => { await api("POST", `/api/v1/plans/${p.key}/revise`, { feedback: fb.value }); closeModal(); }, "Feedback sent to the planner") }, "Send feedback"),
      hasRole("qa") ? h("button", { class: "btn", type: "button", onclick: () => act(async () => { await api("POST", `/api/v1/plans/${p.key}/skip`, { role: "qa" }); closeModal(); }, "QA tasks removed") }, "Skip QA") : null,
      hasRole("review") ? h("button", { class: "btn", type: "button", onclick: () => act(async () => { await api("POST", `/api/v1/plans/${p.key}/skip`, { role: "review" }); closeModal(); }, "Review tasks removed") }, "Skip review") : null,
      h("button", { class: "btn btn-danger", type: "button", onclick: () => act(async () => { await api("POST", `/api/v1/plans/${p.key}/cancel`, {}); closeModal(); }, "Plan cancelled") }, "Cancel plan")));
  }
  modal("Plan " + p.key, body, p.status === "proposed" ? "Approve and start" : "", p.status === "proposed" ? async () => {
    await api("POST", `/api/v1/plans/${p.key}/approve`, {});
    flash("Plan " + p.key + " approved. The crew is starting.");
  } : null);
}

function planStartDialog(issueKey) {
  const repo = h("input", { id: "p-repo", value: store.get("orbyte.repo", ""), placeholder: "/Users/you/code/payments-api", required: true });
  const issue = h("input", { id: "p-issue", value: issueKey || "", placeholder: info.jira ? "PAY-142" : "Jira not configured", disabled: !info.jira });
  const task = h("textarea", { id: "p-task", placeholder: "Describe the work, or add notes for a Jira ticket" });
  const noQA = h("input", { id: "p-noqa", type: "checkbox" });
  const noReview = h("input", { id: "p-noreview", type: "checkbox" });
  modal("Plan with Core", [
    h("p", { class: "meta" }, "A planner reads the ticket and the code, then proposes tasks for Dev, QA and Review. Nothing starts until you approve."),
    field("p-repo", "Repository path", repo), field("p-issue", "Jira ticket", issue), field("p-task", "Task or notes", task),
    h("div", { class: "row" }, h("label", { class: "row", for: "p-noqa" }, noQA, "Skip QA"), h("label", { class: "row", for: "p-noreview" }, noReview, "Skip review")),
  ], "Start planning", async () => {
    const skip = [noQA.checked ? "qa" : "", noReview.checked ? "review" : ""].filter(Boolean);
    const body = { repo: repo.value.trim(), issue: issue.value.trim(), prompt: task.value.trim(), skip };
    if (!body.repo) throw new Error("Enter the repository path.");
    if (!body.issue && !body.prompt) throw new Error("Enter a Jira ticket or describe the work.");
    const p = await api("POST", "/api/v1/plans", body);
    store.set("orbyte.repo", body.repo);
    flash("Core is planning " + p.key);
  });
}

function card(s) {
  const d = doing(s);
  const back = (s.events || []).filter((e) => e.from === "ORBYTE" && /ci|review|conflict/.test(e.kind)).length;
  let tag = null;
  if (s.status === "needs_input") tag = h("span", { class: "tag tag-you" }, h("span", { class: "dot" }), "Waiting on you");
  else if (s.status === "pr_ready") tag = h("span", { class: "tag tag-you" }, h("span", { class: "dot" }), "Waiting on you · merge");
  else if (s.status === "ci_failed") tag = h("span", { class: "tag tag-bad" }, "CI failed · sent back");
  else if (s.status === "merge_conflict") tag = h("span", { class: "tag tag-bad" }, "Merge conflict · rebase asked");
  else if (s.status === "merged") tag = h("span", { class: "tag tag-ok" }, "Merged");
  const pr = s.pr;
  const el = h("button", { class: "card" + (d.you ? " attn" : ""), type: "button", onclick: () => openDrawer(s.id),
    draggable: s.role === "dev" && !s.terminated ? "true" : null, title: s.role === "dev" && !s.terminated ? "Drag onto QA or Review & CI to hand it over" : null },
    h("span", { class: "key" }, (s.mission || s.name) + (pr ? " · " + (pr.provider === "gitlab" ? "MR " : "PR ") + prLabel(pr) : "")),
    h("span", { class: "ttl" }, title(s)),
    tag,
    s.status === "needs_input" && s.attention ? h("span", { class: "why" }, s.attention) : null,
    s.watch && s.watch.held ? h("span", { class: "why" }, s.watch.held) : null,
    s.watch && s.watch.problem ? h("span", { class: "why bad-tx" }, "Not watching the PR: " + s.watch.problem) : null,
    pr && pr.state === "open" ? h("span", { class: "checks-row" },
      h("span", { class: pr.ci === "passing" ? "ok-tx" : pr.ci === "failing" ? "bad-tx" : "" }, (pr.ci === "passing" ? "✓ " : pr.ci === "failing" ? "✕ " : "") + "CI " + (pr.ci === "none" ? "none" : pr.ci)),
      back ? h("span", { class: "meta" }, "Sent back " + back + "×") : null) : null,
    h("span", { class: "foot" }, av(s), h("span", {}, s.name + " · " + d.text.toLowerCase() + (s.activityAt ? " · " + ago(s.activityAt) : ""))));
  if (el.draggable) {
    el.addEventListener("dragstart", (e) => {
      dragId = s.id;
      e.dataTransfer.effectAllowed = "copy";
      e.dataTransfer.setData("text/plain", s.name);
      el.classList.add("dragging");
      $("board").classList.add("dragging");
      for (const c of $("board").querySelectorAll(".col")) c.classList.toggle("drop-ok", !!DROP[c.dataset.col]);
    });
    el.addEventListener("dragend", endDrag);
  }
  return el;
}

// Dropping a Dev card on QA or Review & CI hands its work over, like
// "Hand to QA" and "Start review" in the mission's menu.
const DROP = {
  qa: { role: "qa", hint: "Drop to hand to QA" },
  review: { role: "review", hint: "Drop to start a review" },
};

function endDrag() {
  dragId = null;
  const b = $("board");
  b.classList.remove("dragging");
  for (const c of b.querySelectorAll(".col")) c.classList.remove("drop-ok", "drop-over");
  for (const c of b.querySelectorAll(".card.dragging")) c.classList.remove("dragging");
  if (renderPending) { renderPending = false; render(); }
}

function wireDrop(col, role) {
  col.addEventListener("dragover", (e) => {
    if (!dragId) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "copy";
    col.classList.add("drop-over");
  });
  col.addEventListener("dragleave", (e) => { if (!col.contains(e.relatedTarget)) col.classList.remove("drop-over"); });
  col.addEventListener("drop", (e) => {
    e.preventDefault();
    const id = dragId;
    endDrag();
    if (id) handOver(id, role);
  });
}

function handOver(id, role) {
  const s = sessions.find((x) => x.id === id);
  if (!s) return;
  const what = role === "qa" ? "QA" : "a review";
  const go = async () => {
    const x = await api("POST", `/api/v1/sessions/${s.id}/handoff`, { role });
    flash(x.name + " (" + x.roleLabel + ") picked up " + (s.mission || s.name + "'s work"));
  };
  if (s.status === "working" || s.status === "starting") {
    modal("Hand " + s.name + "'s work to " + what + "?", [
      h("p", {}, s.name + " is still working. " + (role === "qa" ? "QA" : "The reviewer") + " starts from what " + s.name + " has committed so far, on branch " + s.branch + "."),
    ], role === "qa" ? "Hand to QA" : "Start review", go);
    return;
  }
  act(go, "");
}

async function archiveDone() {
  const done = visible().filter((x) => column(x) === "done" && x.role !== "core");
  for (const x of done) {
    try { await api("POST", `/api/v1/sessions/${x.id}/archive`, { archived: true }); } catch (e) { return flash(e.message, true); }
  }
  flash(done.length + (done.length === 1 ? " agent archived" : " agents archived"));
}

function archivedDialog() {
  const list = sessions.filter((s) => s.archived).reverse();
  if (!list.length) return modal("Archived", [h("p", { class: "meta" }, "Nothing archived.")], "", null);
  modal("Archived agents", [
    h("p", { class: "meta" }, "Archived agents are stopped and hidden. Restore one to put it back on the board, or delete it for good."),
    h("ul", { class: "issues arch-list" }, list.map((s) => h("li", {},
      av(s),
      h("div", {},
        h("span", {}, h("b", {}, s.name), " ", h("span", { class: "meta" }, s.roleLabel + (s.mission ? " · " + s.mission : ""))),
        h("span", { class: "meta" }, title(s))),
      h("span", { class: "acts" },
        h("button", { class: "btn", type: "button", onclick: () => { closeModal(); openDrawer(s.id); } }, "Open"),
        h("button", { class: "btn", type: "button", onclick: () => act(async () => { await api("POST", `/api/v1/sessions/${s.id}/archive`, { archived: false }); closeModal(); }, s.name + " restored") }, "Restore"),
        h("button", { class: "btn btn-danger", type: "button", onclick: () => deleteDialog(s) }, "Delete"))))),
  ], "", null);
}

function archiveAgent(s) {
  const go = async () => {
    await api("POST", `/api/v1/sessions/${s.id}/archive`, { archived: true });
    flash(s.name + " archived");
    closeDrawer();
  };
  if (!s.terminated) {
    modal("Archive " + s.name + "?", [h("p", {}, s.name + " is still running. Archiving stops it and hides it from the board. Its branch " + s.branch + " and its worktree stay, and you can restore it from Archived.")], "Stop and archive", go);
    return;
  }
  act(go, "");
}

function deleteDialog(s) {
  const rm = h("input", { id: "f-delwt", type: "checkbox" });
  modal("Delete " + s.name + "?", [
    h("p", {}, (s.terminated ? "" : s.name + " is stopped first. ") + "Its history, messages and hand-offs are removed from ORBYTE and can't be brought back. Its git branch " + s.branch + " stays."),
    s.resident ? null : h("label", { class: "row", for: "f-delwt" }, rm, "Also remove its worktree folder (kept if it has uncommitted changes)"),
  ], "Delete for good", async () => {
    const res = await api("DELETE", `/api/v1/sessions/${s.id}`, { removeWorktree: rm.checked });
    if (openId === s.id) closeDrawer();
    flash("Deleted " + res.name + (res.worktreeRemoved ? ". Worktree removed." : res.worktreeNote ? ". " + res.worktreeNote : ""));
  });
}

// ----- mission view -----

function openDrawer(id) {
  openId = id;
  lastScreen = null;
  $("d-more").open = false;
  $("main").hidden = true;
  $("drawer").hidden = false;
  window.scrollTo(0, 0);
  fillDrawer();
  pollScreen();
}

function closeDrawer() {
  openId = null;
  $("drawer").hidden = true;
  $("main").hidden = false;
  clearTimeout(screenTimer);
  render();
}

function clock(iso) {
  const d = new Date(iso);
  if (isNaN(d)) return "";
  const t = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  return d.toDateString() === new Date().toDateString() ? t : d.toLocaleDateString([], { month: "short", day: "numeric" }) + " " + t;
}

function statusLabel(s) {
  if (s.status === "idle") return s.turns ? "Finished its turn" : "Idle, waiting for a task";
  if (s.status === "needs_input") return "Needs you";
  return (STATUS[s.status] || [s.status])[0];
}

// What the person has to do, if anything, and how to answer it.
function needsOf(s) {
  if (s.terminated) return null;
  if (s.status === "needs_input") {
    const why = s.attention || "Waiting for your input";
    const permission = s.activity === "blocked" || /permission|wants to use/i.test(why);
    return { why, permission };
  }
  if (s.status === "pr_ready" && s.pr) return { why: "CI is green on " + prLabel(s.pr) + ". Review it and merge when you are happy.", pr: true };
  return null;
}

// The people and steps of the mission this agent belongs to.
function missionGroup(s) {
  if (s.mission) return sessions.filter((x) => x.mission === s.mission && x.role !== "core");
  const ids = new Set([s.id, s.reviewOf].filter(Boolean));
  return sessions.filter((x) => ids.has(x.id) || (x.reviewOf && ids.has(x.reviewOf)));
}

function finished(x) { return x.terminated || x.status === "merged" || (x.activity === "idle" && x.turns > 0); }

function pipeline(s) {
  const group = missionGroup(s);
  const plan = s.mission ? plans.find((p) => p.key === s.mission) : null;
  const skip = (plan && plan.skip) || [];
  const last = (role) => group.filter((x) => x.role === role).slice(-1)[0];
  const dev = last("dev"), qa = last("qa"), rv = last("review");
  const pr = dev && dev.pr;
  const step = (label, holder, sub, state, mine) => ({ label, holder, sub, state, mine });
  const agentStep = (x, fallback) => x
    ? [x, statusLabel(x), x.status === "needs_input" ? "attn" : x.status === "ci_failed" || x.status === "exited" ? "bad" : finished(x) ? "ok" : "active"]
    : [null, fallback, "none"];
  const steps = [];
  if (plan) {
    const ps = { drafting: ["Planning now", "active"], proposed: ["Needs your approval", "attn"], approved: ["Approved by you", "ok"], done: ["Done", "ok"], failed: ["Failed", "bad"], rejected: ["Cancelled", "bad"] }[plan.status] || [plan.status, "active"];
    steps.push(step("Plan", { name: "Core", role: "core" }, ps[0], ps[1]));
  } else {
    steps.push(step("Plan", null, "Started directly", "skip"));
  }
  steps.push(step("Dev", ...agentStep(dev, "Not started"), dev && dev.id === s.id));
  if (skip.includes("qa") && !qa) steps.push(step("QA", null, "Skipped", "skip"));
  else steps.push(step("QA", ...agentStep(qa, dev ? "Not started" : "After Dev"), qa && qa.id === s.id));
  steps.push(step("Pull request", pr ? { name: prLabel(pr), letter: "#", cls: "r-ok" } : null,
    pr ? (pr.state === "merged" ? "Merged" : pr.draft ? "Draft, open" : "Open") : "Opens after Dev", pr ? "ok" : "none"));
  const ci = pr ? { passing: ["CI passing", "ok"], failing: ["CI failing, sent back", "bad"], pending: ["CI running", "active"], none: ["No CI checks", "none"] }[pr.ci] || [pr.ci, "active"] : null;
  const rvSub = rv ? statusLabel(rv) : skip.includes("review") ? "Review skipped" : "";
  steps.push(step("CI & review", rv || null, [ci ? ci[0] : "After the PR", rvSub].filter(Boolean).join(" · "),
    ci ? ci[1] : rv ? agentStep(rv)[2] : "none", rv && rv.id === s.id));
  const merged = pr && pr.state === "merged";
  steps.push(step("Merge", merged ? { name: "Merged", letter: "✓", cls: "r-ok" } : { name: "You", letter: "Y", cls: "r-you" }, merged ? "Done" : "Your approval",
    merged ? "ok" : dev && dev.status === "pr_ready" ? "attn" : "none"));
  return steps;
}

function timeline(s) {
  const group = s.resident ? [s] : missionGroup(s);
  const items = [];
  // What you type yourself lives in the live terminal; hand-offs are what
  // passes between agents, Core and ORBYTE.
  for (const x of group) for (const e of x.events || []) if (!(e.kind === "message" && e.from === "You")) items.push({ e, x });
  items.sort((a, b) => new Date(a.e.at) - new Date(b.e.at));
  const lastNeed = {};
  for (const { e, x } of items) if (e.kind === "needs") lastNeed[x.id] = e;
  const orbyte = () => av({ letter: "O", role: "core" });
  const agentNamed = (name) => sessions.find((y) => y.name === name && !y.terminated);
  return items.slice(-40).map(({ e, x }) => {
    let dot = av(x), line, extra = e.text, meta = "";
    switch (e.kind) {
      case "spawn":
        line = x.resident ? e.text : x.name + " (" + x.roleLabel + ") picked up the work";
        if (x.resident || x.reviewOf) extra = "";
        if (e.from) meta = "Started by " + e.from;
        break;
      case "message":
        if (e.from === "ORBYTE") { dot = orbyte(); line = "ORBYTE → " + x.name; }
        else { const from = agentNamed(e.from); dot = from ? av(from) : av({ name: e.from || "?", role: "core" }); line = e.from + " → " + x.name; }
        break;
      case "needs":
        dot = av({ letter: "?" }, "r-you");
        line = x.name + (lastNeed[x.id] === e && x.status === "needs_input" ? " needs you" : " asked you");
        break;
      case "turn": line = x.name + " finished a turn"; extra = ""; break;
      case "review":
        if (e.from === "ORBYTE") { dot = orbyte(); line = "ORBYTE → " + x.name; }
        else if (e.from && e.from !== x.name) {
          const by = agentNamed(e.from);
          dot = by ? av(by) : dot;
          line = e.from + " → " + x.name + " (on the PR)";
          extra = e.text.replace(/^Commented on the PR /, "");
        } else { line = x.name + " replied on the PR"; extra = e.text.replace(/^Replied on the PR /, ""); }
        break;
      case "ci":
      case "conflict":
        if (e.from === "ORBYTE") { dot = orbyte(); line = "ORBYTE → " + x.name; break; }
        if (e.kind === "conflict" || /fail/i.test(e.text)) dot = av({ letter: "!" }, "r-bad");
        line = x.name + ": " + e.text; extra = "";
        break;
      case "merged": dot = av({ letter: "✓" }, "r-ok"); line = e.text; extra = ""; break;
      default: line = x.name + ": " + e.text; extra = "";
    }
    return h("li", {}, dot,
      h("div", { class: "ev" }, h("span", {}, line), extra ? h("span", { class: "ev-x" }, extra) : null, meta ? h("span", { class: "meta" }, meta) : null),
      h("span", { class: "when" }, clock(e.at)));
  });
}

function fillDrawer() {
  const s = sessions.find((x) => x.id === openId);
  if (!s) return closeDrawer();
  const need = needsOf(s);
  const workers = sessions.filter((x) => !x.terminated && x.role !== "core");

  $("d-crumb").textContent = (s.resident ? "Core" : s.mission || s.name) + (s.archived ? " (archived)" : "");
  $("d-title").textContent = s.resident ? "Core, your orchestrator" : title(s);
  const meta = [];
  if (s.resident) meta.push(h("span", {}, "Tell Core what you want; it assigns the work and watches the crew"));
  else {
    meta.push(h("span", {}, av(s), s.terminated ? s.name + " has stopped" : "In " + s.name + "'s hands · " + s.roleLabel));
    if (s.mission) meta.push(h("span", { class: "mono" }, s.mission));
    if (s.branch) meta.push(h("span", { class: "mono" }, s.branch));
  }
  meta.push(h("span", {}, statusLabel(s) + (s.activityAt ? " · " + ago(s.activityAt) : "")));
  if (s.createdAt) meta.push(h("span", {}, "Started " + clock(s.createdAt)));
  $("d-meta").replaceChildren(...meta);

  const nb = $("d-needs");
  nb.hidden = !need;
  if (need) {
    nb.replaceChildren(
      need.pr ? av({ letter: "✓" }, "r-ok") : av(s),
      h("span", { class: "why" }, need.pr ? need.why : s.name + ": " + need.why),
      s.activityAt ? h("span", { class: "meta" }, ago(s.activityAt)) : null,
      ...(need.pr
        ? [!missionGroup(s).some((x) => x.role === "review" && !x.terminated) ? h("button", { class: "btn", type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/handoff`, { role: "review" }), "Review started") }, "Start a review") : null,
           h("a", { class: "btn btn-p", href: s.pr.url, target: "_blank", rel: "noopener" }, "Open " + prLabel(s.pr))]
        : need.permission
          ? [answerBtn(s, "Escape", "Deny"), answerBtn(s, "2", "Allow always"), answerBtn(s, "1", "Allow once", "btn-p")]
          : [h("button", { class: "btn btn-p", type: "button", onclick: () => $("d-msg").focus() }, "Answer below")]),
      need.permission ? h("span", { class: "hint" }, "The full question is in the terminal. The buttons press Esc, 2 or 1 in " + s.name + "'s menu.") : null);
  }

  const w = s.watch || {};
  const strip = $("d-watch");
  strip.hidden = !(w.problem || w.held);
  strip.className = "strip" + (w.problem ? "" : " held");
  strip.textContent = w.problem ? "ORBYTE can't watch this PR: " + w.problem : w.held || "";

  const pipe = $("d-pipe");
  if (s.resident) {
    pipe.replaceChildren(...(workers.length ? workers.map((x) => {
      const d = doing(x);
      return h("li", { class: "step " + (d.you ? "s-attn" : d.bad ? "s-bad" : "s-active") },
        h("span", { class: "bar" }),
        h("span", { class: "lbl" }, x.roleLabel + (x.mission ? " · " + x.mission : "")),
        h("button", { class: "who who-btn", type: "button", onclick: () => openDrawer(x.id) }, av(x), h("span", {}, x.name)),
        h("span", { class: "sub" }, x.status === "needs_input" && x.attention ? x.attention : d.text));
    }) : [h("li", { class: "step s-none" }, h("span", { class: "bar" }), h("span", { class: "lbl" }, "Crew"), h("span", { class: "sub" }, "No workers yet. Ask Core to plan a ticket."))]));
  } else {
    pipe.replaceChildren(...pipeline(s).map((st) => {
      const li = h("li", { class: "step s-" + st.state + (st.mine ? " current" : ""), "aria-current": st.mine ? "step" : null },
        h("span", { class: "bar" }),
        h("span", { class: "lbl" }, st.label + (st.mine ? " · now" : "")),
        st.holder ? h("span", { class: "who" }, av(st.holder, st.holder.cls), h("span", {}, st.holder.name)) : null,
        h("span", { class: "sub" }, st.sub));
      if (st.mine) li.style.setProperty("--accent", "var(--" + ({ dev: "dev", qa: "qa", review: "rev" }[s.role] || "acct") + ")");
      return li;
    }));
  }

  const acts = [];
  if (!s.terminated && s.role === "dev" && !s.pr) acts.push(h("button", { type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/pr`, {}), "PR opened") }, "Open PR / MR"));
  if (!s.terminated && s.role === "dev") {
    acts.push(h("button", { type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/handoff`, { role: "qa" }), "QA started") }, "Hand to QA"));
    acts.push(h("button", { type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/handoff`, { role: "review" }), "Review started") }, "Start review"));
  }
  if (s.pr) acts.push(h("a", { href: s.pr.url, target: "_blank", rel: "noopener" }, "Open " + (s.pr.provider === "gitlab" ? "MR " : "PR ") + prLabel(s.pr)));
  if (!s.resident) acts.push(h("button", { type: "button", onclick: () => renameDialog(s) }, "Rename"));
  if (!s.terminated) acts.push(h("button", { type: "button", onclick: () => stopDialog(s) }, s.resident ? "Stop Core" : "Stop agent"));
  if (s.archived) acts.push(h("button", { type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/archive`, { archived: false }), s.name + " restored") }, "Restore from archive"));
  else if (!(s.resident && !s.terminated)) acts.push(h("button", { type: "button", onclick: () => archiveAgent(s) }, s.terminated ? "Archive" : "Stop and archive"));
  if (!(s.resident && !s.terminated)) acts.push(h("button", { class: "btn-danger", type: "button", onclick: () => deleteDialog(s) }, "Delete…"));
  for (const a of acts) a.addEventListener("click", () => { $("d-more").open = false; });
  $("d-actions").replaceChildren(...acts);

  $("d-hist-h").textContent = s.resident ? "Crew updates" : "Hand-offs";
  const hist = $("d-hist");
  const wasBottom = hist.scrollHeight - hist.scrollTop - hist.clientHeight < 40;
  const items = timeline(s);
  $("d-hist-count").textContent = items.length ? items.length + (items.length === 1 ? " event" : " events") : "";
  hist.replaceChildren(...(items.length ? items : [h("li", { class: "meta" }, "Nothing has happened yet.")]));
  if (wasBottom) hist.scrollTop = hist.scrollHeight;

  const facts = s.resident
    ? [["Workers", workers.length + " running"], ["Tokens", usageText(s.usage)]]
    : [["Agent", s.name + " (" + s.roleLabel + ")"], ["Branch", s.branch], ["Worktree", s.worktree], ["Repository", s.remoteUrl || s.repoPath], ["Tokens", usageText(s.usage)]];
  if (s.mission) facts.push(["Mission " + s.mission, usageText(missionUsage(s.mission))]);
  if (s.pr) for (const c of (s.pr.checks || []).filter((c) => c.failed)) facts.push(["Failed check", c.name]);
  $("d-facts").replaceChildren(...facts.flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, h("code", {}, v || "-"))]));

  $("d-term-label").textContent = s.name + "'s terminal";
  $("d-term-meta").replaceChildren(h("span", { class: "dot", style: "background: var(--" + (doing(s).you ? "acct" : doing(s).ok ? "ok" : "mu") + ")" }),
    " Claude Code" + (s.worktree ? " · worktree " : ""), s.worktree ? h("span", { class: "mono" }, s.worktree.split("/").slice(-1)[0]) : null);
  $("d-attach").hidden = s.terminated;
  $("d-msg").placeholder = s.terminated ? s.name + " has stopped" : "Type to " + s.name + ", or a / command like in Claude Code";
  $("d-msg").disabled = s.terminated || s.activity === "exited";

  const u = s.usage || {};
  const tok = (u.input || 0) + (u.cacheWrite || 0) + (u.cacheRead || 0) + (u.output || 0);
  const back = (s.events || []).filter((e) => (e.from === "ORBYTE" && /ci|review|conflict/.test(e.kind)) || (e.kind === "message" && e.from && e.from !== "You" && e.from !== "ORBYTE")).length;
  const tiles = [["Tokens", fmtTok(tok)], ["Turns", String(s.turns || 0)]];
  if (s.resident) tiles.push(["Crew", workers.length + " running"], ["Waiting on you", String(needItems().length)]);
  else {
    tiles.push([s.pr ? (s.pr.provider === "gitlab" ? "MR " : "PR ") + prLabel(s.pr) : "Pull request", s.pr ? (s.pr.state === "open" ? "CI " + s.pr.ci : s.pr.state) : "Not open"]);
    tiles.push(["Sent back", back + "×"]);
  }
  $("d-tiles").replaceChildren(...tiles.map(([k, v]) => h("div", { class: "stat" }, h("span", { class: "meta" }, k), h("b", {}, v))));
}

// Claude Code draws its input box between two horizontal rules, then a footer
// of mode hints. Show the conversation, and the box contents separately.
const RULE = /^[\u2500-\u259F\-_]{10,}$/;
// An open Claude Code menu (/model, /config, permission and choice dialogs).
const MENU = /(Esc to cancel|Enter to (save|select|confirm)|to navigate|^\s*[❯›>]\s*\d+\.\s)/m;
const CHROME = /(shift\+tab to cycle|\? for shortcuts|auto mode on|accept edits on|bypass permissions on|plan mode on|esc to interrupt|ctrl\+[a-z] to)/i;
function cleanScreen(raw) {
  const lines = (raw || "").replace(/\s+$/, "").split("\n");
  const rules = [];
  lines.forEach((l, i) => { if (RULE.test(l.trim())) rules.push(i); });
  let body = lines, draft = "";
  if (rules.length >= 2) {
    const a = rules[rules.length - 2], b = rules[rules.length - 1];
    const box = lines.slice(a + 1, b).map((l) => l.trim()).filter(Boolean);
    const after = lines.slice(b + 1).filter((l) => l.trim()).length;
    // The input box is the last thing on screen, with at most a short footer
    // under it; anything else between rules (a menu, a dialog) is content.
    const isComposer = box.length >= 1 && box.length <= 8 && after <= 4 && /^[❯>]/.test(box[0]) &&
      !box.some((l) => /^[❯>]?\s*\d+\.\s/.test(l));
    if (isComposer) {
      draft = box.map((l) => l.replace(/^[❯>]\s?/, "").trim()).filter(Boolean).join(" ");
      body = lines.slice(0, a);
    }
  }
  const out = [];
  for (let l of body) {
    if (RULE.test(l.trim()) || CHROME.test(l)) continue;
    l = l.replace(/^\s*│\s?/, "").replace(/\s*│\s*$/, "").replace(/\s+$/, "");
    if (l === "" && (out.length === 0 || out[out.length - 1] === "")) continue;
    out.push(l);
  }
  while (out.length && out[out.length - 1] === "") out.pop();
  return { lines: out, draft };
}

function lineClass(l) {
  const t = l.trimStart();
  if (/^[⏺●]/.test(t)) return "t-claude";
  if (/^>\s/.test(t)) return "t-you";
  if (/^(✓|✔|PASS\b|ok\s)/.test(t)) return "t-ok";
  if (/^(✗|✘|×|FAIL\b|Error\b|error:)/.test(t)) return "t-bad";
  if (/^[⎿└]/.test(t)) return "t-dim";
  return "";
}

let lastScreen = null;
async function pollScreen() {
  clearTimeout(screenTimer);
  if (!openId) return;
  const id = openId;
  try {
    const { screen } = await api("GET", `/api/v1/sessions/${id}/screen`);
    if (id !== openId) return;
    if (screen !== lastScreen) {
      lastScreen = screen;
      const { lines, draft } = cleanScreen(screen);
      const term = $("d-term");
      const atBottom = term.scrollHeight - term.scrollTop - term.clientHeight < 40;
      term.replaceChildren(...(lines.length ? lines.map((l) => h("span", { class: lineClass(l) }, l + "\n")) : [h("span", { class: "t-dim" }, "(no output yet)")]));
      if (atBottom) term.scrollTop = term.scrollHeight;
      const s = sessions.find((x) => x.id === id);
      const tail = (screen || "").replace(/\s+$/, "").split("\n").slice(-30).join("\n");
      const menu = MENU.test(tail) && !(s && s.status === "needs_input" && /permission|wants to use/i.test(s.attention || ""));
      menuOpen = menu;
      const kb = $("d-keys");
      kb.hidden = !menu;
      if (menu) {
        const key = (k, label) => h("button", { class: "btn", type: "button", title: "Press " + k,
          onclick: async () => { try { await api("POST", `/api/v1/sessions/${id}/keys`, { key: k }); setTimeout(pollScreen, 250); } catch (e) { flash(e.message, true); } } }, label || k);
        kb.replaceChildren(h("span", { class: "muted" }, "Menu open: use your arrow keys, Enter, Esc or s in the prompt, or"), key("Up", "↑"), key("Down", "↓"), key("Enter", "Enter"), key("Escape", "Esc"),
          /session only/i.test(tail) ? key("s", "s · this session only") : null,
          ...["1", "2", "3", "4", "5"].map((n) => key(n)));
      }
      const d = $("d-draft");
      d.hidden = !draft;
      if (draft) d.replaceChildren(h("span", { class: "muted" }, "Typed in " + (s ? s.name : "the agent") + "'s box, not sent yet:"), h("code", {}, draft),
        h("button", { class: "btn small primary", type: "button", onclick: () => act(async () => { await api("POST", `/api/v1/sessions/${id}/keys`, { key: "Enter" }); pollScreen(); }, "Sent") }, "Send it"));
    }
  } catch { /* the board shows connection errors */ }
  screenTimer = setTimeout(pollScreen, 1500);
}

async function act(fn, done) {
  try { await fn(); if (done) flash(done); } catch (e) { flash(e.message, true); }
}

function flash(msg, bad) {
  const b = $("banner");
  b.textContent = msg;
  b.className = "toast " + (bad ? "bad" : "ok");
  b.hidden = false;
  clearTimeout(flash.t);
  flash.t = setTimeout(() => { b.hidden = true; }, bad ? 8000 : 3000);
}

// ----- modal -----

let modalSubmit = null;
function modal(titleText, body, okText, onSubmit) {
  $("m-title").textContent = titleText;
  $("m-body").replaceChildren(...[].concat(body));
  $("m-ok").textContent = okText;
  $("m-ok").hidden = !onSubmit;
  $("m-err").textContent = "";
  modalSubmit = onSubmit;
  $("modal").hidden = false;
  const first = $("m-body").querySelector("input, textarea, select, button");
  if (first) first.focus();
}
function closeModal() { $("modal").hidden = true; modalSubmit = null; }

function field(id, label, input, hint) {
  return h("div", { class: "field" }, h("label", { for: id }, label), input, hint ? h("small", {}, hint) : null);
}

function spawnDialog(issueKey) {
  const repo = h("input", { id: "f-repo", value: store.get("orbyte.repo", ""), placeholder: "/Users/you/code/payments-api", required: true });
  const task = h("textarea", { id: "f-task", placeholder: issueKey ? "Optional extra instructions" : "What should the agent do?" });
  const role = h("select", { id: "f-role" }, h("option", { value: "dev" }, "Dev"), h("option", { value: "qa" }, "QA"), h("option", { value: "review" }, "Review"));
  const name = h("input", { id: "f-name", placeholder: "Default: next free name for the role" });
  const issue = h("input", { id: "f-issue", value: issueKey || "", placeholder: info.jira ? "PAY-142 (optional)" : "Jira not configured" , disabled: !info.jira });
  modal(issueKey ? "Start an agent on " + issueKey : "Start an agent", [
    field("f-repo", "Repository path", repo, "A git repository on this computer"),
    field("f-task", issueKey ? "Extra instructions" : "Task", task),
    field("f-role", "Role", role), field("f-name", "Name", name), field("f-issue", "Jira ticket", issue),
  ], "Start", async () => {
    const body = { repo: repo.value.trim(), prompt: task.value.trim(), role: role.value, name: name.value.trim(), issue: issue.value.trim() };
    if (!body.repo) throw new Error("Enter the repository path.");
    if (!body.prompt && !body.issue) throw new Error("Describe the task or enter a Jira ticket.");
    const s = await api("POST", "/api/v1/sessions", body);
    store.set("orbyte.repo", body.repo);
    flash(s.name + " joined the crew as " + s.roleLabel);
  });
}

function renameDialog(s) {
  const input = h("input", { id: "f-rename", value: s.name, maxlength: "32", required: true });
  modal("Rename " + s.name, [field("f-rename", "New name", input, "Names are unique among running agents")], "Rename", async () => {
    const x = await api("PATCH", `/api/v1/sessions/${s.id}`, { name: input.value.trim() });
    flash(s.name + " is now " + x.name);
  });
}

function stopDialog(s) {
  const rm = h("input", { id: "f-rm", type: "checkbox" });
  modal("Stop " + s.name + "?", [
    h("p", {}, "The agent's terminal is closed. Its branch " + s.branch + " stays."),
    h("label", { class: "row", for: "f-rm" }, rm, "Also remove the worktree folder (kept if it has uncommitted changes)"),
  ], "Stop agent", async () => {
    const res = await api("POST", `/api/v1/sessions/${s.id}/kill`, { removeWorktree: rm.checked });
    flash("Stopped " + s.name + (res.note ? ". " + res.note : res.worktreeRemoved ? ". Worktree removed." : ""));
  });
}

async function jiraDialog() {
  modal("Jira tickets", [h("p", { class: "muted" }, "Loading…")], "", null);
  try {
    const { jql, issues } = await api("GET", "/api/v1/jira/issues");
    const list = issues.length
      ? h("ul", { class: "issues" }, issues.map((i) => h("li", {},
          h("div", {}, h("span", { class: "key" }, i.key + " · " + (i.type || "") + " · " + (i.status || "")), h("span", {}, i.summary)),
          h("button", { class: "btn", type: "button", onclick: () => planStartDialog(i.key) }, "Plan"),
          h("button", { class: "btn", type: "button", onclick: () => spawnDialog(i.key) }, "Start"))))
      : h("p", { class: "meta" }, "No tickets match.");
    modal("Jira tickets", [h("p", { class: "meta mono" }, jql), list], "", null);
  } catch (e) {
    modal("Jira tickets", [h("p", { class: "m-err" }, e.message)], "", null);
  }
}

// ----- wiring -----

$("modal-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  if (!modalSubmit) return;
  $("m-ok").disabled = true;
  try { await modalSubmit(); closeModal(); } catch (err) { $("m-err").textContent = err.message; }
  $("m-ok").disabled = false;
});
$("m-cancel").addEventListener("click", closeModal);
$("d-close").addEventListener("click", closeDrawer);
document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") return;
  if (!$("modal").hidden) closeModal(); else if ($("d-more").open) $("d-more").open = false; else if (openId) closeDrawer();
});
$("new-btn").addEventListener("click", () => spawnDialog());
$("add-agent").addEventListener("click", () => spawnDialog());
$("jira-btn").addEventListener("click", jiraDialog);
$("plan-btn").addEventListener("click", () => planStartDialog());
async function startCore() {
  try {
    const core = await api("POST", "/api/v1/core", {});
    if (!sessions.find((s) => s.id === core.id)) sessions.push(core);
    openDrawer(core.id);
  } catch (e) { flash(e.message, true); }
}

// Theme: Light or Dark, remembered in this browser.
function setTheme(t) {
  document.documentElement.setAttribute("data-theme", t);
  store.set("orbyte.theme", t);
  const app = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.orbyte;
  if (app) { try { app.postMessage({ theme: t }); } catch { /* older app */ } }
  $("theme-light").setAttribute("aria-pressed", String(t === "light"));
  $("theme-dark").setAttribute("aria-pressed", String(t === "dark"));
}
$("archived-btn").addEventListener("click", archivedDialog);
$("theme-light").addEventListener("click", () => setTheme("light"));
$("theme-dark").addEventListener("click", () => setTheme("dark"));
setTheme(document.documentElement.getAttribute("data-theme") === "light" ? "light" : "dark");
document.addEventListener("click", (e) => { const m = $("d-more"); if (m.open && !m.contains(e.target)) m.open = false; });
$("d-send").addEventListener("submit", async (e) => {
  e.preventDefault();
  const msg = $("d-msg").value.trim();
  if (!msg || !openId) return;
  const input = $("d-msg");
  input.disabled = true;
  try {
    const x = await api("POST", `/api/v1/sessions/${openId}/send`, { message: msg });
    $("d-msg").value = "";
    const i = sessions.findIndex((y) => y.id === x.id);
    if (i >= 0) { sessions[i] = x; fillDrawer(); }
    pollScreen();
  } catch (err) { flash(err.message, true); }
  input.disabled = false;
  input.focus();
});

// While Claude has a menu open (/model, /config, a choice), the arrow keys,
// Enter, Esc, Tab, digits and "s" in an empty prompt go straight to it, as
// they would in your own terminal.
let menuOpen = false;
$("d-msg").addEventListener("keydown", async (e) => {
  if (!openId || !menuOpen || $("d-msg").value !== "" || e.metaKey || e.ctrlKey || e.altKey) return;
  const map = { ArrowUp: "Up", ArrowDown: "Down", ArrowLeft: "Left", ArrowRight: "Right", Enter: "Enter", Escape: "Escape", Tab: "Tab", s: "s" };
  const key = map[e.key] || (/^[1-9]$/.test(e.key) ? e.key : null);
  if (!key) return;
  e.preventDefault();
  e.stopPropagation();
  try { await api("POST", `/api/v1/sessions/${openId}/keys`, { key }); setTimeout(pollScreen, 200); } catch (err) { flash(err.message, true); }
});
$("d-attach").addEventListener("click", async () => {
  const s = sessions.find((x) => x.id === openId);
  if (!s) return;
  const cmd = "orbyte attach " + s.name;
  try { await navigator.clipboard.writeText(cmd); flash("Copied \"" + cmd + "\". Paste it in a terminal to take over; detach with Ctrl-b then d."); }
  catch { flash("Run \"" + cmd + "\" in a terminal to take over; detach with Ctrl-b then d."); }
});

function connect() {
  const es = new EventSource("/api/v1/events");
  es.addEventListener("sessions", (e) => {
    sessions = JSON.parse(e.data);
    $("foot").textContent = "Daemon running" + (info.jira ? " · Jira connected" : "");
    $("daemon-dot").className = "dot up";
    render();
  });
  es.addEventListener("plans", (e) => {
    plans = JSON.parse(e.data);
    render();
  });
  es.onerror = () => { $("foot").textContent = "Daemon not reachable, retrying…"; $("daemon-dot").className = "dot down"; };
}

(async () => {
  try {
    info = await api("GET", "/api/v1/info");
    $("jira-btn").hidden = !info.jira;
  } catch (e) { flash("Cannot reach the ORBYTE daemon: " + e.message, true); }
  connect();
})();
