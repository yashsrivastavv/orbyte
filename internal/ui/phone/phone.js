// Orbyte on your phone: what needs you, each mission's conversation, and the
// plan review. Talks only to the phone listener's small API.
"use strict";

const $ = (id) => document.getElementById(id);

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

class Unpaired extends Error {}

async function api(method, path, body) {
  const opts = { method, headers: {}, credentials: "same-origin" };
  if (method !== "GET") {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body || {});
  }
  const res = await fetch(path, opts);
  let data = {};
  try { data = await res.json(); } catch { /* empty */ }
  if (res.status === 401) throw new Unpaired(data.error || "Not paired");
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

function ago(iso) {
  const d = (Date.now() - new Date(iso).getTime()) / 1000;
  if (!isFinite(d) || d < 0) return "now";
  if (d < 60) return "now";
  if (d < 3600) return Math.round(d / 60) + "m";
  if (d < 86400) return Math.round(d / 3600) + "h";
  return Math.round(d / 86400) + "d";
}

// av: a crew member's robot face (the same as on the desktop board) on its
// role's tint; Core and anything else get a letter.
function av(name, role) {
  if (role === "core") return h("span", { class: "av av-core", "aria-hidden": "true" }, h("img", { src: "/core.svg", alt: "" }));
  const el = h("span", { class: "av r-" + (role || "dev") + (["dev", "qa", "review"].includes(role) && name ? " av-face" : ""), "aria-hidden": "true" });
  if (el.classList.contains("av-face")) {
    const img = h("img", { class: "av-photo", src: avatarFor(name), alt: "", loading: "lazy" });
    img.addEventListener("error", () => img.replaceWith(botFace(name)), { once: true });
    el.append(img);
  }
  else el.textContent = (name || "?")[0].toUpperCase();
  return el;
}

// avatarFor: each crew member's portrait (static/avatars/01-30). The default
// names have their own; any other name gets one picked by its hash, so the
// same agent always has the same face.
const AVATAR_OF = { forge: 1, anvil: 4, atlas: 3, bolt: 23, rivet: 14, sentry: 7, probe: 6, warden: 18, lens: 10, prism: 17, optic: 5 };
function avatarFor(name) {
  const key = String(name).toLowerCase();
  let n = AVATAR_OF[key];
  if (!n) {
    let x = 2166136261;
    for (const ch of key) { x ^= ch.codePointAt(0); x = Math.imul(x, 16777619) >>> 0; }
    n = (x % 30) + 1;
  }
  return "/avatars/" + String(n).padStart(2, "0") + ".webp";
}

