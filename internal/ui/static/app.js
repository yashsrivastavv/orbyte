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
  if (s.pr && s.pr.state === "open") return s.status === "pr_ready" ? "ready" : "ci";
  if (s.role === "qa") return "qa";
  if (s.role === "review") return "review";
  return "dev";
}

const COLUMNS = [
  ["plan", "Planning", "core", "C"], ["dev", "Dev", "dev", "D"], ["qa", "QA", "qa", "Q"], ["review", "Review", "review", "R"],
  ["ci", "PR & CI", "core", "#"], ["ready", "Ready to merge", "ok", "✓"], ["done", "Done", "core", "·"],
];

function roleLetter(r) { return { dev: "D", qa: "Q", review: "R", core: "C" }[r] || "D"; }

function title(s) {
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

function render() {
  const live = sessions.filter((s) => !s.terminated);
  const needs = live.filter((s) => s.status === "needs_input" || s.status === "pr_ready").length +
    plans.filter((p) => p.status === "proposed").length;
  $("needs-you").textContent = needs + (needs === 1 ? " needs you" : " need you");
  const core = live.find((s) => s.resident);
  const workers = live.filter((s) => s.role !== "core");
  $("core-state").textContent = core ? (STATUS[core.status] || [core.status])[0] : "not running";
  $("core-line").textContent = (core ? "Watching " : "") + workers.length + (workers.length === 1 ? " agent" : " agents") + " in orbit" +
    (info.maxAgents ? " · limit " + info.maxAgents : "");
  $("core-btn").textContent = core ? "Talk to Core" : "Start Core";

  const crew = $("crew");
  crew.replaceChildren(...live.filter((s) => !s.resident).map((s) =>
    h("li", { tabindex: "0", onclick: () => openDrawer(s.id), onkeydown: (e) => { if (e.key === "Enter") openDrawer(s.id); } },
      h("span", { class: "dot role-" + s.role }, roleLetter(s.role)),
      h("span", { class: "who" }, h("span", {}, s.name), h("span", { class: "muted" }, s.roleLabel + " · " + (s.mission || title(s)))),
      s.status === "needs_input" ? h("span", { class: "flag", title: s.attention || "Needs you" }) : null)));
  if (!live.length) crew.append(h("li", { class: "muted" }, "No agents yet"));

  const board = $("board");
  board.replaceChildren(...COLUMNS.map(([key, label, color, letter]) => {
    if (key === "plan") {
      const open = plans.filter((p) => p.status === "drafting" || p.status === "proposed" || p.status === "approved").reverse();
      return h("section", { class: "col", "aria-label": label },
        h("div", { class: "col-h" }, h("span", { class: "row" }, h("span", { class: "dot role-core" }, letter), label), h("span", { class: "muted" }, String(open.length))),
        open.length ? open.map(planCard) : h("div", { class: "empty" }, "No plans. Use Plan with Core."));
    }
    let items = sessions.filter((s) => column(s) === key && s.role !== "core");
    if (key === "done") items = items.slice(-8).reverse();
    return h("section", { class: "col", "aria-label": label },
      h("div", { class: "col-h" },
        h("span", { class: "row" }, h("span", { class: "dot role-" + color }, letter), label),
        h("span", { class: "muted" }, String(items.length))),
      items.length ? items.map(card) : h("div", { class: "empty" }, "Nothing here"));
  }));
  if (openId) fillDrawer();
}

const PLAN_STATE = {
  drafting: ["Core is planning", ""], proposed: ["Plan ready, needs your approval", "attn"],
  approved: ["Running", ""], done: ["Done", "good"], failed: ["Failed", "bad"], rejected: ["Cancelled", ""],
};

function planCard(p) {
  const [label, tone] = PLAN_STATE[p.status] || [p.status, ""];
  const done = (p.tasks || []).filter((t) => t.status === "done").length;
  return h("button", { class: "card" + (tone ? " " + tone : ""), type: "button", onclick: () => planDialog(p.key) },
    h("span", { class: "key" }, p.key + (p.tasks && p.tasks.length ? " · " + done + "/" + p.tasks.length + " tasks" : "")),
    h("span", { class: "ttl" }, p.summary || p.ticket.split("\n")[0].replace(/^Jira ticket [A-Z][A-Z0-9]+-\d+:\s*/, "")),
    h("span", { class: "chip chip-core" }, h("span", { class: "dot role-core" }, "C"), p.status === "approved" ? "Crew at work" : "In Core's hands"),
    h("span", { class: "state " + tone }, label));
}

function planDialog(key) {
  const p = plans.find((x) => x.key === key);
  if (!p) return;
  const [label] = PLAN_STATE[p.status] || [p.status];
  const rows = (p.tasks || []).map((t) => {
    const agent = t.session ? sessions.find((s) => s.id === t.session) : null;
    return h("li", {},
      h("span", { class: "dot role-" + t.role }, roleLetter(t.role)),
      h("div", {},
        h("div", { class: "key" }, t.id + " · " + t.role + " · " + t.status + (t.dependsOn && t.dependsOn.length ? " · after " + t.dependsOn.join(", ") : "") + (agent ? " · " + agent.name : "")),
        h("div", {}, h("b", {}, t.title)),
        h("div", { class: "muted" }, t.prompt),
        t.note ? h("div", { class: "state bad" }, t.note) : null));
  });
  const body = [
    h("p", { class: "muted" }, label + (p.revisions ? " · revision " + p.revisions : "") + ((p.skip || []).length ? " · skipping " + p.skip.join(", ") : "") + " · " + usageText(missionUsage(p.key))),
    p.summary ? h("p", {}, p.summary) : h("p", { class: "muted" }, "Core is reading the ticket and the code. The plan appears here when it is ready."),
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
      h("button", { class: "btn danger", type: "button", onclick: () => act(async () => { await api("POST", `/api/v1/plans/${p.key}/cancel`, {}); closeModal(); }, "Plan cancelled") }, "Cancel plan")));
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
    h("p", { class: "muted" }, "A planner reads the ticket and the code, then proposes tasks for Dev, QA and Review. Nothing starts until you approve."),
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
  const [label, tone] = STATUS[s.status] || [s.status, ""];
  const cls = "card" + (tone ? " " + tone : "");
  return h("button", { class: cls, type: "button", onclick: () => openDrawer(s.id) },
    h("span", { class: "key" }, (s.mission || s.id) + (s.pr ? " · " + prLabel(s.pr) : "")),
    h("span", { class: "ttl" }, title(s)),
    h("span", { class: "chip chip-" + s.role }, h("span", { class: "dot role-" + s.role }, roleLetter(s.role)), "In " + s.name + "'s hands"),
    s.status === "needs_input" && s.attention ? h("span", { class: "why" }, s.attention) : null,
    s.watch && s.watch.held ? h("span", { class: "why" }, s.watch.held) : null,
    s.watch && s.watch.problem ? h("span", { class: "warn-line" }, "Not watching PR: " + s.watch.problem) : null,
    h("span", { class: "state " + tone }, (s.status === "idle" ? statusLabel(s) : label) + (s.activityAt ? " · " + ago(s.activityAt) : "")));
}

