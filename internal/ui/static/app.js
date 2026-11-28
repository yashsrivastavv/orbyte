// ORBYTE desktop UI. Plain JavaScript; every value from the daemon is
// inserted as text (never as HTML), because tickets and agents write it.
"use strict";

const $ = (id) => document.getElementById(id);
let sessions = [];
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
  ["dev", "Dev", "dev", "D"], ["qa", "QA", "qa", "Q"], ["review", "Review", "review", "R"],
  ["ci", "PR & CI", "core", "#"], ["ready", "Ready to merge", "ok", "✓"], ["done", "Done", "core", "·"],
];

function roleLetter(r) { return { dev: "D", qa: "Q", review: "R", core: "C" }[r] || "D"; }

function title(s) {
  let t = (s.prompt || "").split("\n")[0];
  t = t.replace(/^Jira ticket [A-Z][A-Z0-9]+-\d+:\s*/, "").replace(/^Review the work of /, "Review: ");
  return t || "(no task)";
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
  const needs = live.filter((s) => s.status === "needs_input" || s.status === "pr_ready").length;
  $("needs-you").textContent = needs + (needs === 1 ? " needs you" : " need you");
  $("core-line").textContent = live.length + (live.length === 1 ? " agent" : " agents") + " in orbit" +
    (info.maxAgents ? " · limit " + info.maxAgents : "");

  const crew = $("crew");
  crew.replaceChildren(...live.map((s) =>
    h("li", { tabindex: "0", onclick: () => openDrawer(s.id), onkeydown: (e) => { if (e.key === "Enter") openDrawer(s.id); } },
      h("span", { class: "dot role-" + s.role }, roleLetter(s.role)),
      h("span", { class: "who" }, h("span", {}, s.name), h("span", { class: "muted" }, s.roleLabel + " · " + (s.mission || title(s)))))));
  if (!live.length) crew.append(h("li", { class: "muted" }, "No agents yet"));

  const board = $("board");
  board.replaceChildren(...COLUMNS.map(([key, label, color, letter]) => {
    let items = sessions.filter((s) => column(s) === key);
    if (key === "done") items = items.slice(-8).reverse();
    return h("section", { class: "col", "aria-label": label },
      h("div", { class: "col-h" },
        h("span", { class: "row" }, h("span", { class: "dot role-" + color }, letter), label),
        h("span", { class: "muted" }, String(items.length))),
      items.length ? items.map(card) : h("div", { class: "empty" }, "Nothing here"));
  }));
  if (openId) fillDrawer();
}

function card(s) {
  const [label, tone] = STATUS[s.status] || [s.status, ""];
  const cls = "card" + (tone ? " " + tone : "");
  return h("button", { class: cls, type: "button", onclick: () => openDrawer(s.id) },
    h("span", { class: "key" }, (s.mission || s.id) + (s.pr ? " · " + prLabel(s.pr) : "")),
    h("span", { class: "ttl" }, title(s)),
    h("span", { class: "chip chip-" + s.role }, h("span", { class: "dot role-" + s.role }, roleLetter(s.role)), "In " + s.name + "'s hands"),
    h("span", { class: "state " + tone }, label + (s.activityAt ? " · " + ago(s.activityAt) : "")));
}

// ----- drawer -----

function openDrawer(id) {
  openId = id;
  $("drawer").hidden = false;
  fillDrawer();
  pollScreen();
  $("d-msg").focus();
}

function closeDrawer() {
  openId = null;
  $("drawer").hidden = true;
  clearTimeout(screenTimer);
}

function fillDrawer() {
  const s = sessions.find((x) => x.id === openId);
  if (!s) return closeDrawer();
  const [label, tone] = STATUS[s.status] || [s.status, ""];
  $("d-key").textContent = (s.mission || s.id) + " · " + s.branch;
  $("d-title").textContent = title(s);
  $("d-hands").replaceChildren(h("span", { class: "dot role-" + s.role }, roleLetter(s.role)),
    h("div", {}, h("b", {}, "In " + s.roleLabel + " hands: " + s.name), h("div", { class: "state " + tone }, label)));
  const facts = [["Agent", s.name + " (" + s.roleLabel + ")"], ["Branch", s.branch], ["Worktree", s.worktree], ["Repository", s.remoteUrl || s.repoPath]];
  $("d-facts").replaceChildren(...facts.flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, h("code", {}, v || "-"))]));

  const prBox = $("d-pr");
  prBox.replaceChildren();
  if (s.pr) {
    const failed = (s.pr.checks || []).filter((c) => c.failed);
    prBox.append(h("div", {}, h("a", { href: s.pr.url, target: "_blank", rel: "noopener" }, (s.pr.provider === "gitlab" ? "Merge request " : "Pull request ") + prLabel(s.pr)),
      " · " + s.pr.state + " · CI " + s.pr.ci + (s.pr.conflict ? " · conflicts" : "")));
    if (failed.length) prBox.append(h("ul", { class: "checks" }, failed.map((c) => h("li", {}, "✗ ", c.url ? h("a", { href: c.url, target: "_blank", rel: "noopener" }, c.name) : c.name))));
  }

  const acts = [];
  if (!s.terminated && s.role === "dev" && !s.pr) acts.push(h("button", { class: "btn", type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/pr`, {}), "PR opened") }, "Open PR / MR"));
  if (!s.terminated && s.role === "dev") acts.push(h("button", { class: "btn", type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/review`, {}), "Review started") }, "Start review"));
  acts.push(h("button", { class: "btn", type: "button", onclick: () => renameDialog(s) }, "Rename"));
  if (!s.terminated) acts.push(h("button", { class: "btn danger", type: "button", onclick: () => stopDialog(s) }, "Stop agent"));
  $("d-actions").replaceChildren(...acts);

  $("d-attach").textContent = s.terminated ? "" : "orbyte attach " + s.name;
  $("d-msg-label").textContent = "Message " + s.name;
  $("d-msg").disabled = s.terminated || s.activity === "exited";
}

async function pollScreen() {
  clearTimeout(screenTimer);
  if (!openId) return;
  try {
    const { screen } = await api("GET", `/api/v1/sessions/${openId}/screen`);
    const term = $("d-term");
    const atBottom = term.scrollHeight - term.scrollTop - term.clientHeight < 40;
    const text = (screen || "").replace(/\s+$/, "") || "(no output)";
    if (term.textContent !== text) {
      term.textContent = text;
      if (atBottom) term.scrollTop = term.scrollHeight;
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
          h("div", {}, h("div", { class: "key" }, i.key + " · " + (i.type || "") + " · " + (i.status || "")), h("div", {}, i.summary)),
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
$("needs-you").addEventListener("click", () => {
  const s = sessions.find((x) => !x.terminated && (x.status === "needs_input" || x.status === "pr_ready"));
  if (s) openDrawer(s.id); else flash("Nothing needs you right now.");
});
$("d-send").addEventListener("submit", async (e) => {
  e.preventDefault();
  const msg = $("d-msg").value.trim();
  if (!msg || !openId) return;
  try { await api("POST", `/api/v1/sessions/${openId}/send`, { message: msg }); $("d-msg").value = ""; pollScreen(); }
  catch (err) { flash(err.message, true); }
});

function connect() {
  const es = new EventSource("/api/v1/events");
  es.addEventListener("sessions", (e) => {
    sessions = JSON.parse(e.data);
    $("foot").textContent = "Daemon connected · " + (info.version || "");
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