// botFace draws a small robot face picked by the name, so every agent looks
// different and the same agent always looks the same: head shape, eyes,
// mouth and antenna each come from a different part of the name's hash.
function botFace(name) {
  let n = 2166136261;
  for (const ch of String(name).toLowerCase()) { n ^= ch.codePointAt(0); n = Math.imul(n, 16777619) >>> 0; }
  const pick = (k, shift) => (n >>> shift) % k;
  const NS = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(NS, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("class", "bot");
  const add = (tag, attrs) => {
    const el = document.createElementNS(NS, tag);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
    svg.append(el);
    return el;
  };
  const ink = "currentColor";
  // Antenna: none, one, two, or a bolt.
  switch (pick(4, 0)) {
    case 1: add("line", { x1: 12, y1: 3.2, x2: 12, y2: 6.5, stroke: ink, "stroke-width": 1.4, "stroke-linecap": "round" }); add("circle", { cx: 12, cy: 2.6, r: 1.3, fill: ink }); break;
    case 2: add("path", { d: "M8.5 6.5 7 3.5M15.5 6.5 17 3.5", stroke: ink, "stroke-width": 1.4, "stroke-linecap": "round" }); break;
    case 3: add("path", { d: "M12.6 2.6 11 5h2l-1.6 2.4", stroke: ink, "stroke-width": 1.3, fill: "none", "stroke-linecap": "round", "stroke-linejoin": "round" }); break;
  }
  // Head: rounded square, circle, wide, or with ears.
  const head = pick(4, 2);
  if (head === 1) add("circle", { cx: 12, cy: 14, r: 7.6, fill: ink, "fill-opacity": 0.22, stroke: ink, "stroke-width": 1.5 });
  else if (head === 2) add("rect", { x: 3.2, y: 8, width: 17.6, height: 12, rx: 4, fill: ink, "fill-opacity": 0.22, stroke: ink, "stroke-width": 1.5 });
  else {
    add("rect", { x: 5, y: 7, width: 14, height: 13.6, rx: head === 3 ? 3 : 4.5, fill: ink, "fill-opacity": 0.22, stroke: ink, "stroke-width": 1.5 });
    if (head === 3) { add("rect", { x: 2.6, y: 11.5, width: 2.4, height: 5, rx: 1, fill: ink }); add("rect", { x: 19, y: 11.5, width: 2.4, height: 5, rx: 1, fill: ink }); }
  }
  // Eyes: dots, tall ovals, a visor, or one big eye.
  switch (pick(4, 4)) {
    case 0: add("circle", { cx: 9.3, cy: 13, r: 1.6, fill: ink }); add("circle", { cx: 14.7, cy: 13, r: 1.6, fill: ink }); break;
    case 1: add("rect", { x: 8.3, y: 11, width: 2, height: 4, rx: 1, fill: ink }); add("rect", { x: 13.7, y: 11, width: 2, height: 4, rx: 1, fill: ink }); break;
    case 2: add("rect", { x: 7.4, y: 11.6, width: 9.2, height: 2.8, rx: 1.4, fill: ink }); break;
    case 3: add("circle", { cx: 12, cy: 13, r: 2.6, fill: "none", stroke: ink, "stroke-width": 1.5 }); add("circle", { cx: 12, cy: 13, r: 1, fill: ink }); break;
  }
  // Mouth: a line, a smile, a grille, or none.
  switch (pick(4, 6)) {
    case 0: add("line", { x1: 10, y1: 17.4, x2: 14, y2: 17.4, stroke: ink, "stroke-width": 1.4, "stroke-linecap": "round" }); break;
    case 1: add("path", { d: "M9.6 16.6q2.4 2 4.8 0", stroke: ink, "stroke-width": 1.4, fill: "none", "stroke-linecap": "round" }); break;
    case 2: add("path", { d: "M9.5 17.4h5M10.8 16.4v2M13.2 16.4v2", stroke: ink, "stroke-width": 1.1, "stroke-linecap": "round" }); break;
  }
  return svg;
}

let toastTimer = null;
function toast(text) {
  const t = $("toast");
  t.textContent = text;
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.hidden = true; }, 3500);
}

function online(up, text) {
  $("online").className = "online " + (up ? "up" : "down");
  $("host").textContent = text;
}

// ----- routing -----
let timer = null;
let tab = "waiting";

function go(path) {
  history.pushState(null, "", path);
  route();
}

document.addEventListener("click", (e) => {
  const ext = e.target.closest("a[target=_blank]");
  if (ext && nativeApp) { e.preventDefault(); nativeApp.postMessage({ open: ext.href }); return; }
  const a = e.target.closest("a[data-go]");
  if (!a) return;
  e.preventDefault();
  go(a.getAttribute("href"));
});
window.addEventListener("popstate", route);