// ----- mission view -----

function openDrawer(id) {
  openId = id;
  lastScreen = null;
  $("drawer").hidden = false;
  $("drawer").scrollTop = 0;
  fillDrawer();
  pollScreen();
}

function closeDrawer() {
  openId = null;
  $("drawer").hidden = true;
  clearTimeout(screenTimer);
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
  const step = (n, label, holder, sub, state, mine) => ({ n, label, holder, sub, state, mine });
  const agentStep = (x, fallback) => x
    ? [x, statusLabel(x), x.status === "needs_input" ? "attn" : x.status === "ci_failed" || x.status === "exited" ? "bad" : finished(x) ? "ok" : "active"]
    : [null, fallback, "none"];
  const steps = [];
  if (plan) {
    const ps = { drafting: ["Planning now", "active"], proposed: ["Needs your approval", "attn"], approved: ["Approved by you", "ok"], done: ["Done", "ok"], failed: ["Failed", "bad"], rejected: ["Cancelled", "bad"] }[plan.status] || [plan.status, "active"];
    steps.push(step(1, "Plan", { name: "Core", role: "core" }, ps[0], ps[1]));
  } else {
    steps.push(step(1, "Plan", null, "Started directly", "skip"));
  }
  steps.push(step(2, "Dev", ...agentStep(dev, "Not started"), dev && dev.id === s.id));
  if (skip.includes("qa") && !qa) steps.push(step(3, "QA", null, "Skipped", "skip"));
  else steps.push(step(3, "QA", ...agentStep(qa, dev ? "Not started" : "After Dev"), qa && qa.id === s.id));
  steps.push(step(4, "Pull request", pr ? { name: prLabel(pr), role: "ok", letter: "#" } : null,
    pr ? (pr.state === "merged" ? "Merged" : pr.draft ? "Draft, open" : "Open") : "Opens after Dev", pr ? "ok" : "none"));
  const ci = pr ? { passing: ["CI passing", "ok"], failing: ["CI failing, sent back", "bad"], pending: ["CI running", "active"], none: ["No CI checks", "none"] }[pr.ci] || [pr.ci, "active"] : null;
  const rvSub = rv ? statusLabel(rv) : skip.includes("review") ? "Review skipped" : "";
  steps.push(step(5, "CI + review", rv || null, [ci ? ci[0] : "After the PR", rvSub].filter(Boolean).join(" · "),
    ci ? ci[1] : rv ? agentStep(rv)[2] : "none", rv && rv.id === s.id));
  const merged = pr && pr.state === "merged";
  steps.push(step(6, "Merge", merged ? { name: "Merged", role: "ok", letter: "✓" } : null, merged ? "Done" : "Your approval",
    merged ? "ok" : dev && dev.status === "pr_ready" ? "attn" : "none"));
  return steps;
}