function route() {
  clearTimeout(timer);
  const pair = location.hash.match(/^#pair=(.*)$/);
  if (pair) return pairView(decodeURIComponent(pair[1]));
  const p = location.pathname;
  let m;
  if ((m = p.match(/^\/m\/([\w-]+)$/))) return missionView(m[1]);
  if ((m = p.match(/^\/p\/([\w-]+)$/))) return planView(m[1]);
  return inboxView();
}

// Inside the Orbyte iPhone app, pairing is the app's job (its QR scanner).
const nativeApp = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.orbyte;
if (nativeApp) document.documentElement.classList.add("in-app");

function failed(err) {
  if (err instanceof Unpaired) {
    if (nativeApp) { nativeApp.postMessage({ unpaired: true }); return true; }
    pairView("");
    return true;
  }
  online(false, "Computer offline");
  return false;
}

// ----- pairing -----
function deviceName() {
  const ua = navigator.userAgent;
  if (/iPhone/.test(ua)) return "iPhone";
  if (/iPad/.test(ua)) return "iPad";
  if (/Android/.test(ua)) return "Android phone";
  return "Phone";
}

function pairView(code) {
  online(false, "Not paired");
  const codeIn = h("input", { type: "text", id: "pair-code", value: code || "", autocomplete: "one-time-code", autocapitalize: "characters", spellcheck: "false", placeholder: "ABCD-EFGH" });
  const nameIn = h("input", { type: "text", id: "pair-name", value: deviceName(), autocomplete: "off" });
  const err = h("p", { class: "err", role: "alert" });
  const btn = h("button", { class: "btn btn-p", type: "submit" }, "Pair this phone");
  const form = h("form", { class: "item" },
    h("div", { class: "field" }, h("label", { for: "pair-code" }, "Pairing code"), codeIn),
    h("div", { class: "field" }, h("label", { for: "pair-name" }, "Name for this phone"), nameIn),
    err, btn);
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    btn.disabled = true;
    err.textContent = "";
    try {
      await api("POST", "/pair", { code: codeIn.value, name: nameIn.value });
      history.replaceState(null, "", "/");
      toast("Paired. Orbyte will show here what needs you.");
      route();
    } catch (x) { err.textContent = x.message; btn.disabled = false; }
  });
  $("main").replaceChildren(
    h("h1", {}, "Pair this phone"),
    h("p", { class: "meta" }, "On your computer, open Orbyte › Settings › Phone and press Pair a phone. Enter the code it shows, or open its link here."),
    form);
}

// ----- inbox -----
let lastState = null;

async function inboxView() {
  try {
    lastState = await api("GET", "/api/state");
    online(true, lastState.host || "Online");
    renderInbox(lastState);
  } catch (e) { if (failed(e)) return; if (!lastState) $("main").replaceChildren(h("p", { class: "empty" }, "Can't reach your computer. Is Orbyte running and are you on its network?")); }
  timer = setTimeout(inboxView, 4000);
}

function renderInbox(st) {
  const needs = st.needs || [];
  const crew = st.crew || [];
  const tabs = h("div", { class: "tabs", role: "tablist", "aria-label": "Show" },
    h("button", { type: "button", role: "tab", "aria-selected": String(tab === "waiting"), onclick: () => { tab = "waiting"; renderInbox(st); } }, "Waiting on you · " + needs.length),
    h("button", { type: "button", role: "tab", "aria-selected": String(tab === "running"), onclick: () => { tab = "running"; renderInbox(st); } }, "Crew · " + crew.length));
  const body = tab === "waiting"
    ? (needs.length ? needs.map(needCard) : [h("p", { class: "empty" }, "Nothing needs you. " + crew.length + (crew.length === 1 ? " agent is" : " agents are") + " at work.")])
    : [crewList(crew)];
  $("main").replaceChildren(h("h1", {}, "Needs you", h("span", { class: "count" }, String(needs.length))), tabs, ...body);
}

function splitAsk(text) {
  const m = (text || "").match(/^(Wants to use [^:]+):\s*(.+)$/s);
  return m ? [m[1], m[2]] : [text, null];
}

function needCard(n) {
  const when = h("span", { class: "meta" }, n.mission ? h("span", { class: "mono" }, n.mission) : null, n.mission ? " · " : "", ago(n.at));
  if (n.kind === "plan") {
    const tasks = (n.plan && n.plan.tasks) || [];
    return h("article", { class: "item" },
      h("div", { class: "item-h" }, h("span", { class: "kind" }, av("Core", "core"), "Core · plan ready"), when),
      h("div", { class: "item-body" }, n.text || "A plan", h("span", { class: "meta" }, tasks.length + " tasks" + (n.plan && n.plan.repo ? " in " + n.plan.repo : ""))),
      h("div", { class: "acts" }, h("a", { class: "btn btn-p", href: "/p/" + encodeURIComponent(n.mission), "data-go": true }, "Review plan")));
  }
  if (n.kind === "merge") {
    const pr = n.pr || {};
    return h("article", { class: "item" },
      h("div", { class: "item-h" }, h("span", { class: "kind" }, h("span", { class: "av r-ok", "aria-hidden": "true" }, "✓"), "Ready to merge"), when),
      h("div", { class: "item-body" }, (pr.number ? "#" + pr.number + " " : "") + (pr.title || n.text), h("span", { class: "checks" }, "✓ CI passing")),
      h("div", { class: "acts" },
        h("a", { class: "btn", href: "/m/" + n.id, "data-go": true }, "Open mission"),
        pr.url ? h("a", { class: "btn btn-p", href: pr.url, target: "_blank", rel: "noopener" }, "Merge on " + (pr.provider === "gitlab" ? "GitLab" : "GitHub")) : null));
  }
  if (n.kind === "signoff") {
    return h("article", { class: "item attn" },
      h("div", { class: "item-h" }, h("span", { class: "kind" }, av(n.name, n.role), n.name + " · done, sign-off"), when),
      h("a", { class: "item-body", href: "/m/" + n.id, "data-go": true }, h("span", {}, n.text), h("span", { class: "meta" }, changeLine(n.signOff))),
      h("div", { class: "acts" }, h("a", { class: "btn btn-p", href: "/m/" + n.id, "data-go": true }, "Review changes")));
  }
  if (n.kind === "choice") {
    return h("article", { class: "item attn" },
      h("div", { class: "item-h" }, h("span", { class: "kind" }, av(n.name, n.role), n.name + " · before it starts"), when),
      h("a", { class: "item-body", href: "/m/" + n.id, "data-go": true }, h("span", {}, "Claude Code asks: " + n.text)),
      h("div", { class: "acts acts-col" }, choiceBtns(n.id, n.options || [])));
  }
  const [what, cmd] = splitAsk(n.text);
  return h("article", { class: "item attn" },
    h("div", { class: "item-h" }, h("span", { class: "kind" }, av(n.name, n.role), n.name + " · " + (n.kind === "permission" ? "permission" : "question")), when),
    h("a", { class: "item-body", href: "/m/" + n.id, "data-go": true }, h("span", {}, what), cmd ? h("span", { class: "cmd" }, cmd) : null),
    h("div", { class: "acts" }, n.kind === "permission"
      ? [answerBtn(n.id, "deny", "Deny"), answerBtn(n.id, "allow", "Allow once", true)]
      : [h("a", { class: "btn btn-p", href: "/m/" + n.id, "data-go": true }, "Answer")]));
}

function changeLine(so) {
  if (!so) return "";
  const n = (so.commits || []).length + (so.more || 0), f = (so.files || []).length;
  // A merge (the agent merging the latest base in) is not its work: what it
  // brought in is not counted, and it is named apart.
  const m = (so.merges || []).length;
  return n + " commit" + (n === 1 ? "" : "s") + (m ? (m === 1 ? " and a merge" : " and " + m + " merges") : "") + " · " + f + " file" + (f === 1 ? "" : "s") + " · +" + so.added + " −" + so.deleted;
}