function personDot(p, extra) {
  return h("span", { class: "dot role-" + (p.role || "core") + (extra ? " " + extra : "") }, p.letter || roleLetter(p.role));
}

function timeline(s) {
  const group = s.resident ? [s] : missionGroup(s);
  const items = [];
  for (const x of group) for (const e of x.events || []) items.push({ e, x });
  items.sort((a, b) => new Date(a.e.at) - new Date(b.e.at));
  const lastNeed = {};
  for (const { e, x } of items) if (e.kind === "needs") lastNeed[x.id] = e;
  return items.slice(-40).map(({ e, x }) => {
    let dot = personDot(x), line, extra = e.text, meta = clock(e.at);
    switch (e.kind) {
      case "spawn":
        line = x.resident ? e.text : x.name + " (" + x.roleLabel + ") picked up the work";
        if (x.resident) extra = "";
        if (e.from) meta = "Started by " + e.from + " · " + meta;
        break;
      case "message":
        if (e.from === "ORBYTE") { dot = h("span", { class: "dot role-core" }, "O"); line = "ORBYTE → " + x.name; }
        else if (e.from === "You") { dot = h("span", { class: "dot d-you" }, "Y"); line = "You → " + x.name; }
        else { const from = sessions.find((y) => y.name === e.from && !y.terminated); dot = from ? personDot(from) : h("span", { class: "dot role-core" }, (e.from || "?")[0]); line = e.from + " → " + x.name; }
        break;
      case "needs":
        dot = h("span", { class: "dot d-attn" }, "!");
        line = x.name + (lastNeed[x.id] === e && x.status === "needs_input" ? " needs you" : " asked you");
        break;
      case "turn": line = x.name + " finished a turn"; extra = ""; break;
      case "ci": if (/fail|Sent the failing/i.test(e.text)) dot = h("span", { class: "dot d-bad" }, "!"); line = x.name + ": " + e.text; extra = ""; break;
      case "conflict": dot = h("span", { class: "dot d-bad" }, "!"); line = x.name + ": " + e.text; extra = ""; break;
      case "merged": dot = h("span", { class: "dot d-ok" }, "✓"); line = e.text; extra = ""; break;
      default: line = x.name + ": " + e.text; extra = "";
    }
    return h("li", {}, dot, h("div", { class: "ev" }, h("span", { class: "ev-t" }, line), extra ? h("span", { class: "ev-x" }, extra) : null, h("span", { class: "muted" }, meta)));
  });
}