// A finished Dev's changes on the mission page: approve or send back.
function signOffPanel(a, m) {
  const so = m.signOff, checks = new Set(m.checks || ["qa", "review"]);
  const note = h("textarea", { class: "note", rows: "3", placeholder: "Note: for QA/Review when approving, or what to change" });
  const box = (role, label) => {
    const c = h("input", { type: "checkbox" });
    c.checked = checks.has(role);
    c.addEventListener("change", () => { c.checked ? checks.add(role) : checks.delete(role); });
    return h("label", { class: "check" }, c, " " + label);
  };
  const send = async (body, label, btn) => {
    btn.disabled = true;
    try {
      const r = await api("POST", "/api/missions/" + a.id + "/signoff", body);
      toast(r.plan ? "Approved. Plan " + r.plan + " carries on." : (r.started || []).length ? "Approved. " + r.started.join(", ") : label);
    } catch (x) { if (!failed(x)) toast(x.message); }
    route();
  };
  const approve = h("button", { class: "btn btn-p", type: "button" }, "Approve");
  approve.onclick = () => send({ action: "approve", send: m.inPlan ? ["qa", "review"] : [...checks], note: note.value.trim() }, "Approved", approve);
  const back = h("button", { class: "btn", type: "button" }, "Ask for changes");
  back.onclick = () => { if (!note.value.trim()) { toast("Write what to change first"); note.focus(); return; } send({ action: "changes", note: note.value.trim() }, "Sent back to " + a.name, back); };
  return h("div", { class: "callout so", role: "status" },
    h("b", {}, a.name + " is done: approve its changes?"),
    h("span", { class: "meta" }, changeLine(so)),
    so.summary ? h("div", { class: "so-summary" }, inline(so.summary)) : null,
    h("details", {}, h("summary", {}, "Commits and files"),
      h("ul", { class: "so-list" }, (so.commits || []).map((c) => h("li", { class: "mono" }, c))),
      h("ul", { class: "so-list" }, (so.files || []).map((f) => h("li", {}, h("span", { class: "mono" }, f.path), h("span", { class: "meta" }, f.binary ? " binary" : " +" + f.added + " −" + f.deleted))))),
    m.inPlan ? h("span", { class: "meta" }, "Approving lets plan " + m.inPlan + " carry on.") : h("div", { class: "acts" }, h("span", { class: "meta" }, "Then:"), box("qa", "QA"), box("review", "Review")),
    note,
    h("div", { class: "acts" }, back, approve));
}

// The options of a Claude Code menu; the first is its default.
function choiceBtns(id, options) {
  return options.map((o, i) => answerBtn(id, String(i + 1), o, i === 0));
}

function answerBtn(id, choice, label, primary) {
  return h("button", { class: "btn" + (primary ? " btn-p" : ""), type: "button", onclick: async (e) => {
    e.currentTarget.disabled = true;
    try { await api("POST", "/api/missions/" + id + "/answer", { choice }); toast(label + " sent"); }
    catch (x) { if (!failed(x)) toast(x.message); }
    route();
  } }, label);
}

const STATUS = {
  working: ["Working", "ok"], starting: ["Starting", ""], idle: ["Idle", ""], needs_input: ["Waiting on you", "you"],
  pr_ready: ["Ready to merge", "you"], ci_failed: ["Fixing CI", "bad"], ci_pending: ["CI running", ""],
  merge_conflict: ["Resolving a conflict", "bad"], pr_open: ["PR open", ""], exited: ["Stopped", "bad"], merged: ["Merged", "ok"],
  sign_off: ["Done, waiting for your sign-off", "you"], paused: ["Paused at its usage limit", ""],
};

function crewList(crew) {
  if (!crew.length) return h("p", { class: "empty" }, "No agents running.");
  return h("ul", { class: "crew" }, crew.map((a) => {
    const [label, tone] = STATUS[a.status] || [a.status, ""];
    return h("li", {}, h("a", { href: "/m/" + a.id, "data-go": true, class: a.needs ? "attn" : "" },
      av(a.name, a.role),
      h("span", { class: "who" }, h("span", {}, a.name + " ", h("span", { class: "meta" }, roleLabel(a.role))),
        h("span", { class: "st " + tone }, label + (a.mission ? " · " + a.mission : "")))));
  }));
}

function roleLabel(r) { return { dev: "Dev", qa: "QA", review: "Review", core: "Core" }[r] || r; }

// ----- mission -----
async function missionView(id) {
  try {
    const m = await api("GET", "/api/missions/" + encodeURIComponent(id));
    online(true, lastState ? lastState.host : "Online");
    renderMission(m);
  } catch (e) { if (failed(e)) return; toast(e.message); }
  timer = setTimeout(() => missionView(id), 3000);
}

function renderMission(m) {
  const a = m.agent;
  const [label] = STATUS[a.status] || [a.status];
  const keepDraft = $("msg") ? $("msg").value : "";
  const parts = [
    h("a", { class: "back", href: "/", "data-go": true }, "‹ Needs you"),
    h("div", { class: "kind" }, av(a.name, a.role), a.name + " · " + roleLabel(a.role) + (a.mission ? " · " + a.mission : "")),
    h("h2", {}, m.title || a.name),
    h("span", { class: "meta" }, label),
  ];
  if (a.status === "sign_off" && m.signOff) {
    parts.push(signOffPanel(a, m));
  } else if (a.status === "needs_input" && m.asking) {
    parts.push(h("div", { class: "callout", role: "status" },
      h("b", {}, "Claude Code asks before " + a.name + " can start"), h("span", {}, m.asking.question),
      h("div", { class: "acts acts-col" }, choiceBtns(a.id, m.asking.options || []))));
  } else if (a.status === "needs_input") {
    const [what, cmd] = splitAsk(m.attention || "Waiting for your input");
    const permission = m.activity === "blocked" || /wants to use/i.test(m.attention || "");
    parts.push(h("div", { class: "callout", role: "status" },
      h("b", {}, a.name + " needs you"), h("span", {}, what), cmd ? h("span", { class: "cmd" }, cmd) : null,
      permission ? h("div", { class: "acts" }, answerBtn(a.id, "deny", "Deny"), answerBtn(a.id, "always", "Allow always"), answerBtn(a.id, "allow", "Allow once", true))
        : h("span", { class: "meta" }, "Answer below.")));
  }
  if (a.pr) {
    parts.push(h("div", { class: "acts" }, h("a", { class: "btn" + (a.status === "pr_ready" ? " btn-p" : ""), href: a.pr.url, target: "_blank", rel: "noopener" },
      (a.status === "pr_ready" ? "Merge #" : "Open #") + a.pr.number + " on " + (a.pr.provider === "gitlab" ? "GitLab" : "GitHub"))));
  }
  const chat = h("div", { class: "chat", "aria-label": "Conversation" }, (m.chat || []).map((it) => chatItem(it, a.name)));
  if (!(m.chat || []).length) chat.append(h("p", { class: "meta" }, "No conversation yet."));
  const msg = h("textarea", { id: "msg", rows: "1", placeholder: "Message " + a.name + "…", "aria-label": "Message " + a.name });
  msg.value = keepDraft;
  const send = h("button", { class: "btn btn-p", type: "submit" }, "Send");
  const form = h("form", { class: "composer" }, msg, send);
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const text = msg.value.trim();
    if (!text) return;
    send.disabled = true;
    try { await api("POST", "/api/missions/" + a.id + "/send", { text }); msg.value = ""; toast("Sent to " + a.name); }
    catch (x) { if (!failed(x)) toast(x.message); }
    send.disabled = false;
  });
  const focused = document.activeElement === $("msg");
  $("main").replaceChildren(...parts, chat, form);
  if (focused) msg.focus();
}

function toolName(t) {
  return { Bash: "Ran", Read: "Read", Edit: "Edited", MultiEdit: "Edited", Write: "Wrote", Grep: "Searched", Glob: "Listed",
    WebFetch: "Fetched", WebSearch: "Searched the web", TodoWrite: "Updated its to-dos", Task: "Sub-agent", Agent: "Sub-agent" }[t] || t;
}