function fillDrawer() {
  const s = sessions.find((x) => x.id === openId);
  if (!s) return closeDrawer();
  const need = needsOf(s);
  const workers = sessions.filter((x) => !x.terminated && x.role !== "core");

  $("d-crumb").textContent = s.resident ? "Core" : s.mission || s.name;
  $("d-key").textContent = s.resident ? "Orchestrator · tell Core what you want; it assigns and watches the crew"
    : [s.mission ? s.mission + " · Jira" : s.roleLabel + " agent", s.branch ? "branch " + s.branch : ""].filter(Boolean).join(" · ");
  $("d-title").textContent = s.resident ? "Core, your orchestrator" : title(s);

  const hands = $("d-hands");
  hands.className = "hands " + (need && !need.pr ? "h-attn" : "h-" + s.role);
  hands.replaceChildren(personDot(s),
    h("div", { class: "row-col" },
      h("b", {}, s.resident ? "Core is watching " + workers.length + (workers.length === 1 ? " agent" : " agents")
        : s.terminated ? s.name + " has stopped" : "In " + s.roleLabel + " hands: " + s.name),
      h("div", { class: "muted" }, [statusLabel(s), s.activityAt ? "since " + ago(s.activityAt) : ""].filter(Boolean).join(" · "))));

  const nb = $("d-needs");
  nb.hidden = !need;
  if (need) {
    const answer = (key, label, cls) => h("button", { class: "btn small " + (cls || ""), type: "button",
      onclick: () => act(async () => { await api("POST", `/api/v1/sessions/${s.id}/keys`, { key }); pollScreen(); }, label + " sent to " + s.name) }, label);
    const buttons = need.pr
      ? [h("a", { class: "btn small warn", href: s.pr.url, target: "_blank", rel: "noopener" }, "Open " + prLabel(s.pr)),
         !missionGroup(s).some((x) => x.role === "review" && !x.terminated) ? h("button", { class: "btn small", type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/handoff`, { role: "review" }), "Review started") }, "Start a review first") : null]
      : need.permission
        ? [answer("1", "Yes, allow", "warn"), answer("2", "Yes, and don't ask again"), answer("Escape", "No")]
        : [h("button", { class: "btn small warn", type: "button", onclick: () => $("d-msg").focus() }, "Reply below")];
    nb.replaceChildren(
      h("div", { class: "n-h" }, h("span", { class: "dot d-attn" }, "!"), need.pr ? "Ready for you to merge" : s.name + " needs you"),
      h("div", { class: "n-why" }, need.why),
      need.permission ? h("div", { class: "muted" }, "The full question is in the terminal on the right. The buttons press 1, 2 or Esc in " + s.name + "'s menu.") : null,
      h("div", { class: "actions" }, buttons));
  }

  const pipe = $("d-pipe");
  if (s.resident) {
    pipe.replaceChildren(...(workers.length ? workers.map((x) => h("li", { class: "step s-" + (x.status === "needs_input" ? "attn" : "active") },
      h("span", { class: "muted" }, x.roleLabel + (x.mission ? " · " + x.mission : "")),
      h("button", { class: "who link-plain", type: "button", onclick: () => openDrawer(x.id) }, personDot(x), h("span", {}, x.name)),
      h("span", { class: "sub" }, x.status === "needs_input" && x.attention ? "Needs you: " + x.attention : statusLabel(x))))
      : [h("li", { class: "step s-none" }, h("span", { class: "muted" }, "Crew"), h("span", { class: "sub" }, "No workers yet. Ask Core to plan a ticket."))]));
  } else {
    pipe.replaceChildren(...pipeline(s).map((st) => {
      const li = h("li", { class: "step s-" + st.state + (st.mine ? " current" : "") },
        h("span", { class: "muted" }, st.n + " · " + st.label),
        st.holder ? h("span", { class: "who" }, personDot(st.holder), h("span", {}, st.holder.name)) : null,
        h("span", { class: "sub" }, st.sub));
      if (st.mine) li.style.setProperty("--accent", "var(--" + (s.role === "core" ? "core" : s.role) + ")");
      return li;
    }));
  }

  const w = s.watch || {};
  const strip = $("d-watch");
  strip.hidden = !(w.problem || w.held);
  strip.className = "strip" + (w.problem ? "" : " held");
  strip.textContent = w.problem ? "ORBYTE can't watch this PR: " + w.problem : w.held || "";

  const acts = [];
  if (!s.terminated && s.role === "dev" && !s.pr) acts.push(h("button", { class: "btn small", type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/pr`, {}), "PR opened") }, "Open PR / MR"));
  if (!s.terminated && s.role === "dev") {
    acts.push(h("button", { class: "btn small", type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/handoff`, { role: "qa" }), "QA started") }, "Hand to QA"));
    acts.push(h("button", { class: "btn small", type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/handoff`, { role: "review" }), "Review started") }, "Start review"));
  }
  if (s.pr) acts.push(h("a", { class: "btn small", href: s.pr.url, target: "_blank", rel: "noopener" }, (s.pr.provider === "gitlab" ? "Merge request " : "Pull request ") + prLabel(s.pr)));
  if (!s.resident) acts.push(h("button", { class: "btn small", type: "button", onclick: () => renameDialog(s) }, "Rename"));
  if (!s.terminated) acts.push(h("button", { class: "btn small danger", type: "button", onclick: () => stopDialog(s) }, s.resident ? "Stop Core" : "Stop agent"));
  $("d-actions").replaceChildren(...acts);

  $("d-hist-h").textContent = s.resident ? "Conversation" : s.mission ? "Hand-offs on " + s.mission : "Hand-offs";
  const hist = $("d-hist");
  const wasBottom = hist.scrollHeight - hist.scrollTop - hist.clientHeight < 40;
  const items = timeline(s);
  hist.replaceChildren(...(items.length ? items : [h("li", { class: "muted" }, "Nothing has happened yet.")]));
  if (wasBottom) hist.scrollTop = hist.scrollHeight;

  const facts = s.resident
    ? [["Workers", workers.length + " running"], ["Tokens", usageText(s.usage)]]
    : [["Agent", s.name + " (" + s.roleLabel + ")"], ["Branch", s.branch], ["Worktree", s.worktree], ["Repository", s.remoteUrl || s.repoPath], ["Tokens", usageText(s.usage)]];
  if (s.mission) facts.push(["Mission " + s.mission, usageText(missionUsage(s.mission))]);
  if (s.pr) for (const c of (s.pr.checks || []).filter((c) => c.failed)) facts.push(["Failed check", c.name]);
  $("d-facts").replaceChildren(...facts.flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, h("code", {}, v || "-"))]));

  $("d-term-label").textContent = s.name + " · live terminal";
  $("d-term-meta").textContent = "Claude Code" + (s.worktree ? " · " + s.worktree.split("/").slice(-1)[0] : "");
  $("d-attach").hidden = s.terminated;
  $("d-model").hidden = s.terminated;
  $("d-model").textContent = "Model: " + modelLabel(s.model);
  $("d-msg-label").textContent = "Message " + s.name;
  $("d-msg").placeholder = s.resident ? "e.g. Plan PAY-151 in ~/code/payments-api, skip QA" : need && !need.pr ? "Answer " + s.name : "e.g. Also cover a 5-leg refund";
  $("d-msg").disabled = s.terminated || s.activity === "exited";

  const u = s.usage || {};
  const tok = (u.input || 0) + (u.cacheWrite || 0) + (u.cacheRead || 0) + (u.output || 0);
  const back = (s.events || []).filter((e) => (e.from === "ORBYTE" && /ci|review|conflict/.test(e.kind)) || (e.kind === "message" && e.from && e.from !== "You" && e.from !== "ORBYTE")).length;
  const tiles = [["Tokens", fmtTok(tok)], ["Turns", String(s.turns || 0)]];
  if (s.resident) tiles.push(["Crew", workers.length + " running"]);
  else {
    tiles.push([s.pr ? (s.pr.provider === "gitlab" ? "MR " : "PR ") + prLabel(s.pr) : "PR", s.pr ? (s.pr.state === "open" ? "CI " + s.pr.ci : s.pr.state) : "Not open"]);
    tiles.push(["Sent back", back === 1 ? "1 time" : back + " times"]);
  }
  $("d-tiles").replaceChildren(...tiles.map(([k, v]) => h("div", { class: "tile" }, h("span", { class: "muted" }, k), h("b", {}, v))));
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
      const kb = $("d-keys");
      kb.hidden = !menu;
      if (menu) {
        const key = (k, label) => h("button", { class: "btn", type: "button", title: "Press " + k,
          onclick: async () => { try { await api("POST", `/api/v1/sessions/${id}/keys`, { key: k }); setTimeout(pollScreen, 250); } catch (e) { flash(e.message, true); } } }, label || k);
        kb.replaceChildren(h("span", { class: "muted" }, "Menu open:"), key("Up", "↑"), key("Down", "↓"), key("Enter", "Enter"), key("Escape", "Esc"),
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
  try { await fn(); flash(done); } catch (e) { flash(e.message, true); }
}

function flash(msg, bad) {
  const b = $("banner");
  b.textContent = msg;
  b.style.background = bad ? "" : "#10261E";
  b.style.borderColor = bad ? "" : "#1E4A3A";
  b.style.color = bad ? "" : "#8BE8BE";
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
  const model = h("select", { id: "f-model" }, ...MODELS.map(([id, label]) => h("option", { value: id }, label)));
  modal(issueKey ? "Start an agent on " + issueKey : "Start an agent", [
    field("f-repo", "Repository path", repo, "A git repository on this computer"),
    field("f-task", issueKey ? "Extra instructions" : "Task", task),
    field("f-role", "Role", role), field("f-name", "Name", name), field("f-issue", "Jira ticket", issue),
    field("f-model", "Model", model, "For this agent only; switch any time from its page"),
  ], "Start", async () => {
    const body = { repo: repo.value.trim(), prompt: task.value.trim(), role: role.value, name: name.value.trim(), issue: issue.value.trim(), model: model.value === "default" ? "" : model.value };
    if (!body.repo) throw new Error("Enter the repository path.");
    if (!body.prompt && !body.issue) throw new Error("Describe the task or enter a Jira ticket.");
    const s = await api("POST", "/api/v1/sessions", body);
    store.set("orbyte.repo", body.repo);
    flash(s.name + " joined the crew as " + s.roleLabel);
  });
}

const MODELS = [["default", "Default", "Claude Code's default for your plan"], ["opus", "Opus", "Complex work"],
  ["sonnet", "Sonnet", "Fast, efficient everyday work"], ["haiku", "Haiku", "Quickest, cheapest"], ["fable", "Fable", "Needs Fable access"]];

function modelLabel(m) {
  const k = MODELS.find(([id]) => id === (m || "default"));
  return k ? k[1] : m;
}

function modelPicker(prefix, current) {
  const cur = current || "default";
  const known = MODELS.some(([id]) => id === cur);
  const custom = h("input", { id: prefix + "-custom", placeholder: "or a model id, e.g. claude-sonnet-5-5", value: known ? "" : cur });
  const radios = MODELS.map(([id, label, hint]) => h("label", {},
    h("input", { type: "radio", name: prefix + "-model", value: id, checked: id === cur }), label, h("span", { class: "muted" }, hint)));
  return { el: h("div", { class: "choices" }, radios, custom),
    value: () => custom.value.trim() || (radios.map((l) => l.querySelector("input")).find((r) => r.checked) || {}).value || "default" };
}

function modelDialog(s, preset) {
  const picker = modelPicker("mdl", preset || s.model);
  modal("Model for " + s.name, [
    h("p", { class: "muted" }, s.name + " restarts on the new model in the same folder with its conversation kept. " +
      "Only this agent changes: your own Claude Code default and the other agents stay as they are."),
    picker.el,
  ], "Switch model", async () => {
    const model = picker.value();
    try {
      await api("POST", `/api/v1/sessions/${s.id}/model`, { model });
      flash(s.name + " restarted on " + modelLabel(model));
    } catch (e) {
      if (!/middle of a step/.test(e.message)) throw e;
      setTimeout(() => modal("Switch " + s.name + " now?", [h("p", {}, s.name + " is in the middle of a step. Switching restarts it and stops that step; the conversation is kept, so you can ask it to carry on.")],
        "Switch anyway", async () => { await api("POST", `/api/v1/sessions/${s.id}/model`, { model, force: true }); flash(s.name + " restarted on " + modelLabel(model)); }), 0);
    }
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
          h("div", {}, h("div", { class: "key" }, i.key + " · " + (i.type || "") + " · " + (i.status || "")), h("div", {}, i.summary)),
          h("button", { class: "btn", type: "button", onclick: () => planStartDialog(i.key) }, "Plan"),
          h("button", { class: "btn", type: "button", onclick: () => spawnDialog(i.key) }, "Start"))))
      : h("p", { class: "muted" }, "No tickets match.");
    modal("Jira tickets", [h("p", { class: "muted" }, jql), list], "", null);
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
$("drawer").addEventListener("click", (e) => { if (e.target === $("drawer")) closeDrawer(); });
document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") return;
  if (!$("modal").hidden) closeModal(); else if (openId) closeDrawer();
});
$("new-btn").addEventListener("click", () => spawnDialog());
$("add-agent").addEventListener("click", () => spawnDialog());
$("jira-btn").addEventListener("click", jiraDialog);
$("plan-btn").addEventListener("click", () => planStartDialog());
$("core-btn").addEventListener("click", async () => {
  try {
    const core = await api("POST", "/api/v1/core", {});
    if (!sessions.find((s) => s.id === core.id)) sessions.push(core);
    openDrawer(core.id);
  } catch (e) { flash(e.message, true); }
});
$("needs-you").addEventListener("click", () => {
  const pp = plans.find((p) => p.status === "proposed");
  if (pp) return planDialog(pp.key);
  const s = sessions.find((x) => !x.terminated && (x.status === "needs_input" || x.status === "pr_ready"));
  if (s) openDrawer(s.id); else flash("Nothing needs you right now.");
});
$("d-send").addEventListener("submit", async (e) => {
  e.preventDefault();
  const msg = $("d-msg").value.trim();
  if (!msg || !openId) return;
  const mm = msg.match(/^\/model\b\s*(\S*)/);
  if (mm) {
    // Claude Code's /model also changes your default for every new session.
    const s = sessions.find((x) => x.id === openId);
    $("d-msg").value = "";
    if (s) modelDialog(s, mm[1]);
    return;
  }
  const btn = $("d-send").querySelector("button");
  btn.disabled = true;
  try {
    const x = await api("POST", `/api/v1/sessions/${openId}/send`, { message: msg });
    $("d-msg").value = "";
    const i = sessions.findIndex((y) => y.id === x.id);
    if (i >= 0) { sessions[i] = x; fillDrawer(); }
    pollScreen();
  } catch (err) { flash(err.message, true); }
  btn.disabled = false;
});
$("d-model").addEventListener("click", () => {
  const s = sessions.find((x) => x.id === openId);
  if (s) modelDialog(s);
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
    $("foot").textContent = "Daemon connected · " + (info.version || "");
    render();
  });
  es.addEventListener("plans", (e) => {
    plans = JSON.parse(e.data);
    render();
  });
  es.onerror = () => { $("foot").textContent = "Daemon not reachable, retrying…"; };
}

(async () => {
  try {
    info = await api("GET", "/api/v1/info");
    $("jira-btn").hidden = !info.jira;
  } catch (e) { flash("Cannot reach the ORBYTE daemon: " + e.message, true); }
  connect();
})();