// `code` and **bold** in Claude's replies, built as DOM (never as HTML).
function inline(t) {
  const parts = [];
  const re = /`([^`]+)`|\*\*([^*]+)\*\*/g;
  let last = 0, m;
  while ((m = re.exec(t))) {
    if (m.index > last) parts.push(t.slice(last, m.index));
    parts.push(m[1] !== undefined ? h("code", { class: "ic" }, m[1]) : h("b", {}, m[2]));
    last = re.lastIndex;
  }
  if (last < t.length) parts.push(t.slice(last));
  return parts;
}

function chatItem(it, name) {
  if (it.kind === "assistant") {
    const text = (it.text || "").replace(/```\w*\n?/g, "");
    return h("div", { class: "c-msg" }, h("span", { class: "c-who" }, name), h("div", { class: "c-body" }, inline(text)));
  }
  if (it.kind === "user" && it.updates && it.updates.length) {
    const n = it.updates.length;
    const d = h("details", { class: "c-updates" },
      h("summary", {}, it.text ? n + " crew update" + (n === 1 ? "" : "s") + " went to Core with your message" : "Orbyte told Core about " + n + " crew update" + (n === 1 ? "" : "s")),
      h("ul", {}, it.updates.map((u) => h("li", {}, u))));
    return it.text ? h("div", { class: "c-pair" }, d, chatItem(Object.assign({}, it, { updates: null }), name)) : d;
  }
  if (it.kind === "user") {
    const from = it.from || "You";
    return h("div", { class: "c-msg c-user" + (from === "You" ? "" : " c-other") + (it.task ? " c-task" : "") },
      h("span", { class: "c-who" }, it.task ? "Task · from " + from : from), h("div", { class: "c-body" }, it.text));
  }
  if (it.kind === "tool") {
    return h("div", { class: "c-tool" }, h("span", { class: "dot " + (it.error ? "bad" : it.done ? "ok" : ""), "aria-hidden": "true" }),
      h("b", {}, toolName(it.tool)), it.input ? h("span", { class: "mono" }, it.input) : null, it.error ? h("span", { class: "meta" }, "(failed)") : null);
  }
  return h("div", { class: "c-note" }, it.text);
}

// ----- plan -----
async function planView(key) {
  try {
    const p = await api("GET", "/api/plans/" + encodeURIComponent(key));
    online(true, lastState ? lastState.host : "Online");
    renderPlan(p);
  } catch (e) { if (failed(e)) return; toast(e.message); }
}

function renderPlan(p) {
  const fb = h("textarea", { id: "fb", rows: "3", placeholder: "What Core should change" });
  const approve = h("button", { class: "btn btn-p", type: "button" }, "Approve and start");
  const revise = h("button", { class: "btn", type: "button" }, "Ask for changes");
  approve.addEventListener("click", async () => {
    approve.disabled = true;
    try { await api("POST", "/api/plans/" + p.key + "/approve", {}); toast("Approved: the crew is starting"); go("/"); }
    catch (x) { if (!failed(x)) toast(x.message); approve.disabled = false; }
  });
  revise.addEventListener("click", async () => {
    if (!fb.value.trim()) { fb.focus(); toast("Say what Core should change"); return; }
    revise.disabled = true;
    try { await api("POST", "/api/plans/" + p.key + "/revise", { feedback: fb.value }); toast("Sent to Core"); go("/"); }
    catch (x) { if (!failed(x)) toast(x.message); revise.disabled = false; }
  });
  const proposed = p.status === "proposed";
  $("main").replaceChildren(
    h("a", { class: "back", href: "/", "data-go": true }, "‹ Needs you"),
    h("div", { class: "kind" }, av("Core", "core"), "Plan " + p.key + (p.repo ? " · " + p.repo : "")),
    h("h2", {}, p.summary || "Plan " + p.key),
    ...(p.tasks || []).map((t) => h("div", { class: "task" }, h("span", { class: "av r-" + (t.role || "dev"), "aria-hidden": "true" }, roleLabel(t.role)[0]),
      h("div", { class: "t-body" }, h("span", { class: "t-title" }, t.title),
        h("span", { class: "meta" }, roleLabel(t.role) + ((t.dependsOn || []).length ? " · after " + t.dependsOn.join(", ") : "") + " · " + t.status)))),
    proposed ? h("div", { class: "field" }, h("label", { for: "fb" }, "Ask Core for changes"), fb) : h("p", { class: "meta" }, "This plan is " + p.status + "."),
    proposed ? h("div", { class: "acts" }, revise, approve) : null);
}

// ----- theme -----
$("theme").addEventListener("click", () => {
  const t = document.documentElement.getAttribute("data-theme") === "light" ? "dark" : "light";
  document.documentElement.setAttribute("data-theme", t);
  try { localStorage.setItem("orbyte.theme", t); } catch { /* private mode */ }
});

route();
