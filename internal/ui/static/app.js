// Orbyte desktop UI. Plain JavaScript; every value from the daemon is
// inserted as text (never as HTML), because tickets and agents write it.
"use strict";

const $ = (id) => document.getElementById(id);
let sessions = [];
let plans = [];
let info = {};
let openId = null;
let screenTimer = null;

// h builds an element: h("div", {class: "x", onclick: fn}, "text", child).
// replaceChildren and append turn null into the text "null": skip empty
// parts everywhere, as h() does.
for (const proto of [Element.prototype, DocumentFragment.prototype]) {
  for (const name of ["replaceChildren", "append"]) {
    const orig = proto[name];
    proto[name] = function (...kids) { return orig.apply(this, kids.flat().filter((k) => k !== null && k !== undefined && k !== false)); };
  }
}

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

// API_WAIT: a request that has not answered by then is given up on. Without
// it, one request that never came back (the daemon restarting under it, a
// dead connection, which WebKitGTK keeps around) stopped the panel waiting on
// it for good, until the window was reloaded.
const API_WAIT = { GET: 20000, other: 90000 };
async function api(method, path, body) {
  const ctl = new AbortController();
  const opts = { method, headers: {}, cache: "no-store", signal: ctl.signal };
  if (method !== "GET") {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body || {});
  }
  const timer = setTimeout(() => ctl.abort(), method === "GET" ? API_WAIT.GET : API_WAIT.other);
  let res, text;
  try {
    res = await fetch(path, opts);
    text = await res.text();
  } catch (e) {
    if (e.name === "AbortError") throw new Error("Orbyte did not answer in time. Trying again…");
    throw e;
  } finally {
    clearTimeout(timer);
  }
  const data = text ? JSON.parse(text) : {};
  if (!res.ok) {
    const e = new Error(data.error || res.statusText);
    e.data = data;
    e.status = res.status;
    throw e;
  }
  return data;
}

const store = {
  get(k, d) { try { return localStorage.getItem(k) ?? d; } catch { return d; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch { /* storage unavailable */ } },
};

// ----- derived display -----

// The coding CLI an agent runs on, by name. Terminal agents (no hooks, no
// transcript) are followed from their screen.
const AGENT_LABEL = { claude: "Claude Code", codex: "Codex", antigravity: "Antigravity CLI", gemini: "Gemini CLI", opencode: "OpenCode", copilot: "GitHub Copilot CLI", grok: "Grok Build" };
const TERMINAL_AGENTS = new Set(["antigravity", "gemini", "opencode", "copilot", "grok"]);
function agentLabel(a) { return AGENT_LABEL[a || "claude"] || a; }
function shortAgent(a) { return a && a !== "claude" ? " · " + agentLabel(a).replace(/ CLI$/, "").replace("GitHub ", "") : ""; }

const STATUS = {
  starting: ["Starting", ""], working: ["Working", ""], idle: ["Idle, waiting for a task", ""],
  needs_input: ["Needs you", "attn"], exited: ["Agent exited", "bad"], done: ["Stopped", ""],
  pr_open: ["PR open", ""], ci_pending: ["CI running", ""], ci_failed: ["CI failed, sent back to the agent", "bad"],
  pr_ready: ["CI green, ready for review or merge", "good"], merged: ["Merged", "good"],
  merge_conflict: ["Merge conflict, rebase requested", "bad"],
  paused: ["Paused", ""],
  sign_off: ["Done, waiting for your sign-off", "attn"],
};

function column(s) {
  if (s.status === "merged" || s.terminated) return "done";
  if (s.status === "sign_off") return "dev";
  if (s.pr && s.pr.state === "open") return s.status === "pr_ready" ? "ready" : "review";
  if (s.role === "qa") return "qa";
  if (s.role === "review") return "review";
  return "dev";
}

// folded: a QA or Review agent whose part is over, because it stopped or
// its Dev's work is merged, has no card of its own: the Dev's mission card
// carries its result (in the mission's steps), so one story is one card.
function folded(s) {
  if (!s.reviewOf) return false;
  if (s.terminated) return true;
  const dev = sessions.find((x) => x.id === s.reviewOf);
  return !!dev && column(dev) === "done";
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
  return (s.title || "").replace(/^Review the work of /, "Review: ") || "(no task)";
}

// A QA or Review card names whose work it checks, so it does not read as a
// copy of the Dev card (the task title goes underneath).
function cardTitle(s) {
  if (!s.reviewOf) return title(s);
  const dev = sessions.find((x) => x.id === s.reviewOf);
  const who = dev ? dev.name : "the Dev agent";
  return (s.role === "qa" ? "Testing " : "Reviewing ") + who + "'s work";
}

function fmtTok(n) {
  if (!n) return "0";
  if (n < 1000) return String(n);
  if (n < 1e6) return (n / 1e3).toFixed(1) + "k";
  return (n / 1e6).toFixed(1) + "M";
}

// fmtUSD: "$0.42", "$12.30", "$1,204"; tiny amounts as "<$0.01".
function fmtUSD(v) {
  if (!v) return "$0";
  if (v < 0.01) return "<$0.01";
  if (v < 100) return "$" + v.toFixed(2);
  return "$" + Math.round(v).toLocaleString();
}

function usageText(u) {
  if (!u || !u.messages) return "No usage reported yet";
  const input = u.input + u.cacheWrite + u.cacheRead;
  return fmtTok(input + u.output) + " tokens" + (u.costUsd ? " · ~" + fmtUSD(u.costUsd) + " at API prices" : "") +
    " · " + fmtTok(input) + " in (" + fmtTok(u.cacheRead) + " from cache) · " + fmtTok(u.output) + " out" +
    (u.models && u.models.length ? " · " + u.models.join(", ") : "");
}

function missionUsage(key) {
  const u = { input: 0, output: 0, cacheWrite: 0, cacheRead: 0, messages: 0, models: [] };
  for (const s of sessions) {
    if (s.mission !== key || !s.usage) continue;
    u.input += s.usage.input; u.output += s.usage.output; u.cacheWrite += s.usage.cacheWrite;
    u.cacheRead += s.usage.cacheRead; u.messages += s.usage.messages; u.costUsd = (u.costUsd || 0) + (s.usage.costUsd || 0);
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
  if (d < 48 * 3600) return Math.round(d / 3600) + " h";
  return Math.round(d / 86400) + " days";
}

// ----- rendering -----

function initial(name) { return ((name || "?").trim()[0] || "?").toUpperCase(); }
const ROLE_CLASS = { dev: "r-dev", qa: "r-qa", review: "r-review", core: "r-core" };

// av is an agent's square avatar on its role's tint: a robot face of its
// own for crew members, a letter or mark for everything else.
function av(x, cls) {
  const face = !x.letter && !cls && x.name && ["dev", "qa", "review"].includes(x.role);
  // Core is shown by the Orbyte mark, as on its card.
  if (!x.letter && !cls && x.role === "core") {
    return h("span", { class: "av av-core", "aria-hidden": "true" }, h("img", { src: "core.svg", alt: "" }));
  }
  const el = h("span", { class: "av " + (cls || ROLE_CLASS[x.role] || "r-core") + (face ? " av-face" : ""), "aria-hidden": "true" });
  if (face) {
    const img = h("img", { class: "av-photo", src: avatarFor(x.name), alt: "", loading: "lazy" });
    img.addEventListener("error", () => img.replaceWith(botFace(x.name)), { once: true });
    el.append(img);
  } else el.textContent = x.letter || initial(x.name);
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

// What an agent is doing, in a few words, and whether it is waiting on you.
function doing(s) {
  if (s.status === "needs_input") return { text: "Waiting on you", you: true };
  if (s.status === "pr_ready") return { text: "Ready to merge", you: true };
  if (s.status === "ci_failed") return { text: "Fixing CI", bad: true };
  if (s.status === "merge_conflict") return { text: "Resolving a conflict", bad: true };
  if (s.status === "paused") return { text: pauseText(s) };
  if (s.status === "exited") return s.cutOff ? { text: "Cut off", bad: true } : { text: "Exited", bad: true };
  if (s.status === "working") return { text: "Working", ok: true };
  if (s.status === "ci_pending") return { text: "CI running", ok: true };
  if (s.status === "starting") return { text: "Starting" };
  return { text: statusLabel(s) };
}

// A paused agent: stopped by its usage limit (or an error of the service)
// until a time, then it carries on.
function pauseClock(at) {
  const d = new Date(at), days = Math.round((new Date(d).setHours(0, 0, 0, 0) - new Date().setHours(0, 0, 0, 0)) / 864e5);
  const t = d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  return days < 1 ? t : days < 7 ? d.toLocaleDateString([], { weekday: "short" }) + " " + t : d.toLocaleDateString([], { day: "numeric", month: "short" }) + " " + t;
}
// "at 3:45 PM" today, "Mon 3:45 PM" another day.
function pauseAt(at) { const c = pauseClock(at); return /^\d{1,2}[:.]/.test(c) ? "at " + c : c; }
function pauseText(s) {
  const p = s.paused;
  if (!p) return "Paused";
  const due = new Date(p.until) <= Date.now(), when = pauseAt(p.until);
  const limit = p.kind === "limit";
  if (p.held) return limit ? (due ? "Paused: its limit has reset" : "Paused, limit resets " + when) : "Paused after an error";
  if (p.gaveUp) return limit ? "Hit its limit again and again" : "The service keeps failing";
  return due ? "Carrying on shortly" : limit ? (p.guess ? "Usage limit reached, tries again " + when : "Usage limit, carries on " + when) : "Service error, tries again " + when;
}
// The strip above a paused agent's message box: why, until when, and what
// you can do about it.
const pauseKept = { sig: "", el: null };
function pauseCard(s) {
  const p = s.paused;
  const sig = JSON.stringify([s.id, p, pauseText(s)]);
  if (pauseKept.sig === sig) return pauseKept.el; // unchanged: keep the buttons (and focus) as they are
  const go = (action, done) => act(async () => { upsertSession(await api("POST", `/api/v1/sessions/${s.id}/resume`, { action })); render(); fillDrawer(); }, done);
  const waits = p.held || p.gaveUp;
  pauseKept.sig = sig;
  return pauseKept.el = h("div", { class: "pause-row", "data-for": s.id }, strokeIcon(STATE_ICONS.clock, 15),
    h("div", { class: "pause-why" }, h("b", {}, pauseText(s)), p.text ? h("span", { class: "meta", title: p.text }, p.text) : null),
    waits ? h("button", { class: "btn small", type: "button", onclick: () => go("auto", s.name + " carries on by itself again") }, "Carry on by itself")
      : h("button", { class: "btn small", type: "button", title: s.name + " stays paused until you carry it on", onclick: () => go("hold", s.name + " waits for you") }, "Don't carry on by itself"),
    h("button", { class: "btn small" + (waits ? " btn-p" : ""), type: "button", title: "Tell " + s.name + " to go on with its task now", onclick: () => go("now", "Told " + s.name + " to carry on") }, "Carry on now"));
}

// crewState is an agent's state in a word and an icon, for the crew list:
// long enough to act on, short enough never to be cut off. Hovering says
// the rest (crewTip).
const STATE_ICONS = {
  merge: [["circle", { cx: 18, cy: 18, r: 3 }], ["circle", { cx: 6, cy: 6, r: 3 }], ["path", { d: "M6 21V9a9 9 0 0 0 9 9" }]],
  ask: [["circle", { cx: 12, cy: 12, r: 10 }], ["path", { d: "M9.1 9a3 3 0 0 1 5.8 1c0 2-2.9 2.6-2.9 4M12 17.5h.01" }]],
  sign: [["path", { d: "m9 11 3 3L22 4M21 12v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11" }]],
  fix: [["path", { d: "M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z" }]],
  conflict: [["path", { d: "M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0zM12 9v4M12 17h.01" }]],
  exited: [["path", { d: "M18.4 6.6a9 9 0 1 1-12.8 0M12 2v10" }]],
  working: [["path", { d: "M22 12h-4l-3 9L9 3l-3 9H2" }]],
  clock: [["circle", { cx: 12, cy: 12, r: 10 }], ["path", { d: "M12 6v6l4 2" }]],
  starting: [["path", { d: "M12 2v4M12 18v4M4.9 4.9l2.9 2.9M16.2 16.2l2.9 2.9M2 12h4M18 12h4M4.9 19.1l2.9-2.9M16.2 7.8l2.9-2.9" }]],
  done: [["path", { d: "M20 6 9 17l-5-5" }]],
  idle: [["path", { d: "M9 5v14M15 5v14" }]],
  pr: [["circle", { cx: 18, cy: 18, r: 3 }], ["circle", { cx: 6, cy: 6, r: 3 }], ["path", { d: "M13 6h3a2 2 0 0 1 2 2v7M6 9v12" }]],
};
function crewState(s) {
  switch (s.status) {
    case "needs_input": return { icon: "ask", label: "Answer", tone: "you" };
    case "sign_off": return { icon: "sign", label: "Sign-off", tone: "you" };
    case "pr_ready": return { icon: "merge", label: "Merge", tone: "you" };
    case "ci_failed": return { icon: "fix", label: "CI", tone: "bad" };
    case "merge_conflict": return { icon: "conflict", label: "Conflict", tone: "bad" };
    case "paused": return { icon: "clock", label: s.paused && !s.paused.held && !s.paused.gaveUp ? pauseClock(s.paused.until) : "Paused", tone: "" };
    case "exited": return { icon: "exited", label: s.cutOff ? "Cut off" : "Exited", tone: "bad" };
    case "working": return { icon: "working", label: "Working", tone: "ok" };
    case "ci_pending": return { icon: "clock", label: "CI", tone: "ok" };
    case "starting": return { icon: "starting", label: "Starting", tone: "" };
    case "merged": return { icon: "merge", label: "Merged", tone: "ok" };
    case "pr_open": return { icon: "pr", label: s.pr && s.pr.provider === "gitlab" ? "MR open" : "PR open", tone: "" };
    case "idle": return s.turns ? { icon: "done", label: "Done", tone: "" } : { icon: "idle", label: "Idle", tone: "" };
  }
  return { icon: "idle", label: statusLabel(s), tone: "" };
}
function stateBadge(s) {
  const st = crewState(s);
  return h("span", { class: "state" + (st.tone ? " " + st.tone : "") }, strokeIcon(STATE_ICONS[st.icon], 13), h("span", {}, st.label));
}
// What an agent is doing, in full: "Ready to merge · NCS-13640 · !1739".
function crewLine(s) {
  const d = doing(s);
  return [s.status === "needs_input" && s.attention ? s.attention : s.status === "sign_off" ? "Waiting for your sign-off" : d.text,
    s.mission, s.pr ? prLabel(s.pr) : ""].filter(Boolean).join(" · ");
}

// The crew's hover card, beside the sidebar. It is one element outside the
// list, so a live update of the list does not make it flicker.
let tipFor = null;
function crewTip(id) {
  tipFor = id;
  const tip = $("crew-tip");
  const s = id && sessions.find((x) => x.id === id);
  const row = s && [...$("crew").children].find((x) => x.dataset.key === id);
  if (!row) { tip.hidden = true; tipFor = null; return; }
  const st = crewState(s);
  const at = s.activityAt ? ago(s.activityAt) : "";
  tip.replaceChildren(
    h("div", { class: "tip-state state " + st.tone }, strokeIcon(STATE_ICONS[st.icon], 14), h("b", {}, s.status === "needs_input" && s.attention ? s.attention : s.status === "sign_off" ? "Waiting for your sign-off" : doing(s).text)),
    h("div", { class: "tip-ids" }, [s.mission, repoName(s.repoPath), s.pr ? prLabel(s.pr) : ""].filter(Boolean).join(" · ")),
    h("div", { class: "tip-ttl" }, cardTitle(s)),
    h("div", { class: "meta" }, s.name + " · " + s.roleLabel + shortAgent(s.agent) + (at ? " · " + at : "")));
  tip.hidden = false;
  const r = row.getBoundingClientRect();
  tip.style.left = Math.min(r.right + 10, innerWidth - tip.offsetWidth - 8) + "px";
  tip.style.top = Math.max(8, Math.min(r.top - 4, innerHeight - tip.offsetHeight - 8)) + "px";
}
{
  const list = $("crew");
  const over = (e) => { const li = e.target.closest("[data-key]"); if (li && li.dataset.key !== tipFor) crewTip(li.dataset.key); };
  list.addEventListener("pointerover", (e) => { if (e.pointerType !== "touch") over(e); });
  list.addEventListener("pointerleave", () => crewTip(null));
  list.addEventListener("focusin", (e) => { if (e.target.matches(":focus-visible")) over(e); });
  list.addEventListener("focusout", () => crewTip(null));
  list.addEventListener("click", () => crewTip(null));
  addEventListener("scroll", () => { if (tipFor) crewTip(null); }, true);
}

// Needs you can be minimized to its heading, which still says what waits
// and points out what arrived since.
const needKey = (n) => n.kind + ":" + (n.p ? n.p.key : n.s.id) + ":" + (n.kind === "merge" ? n.s.pr.url : n.at || "");
function needsSeen() { try { return JSON.parse(store.get("orbyte.needsMin", "null")); } catch { return null; } }
function toggleNeeds() {
  store.set("orbyte.needsMin", needsSeen() ? "null" : JSON.stringify(needItems().map(needKey)));
  render();
}
$("needs-toggle").addEventListener("click", toggleNeeds);
function needsHead(needs) {
  const seen = needsSeen();
  $("needs").classList.toggle("min", !!seen);
  $("needs-rows").hidden = !!seen;
  $("needs-toggle").setAttribute("aria-expanded", String(!seen));
  $("needs-toggle").title = seen ? "Show what needs you" : "Minimize";
  const n = (k) => needs.filter((x) => x.kind === k).length;
  const some = (c, one, many) => (c ? c + " " + (c === 1 ? one : many) : "");
  const fresh = seen ? needs.filter((x) => !seen.includes(needKey(x))).length : 0;
  $("needs-new").hidden = !fresh;
  $("needs-new").textContent = fresh + " new";
  const oldest = needs.length ? "Oldest waiting " + ago(needs[0].at) : "";
  $("needs-oldest").textContent = seen ? [some(n("agent"), "question", "questions"), some(n("signoff"), "sign-off", "sign-offs"),
    some(n("plan"), "plan to review", "plans to review"), some(n("merge"), "to merge", "to merge")].filter(Boolean).join(" · ") : oldest;
}

function needItems() {
  const items = [];
  for (const p of plans) if (p.status === "proposed") items.push({ kind: "plan", p, at: p.updatedAt || p.createdAt });
  for (const s of visible()) {
    if (s.terminated) continue;
    if (s.status === "needs_input" || (s.status === "paused" && s.paused && s.paused.gaveUp)) items.push({ kind: "agent", s, at: s.activityAt });
    else if (s.status === "sign_off" && s.signOff) items.push({ kind: "signoff", s, at: s.signOff.at });
    else if (s.status === "pr_ready" && s.pr) items.push({ kind: "merge", s, at: s.activityAt });
  }
  items.sort((a, b) => new Date(a.at) - new Date(b.at));
  // Two agents on one PR are one merge: the one who worked on it last,
  // waiting since the first.
  const merges = new Map();
  return items.filter((n) => {
    if (n.kind !== "merge") return true;
    const first = merges.get(n.s.pr.url);
    if (!first) { merges.set(n.s.pr.url, n); return true; }
    first.s = n.s;
    return false;
  });
}

// Archived agents stay in sessions (their history is still readable) but
// leave the board, the crew and the Needs you list.
function visible() { return sessions.filter((s) => !s.archived); }

let dragId = null, dragFrom = null, renderPending = false;

// ---- Motion: small animations that show what changed. Off when the system
// asks for less motion, or with Settings › Appearance › Animations.
function motionOn() {
  if (window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches) return false;
  return store.get("orbyte.motion", "on") !== "off";
}
let rendered = false; // the first render has nothing to animate from
const EASE = "cubic-bezier(.2, .8, .2, 1)";
// Where each keyed element (data-key) is, before a redraw.
function positions(root) {
  const m = new Map();
  if (!root || root.offsetParent === null) return m;
  for (const el of root.querySelectorAll("[data-key]")) {
    const r = el.getBoundingClientRect();
    if (r.width) m.set(el.dataset.key, r);
  }
  return m;
}
// glide moves each element from where it was to where it is now, and fades
// in the ones that are new.
function glide(root, before) {
  if (!motionOn() || !rendered || !before.size || root.offsetParent === null) return;
  for (const el of root.querySelectorAll("[data-key]")) {
    const a = before.get(el.dataset.key), b = el.getBoundingClientRect();
    if (a) {
      const dx = a.left - b.left, dy = a.top - b.top;
      if (Math.abs(dx) > 2 || Math.abs(dy) > 2) el.animate([{ transform: `translate(${dx}px, ${dy}px)` }, { transform: "none" }], { duration: 420, easing: EASE });
    } else {
      el.animate([{ opacity: 0, transform: "translateY(8px) scale(.98)" }, { opacity: 1, transform: "none" }], { duration: 320, easing: EASE });
    }
  }
}
// setCount changes a number with a small pop when it changes.
function setCount(el, v) {
  const s = String(v);
  if (el.textContent === s) return;
  const had = el.textContent !== "";
  el.textContent = s;
  if (had && s && rendered && motionOn()) el.animate([{ transform: "scale(1.4)" }, { transform: "none" }], { duration: 420, easing: EASE });
}
// confetti: a short burst from a point, for a merged pull request.
function confetti(x, y) {
  if (!motionOn()) return;
  const c = document.createElement("canvas");
  c.className = "confetti";
  c.width = innerWidth * devicePixelRatio; c.height = innerHeight * devicePixelRatio;
  document.body.append(c);
  const g = c.getContext("2d"); g.scale(devicePixelRatio, devicePixelRatio);
  const css = getComputedStyle(document.documentElement);
  const colors = ["--brand", "--ok", "--dev", "--qa", "--rev"].map((v) => css.getPropertyValue(v).trim() || "#6D5BEF");
  const bits = Array.from({ length: 70 }, () => {
    const a = -Math.PI / 2 + (Math.random() - 0.5) * 2.2, v = 5 + Math.random() * 6;
    return { x, y, vx: Math.cos(a) * v, vy: Math.sin(a) * v, r: Math.random() * 6, w: 4 + Math.random() * 4, h: 7 + Math.random() * 5, s: (Math.random() - 0.5) * 0.4, c: colors[Math.floor(Math.random() * colors.length)] };
  });
  const t0 = performance.now();
  (function frame(t) {
    const k = (t - t0) / 1400;
    g.clearRect(0, 0, innerWidth, innerHeight);
    for (const b of bits) {
      b.vy += 0.22; b.vx *= 0.99; b.x += b.vx; b.y += b.vy; b.r += b.s;
      g.save(); g.globalAlpha = Math.max(0, 1 - k); g.translate(b.x, b.y); g.rotate(b.r); g.fillStyle = b.c; g.fillRect(-b.w / 2, -b.h / 2, b.w, b.h); g.restore();
    }
    if (k < 1) requestAnimationFrame(frame); else c.remove();
  })(t0);
}
// celebrate pull requests that were merged since the last update.
const lastStatus = new Map();
function celebrateMerges() {
  for (const s of sessions) {
    const was = lastStatus.get(s.id);
    lastStatus.set(s.id, s.status);
    if (!rendered || !was || was === "merged" || s.status !== "merged" || !s.pr) continue;
    const card = document.querySelector(`.card[data-key="${CSS.escape(s.id)}"]`);
    const r = card && card.offsetParent !== null ? card.getBoundingClientRect() : null;
    confetti(r ? r.left + r.width / 2 : innerWidth / 2, r ? r.top + r.height / 2 : innerHeight / 3);
    flash(prLabel(s.pr) + " merged");
  }
}

function render() {
  // Re-rendering mid-drag would drop the card being dragged.
  if (dragId) { renderPending = true; return; }
  const live = visible().filter((s) => !s.terminated);
  const core = live.find((s) => s.resident);
  const workers = live.filter((s) => s.role !== "core");

  const before = { crew: positions($("crew")), needs: positions($("needs-rows")), board: positions($("board")) };
  renderCore(core, workers);
  setCount($("nav-missions-n"), new Set(workers.map((x) => x.mission || x.id)).size || "");

  // Crew: the workers, each with what it is doing. Core has its own card above.
  const crewRow = (x) => h("li", { "data-key": x.id }, h("button", { class: "crew-item" + (x.id === openId ? " on" : ""), type: "button", onclick: () => openDrawer(x.id),
    "aria-label": x.name + ", " + x.roleLabel + ". " + crewLine(x) },
    av(x),
    h("span", { class: "who" }, h("span", { class: "name" }, x.name), h("span", { class: "role" }, x.roleLabel + shortAgent(x.agent))),
    stateBadge(x)));
  $("crew").replaceChildren(...workers.map(crewRow));
  if (tipFor) crewTip(tipFor);
  if (!workers.length) $("crew").append(h("li", { class: "crew-empty" }, "No agents yet. Plan with Core or start one."));

  renderIssues();

  // Needs you.
  const needs = needItems();
  $("needs").hidden = !needs.length;
  setCount($("needs-count"), needs.length);
  needsHead(needs);
  $("needs-rows").replaceChildren(...needs.map((n) => {
    const row = needRow(n);
    row.dataset.key = n.kind + ":" + (n.p ? n.p.key : n.s ? n.s.id : "") + ":" + (n.at || "");
    return row;
  }));

  const archived = sessions.filter((s) => s.archived).length;
  $("archived-btn").hidden = !archived;
  $("archived-label").textContent = "Archived · " + archived;

  // Board.
  const shown = visible();
  const hasDone = shown.some((x) => column(x) === "done" && x.role !== "core" && !folded(x));
  // Each column scrolls on its own; keep where you were across live updates.
  const scrolled = {};
  for (const b of $("board").querySelectorAll(".col-body")) scrolled[b.parentElement.dataset.col] = b.scrollTop;
  $("board").classList.toggle("with-done", hasDone);
  $("board").replaceChildren(...COLUMNS.filter(([key]) => key !== "done" || hasDone).map(([key, label, color]) => {
    let items;
    if (key === "plan") {
      items = plans.filter((p) => p.status === "drafting" || p.status === "proposed" || p.status === "approved").reverse().map(planCard);
    } else {
      let ss = shown.filter((s) => column(s) === key && s.role !== "core" && !folded(s));
      if (key === "done") ss = ss.slice(-12).reverse();
      items = ss.map(card);
    }
    const drop = DROP[key];
    const col = h("section", { class: "col", "aria-label": label, "data-col": key },
      h("div", { class: "col-h" }, h("span", { class: "dot", style: "background: var(--" + color + ")" }), label, h("span", { class: "n" }, String(items.length)),
        key === "done" && items.length ? h("button", { class: "col-act", type: "button", onclick: archiveDone }, "Archive all") : null),
      drop ? h("div", { class: "drop-hint" }, drop.hint) : null,
      h("div", { class: "col-body" }, items.length ? items : h("div", { class: "empty" }, key === "plan" ? "No plans yet" : "Nothing here")));
    if (drop) wireDrop(col, drop.role);
    return col;
  }));
  for (const b of $("board").querySelectorAll(".col-body")) {
    const top = scrolled[b.parentElement.dataset.col];
    if (top) b.scrollTop = top;
  }
  glide($("crew"), before.crew);
  glide($("needs-rows"), before.needs);
  glide($("board"), before.board);
  celebrateMerges();
  rendered = true;
  if (openId) fillDrawer();
  signOffMoved();
}

// Core sits above the crew: it plans the work, assigns it and watches
// every agent, so it gets its own card rather than a row in the list.
// A sign-in the crew needs and Orbyte does not have (GitLab with no token,
// a rejected GitHub login), on the board where it matters.
function renderIssues() {
  const box = $("conn-issues");
  const list = (info.issues || []);
  box.hidden = !list.length;
  box.replaceChildren(...list.map((x) => h("div", { class: "conn-issue" },
    h("span", { class: "dot", style: "background: var(--bad)" }),
    h("span", { class: "grow" }, x.text),
    h("button", { class: "btn small", type: "button", onclick: async () => { await openSettings("connections"); } }, "Connect " + (x.service === "gitlab" ? "GitLab" : "GitHub")))));
}

function renderCore(core, workers) {
  const card = $("core-card");
  card.classList.toggle("on", !!core && openId === core.id);
  const waiting = needItems().length;
  const line = !core ? [h("span", { class: "dot" }), "Not running"]
    : core.status === "needs_input" ? [h("span", { class: "dot you" }), "Waiting on you"]
    : core.status === "working" ? [h("span", { class: "dot up" }), "Working"]
    : [h("span", { class: "dot up" }), "Watching " + workers.length + (workers.length === 1 ? " agent" : " agents")];
  card.replaceChildren(
    h("button", { class: "core-head", type: "button", onclick: core ? () => openDrawer(core.id) : startCore, "aria-label": core ? "Open Core" : "Start Core" },
      h("span", { class: "core-mark", "aria-hidden": "true" }, h("img", { src: "core.svg", alt: "" })),
      h("span", { class: "core-who" },
        h("span", { class: "name" }, "Core", h("span", { class: "badge" }, "Orchestrator")),
        h("span", { class: "line" }, ...line))),
    core ? h("div", { class: "core-stats" },
      h("span", {}, h("b", {}, String(workers.length)), "in the crew"),
      h("span", {}, h("b", {}, String(waiting)), "need you")) : h("span", { class: "meta" }, "Core plans tickets, hands work to the crew and watches every agent."),
    h("button", { class: "btn", type: "button", onclick: core ? () => { openDrawer(core.id); setTimeout(() => $("d-msg").focus(), 50); } : startCore },
      core ? "Talk to Core" : "Start Core"));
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
  if (n.kind === "signoff") {
    return h("div", { class: "needs-row" },
      h("span", { class: "kind" }, av(s), "Sign-off"),
      h("div", { class: "what" },
        h("span", {}, s.name + " finished " + title(s)),
        h("span", { class: "meta" }, (s.mission ? h("span", { class: "mono" }, s.mission) : null), (s.mission ? " · " : "") + changeLine(s.signOff) + " · waiting " + ago(n.at))),
      h("div", { class: "acts" }, h("button", { class: "btn btn-p", type: "button", onclick: () => signOffDialog(s.id) }, "Review changes")));
  }
  if (n.kind === "merge") {
    return h("div", { class: "needs-row" },
      h("span", { class: "kind" }, av({ letter: "✓" }, "r-ok"), "Merge"),
      h("div", { class: "what" },
        h("span", {}, prLabel(s.pr) + " · " + (s.pr.title || title(s))),
        h("span", { class: "meta" }, (s.mission ? h("span", { class: "mono" }, s.mission) : s.name), (s.pr.ci === "none" ? " · no CI" : " · CI passed") + " · waiting " + ago(n.at))),
      h("div", { class: "acts" },
        h("button", { class: "btn", type: "button", onclick: () => openDrawer(s.id) }, "Open mission"),
        h("a", { class: "btn", href: s.pr.url, target: "_blank", rel: "noopener" }, "Merge on " + (s.pr.provider === "gitlab" ? "GitLab" : "GitHub"))));
  }
  const need = needsOf(s);
  return h("div", { class: "needs-row" },
    h("span", { class: "kind" }, av(s), need.signedOut ? "Signed out" : need.asking ? "Before it starts" : need.permission ? "Permission" : "Question"),
    h("div", { class: "what" },
      h("span", {}, need.why),
      h("span", { class: "meta" }, s.name + (s.mission ? " · " : ""), s.mission ? h("span", { class: "mono" }, s.mission) : null, " · waiting " + ago(n.at))),
    h("div", { class: "acts" }, need.signedOut
      ? [signInBtn(s)]
      : openQuestion(s) && !simpleQuestion(openQuestion(s))
      ? [inChatBtn(s)]
      : need.asking
      ? askingBtns(s, need.asking)
      : need.permission
      ? permissionBtns(s)
      : [h("button", { class: "btn", type: "button", onclick: () => { openDrawer(s.id); $("d-msg").focus(); } }, "Answer")]));
}

// Sign in starts the CLI's own sign-in in the agent's terminal and opens
// that terminal here, so there is no take-over command to copy: finish the
// sign-in in the browser it opens, then tell the agent to carry on.
function signInBtn(s) {
  return h("button", { class: "btn btn-p", type: "button", onclick: async (e) => {
    const b = e.currentTarget;
    b.disabled = true;
    try {
      // Claude Code signs in with /login inside it; Codex only from its own
      // command line, which its terminal shows how to run.
      if (s.agent !== "codex") await api("POST", `/api/v1/sessions/${s.id}/send`, { message: "/login" });
      openDrawer(s.id);
      setView("terminal");
      flash("Finish signing in in the agent's terminal, then tell it to carry on");
    } catch (err) { flash(err.message, true); } finally { b.disabled = false; }
  } }, "Sign in");
}

// ----- Question card -----
// Whatever an agent asks is answered here, in the chat: a permission, one
// option of several, tick boxes, or your own words. The card shows what the
// question is about (the command, the diff, the plan) as Claude Code does.

// openQuestion is what the agent asks right now, or null.
function openQuestion(s) { return !s.terminated && s.status === "needs_input" ? s.asking || s.menu || null : null; }
function isYesNo(q) { return q.options.some((o) => /^(yes|allow|approve|proceed)\b/i.test(o)) && q.options.some((o) => /^(no|deny|reject)\b/i.test(o)); }
// simpleQuestion: a few plain buttons are enough, so the board shows them.
function simpleQuestion(q) { return !q.multi && !q.write && q.options.length <= 4; }
function inChatBtn(s) {
  return h("button", { class: "btn btn-p", type: "button", onclick: () => { openDrawer(s.id); if (!TERMINAL_AGENTS.has(s.agent)) setView("chat"); } }, "Answer");
}

async function reply(s, body, said) {
  if (answering.has(s.id)) return;
  answering.add(s.id);
  const asked = openQuestion(s), draft = asked ? draftKey(s, asked) : "";
  const answered = cards.get(s.id); // the next question may be up before this returns
  document.querySelectorAll(`[data-answer="${s.id}"]`).forEach((x) => { x.disabled = true; });
  try {
    upsertSession(await api("POST", `/api/v1/sessions/${s.id}/answer`, body));
    flash("Answered " + s.name + ": " + said);
    if (cards.get(s.id) === answered) cards.delete(s.id);
    drafts.delete(draft);
  } catch (e) {
    if (e.data && e.data.session) upsertSession(e.data.session);
    flash(e.message, true);
  } finally {
    answering.delete(s.id);
    render();
    if (openId) { fillDrawer(); pollScreen(); }
    document.querySelectorAll(`[data-answer="${s.id}"]`).forEach((x) => { x.disabled = false; });
  }
}

// A card is kept while its question is the same, so what you ticked or typed
// is not lost when the page refreshes.
const cards = new Map(); // agent id -> { sig, el }
// What you ticked or typed, by question: a card drawn again gets it back.
const drafts = new Map();
const draftKey = (s, q) => s.id + "|" + q.question + "|" + q.options.join("|");
function questionCard(s, need) {
  const q = openQuestion(s);
  const sig = JSON.stringify([q && [q.question, q.body, q.options, q.checked], q && (q.body || !isYesNo(q)) ? "" : need.why, s.id === openId]);
  const had = cards.get(s.id);
  if (had && had.sig === sig) return had.el;
  const el = drawQuestion(s, need, q);
  cards.set(s.id, { sig, el });
  return el;
}

// crewAsks is what the rest of the crew needs from you, in Core's chat. One
// question at a time is open; finished work and the other questions are a
// line each, and beyond two lines they fold, so the conversation keeps its
// place on the screen.
let crewOpen = null, crewAll = false, askRows = { sig: "", el: null };
function crewAsks(core, busy) {
  const items = [];
  for (const x of visible()) {
    const n = x.id !== core.id && x.role !== "core" && !x.terminated ? needsOf(x) : null;
    if (n && !n.pr) items.push({ x, n });
  }
  const questions = items.filter((i) => !i.n.signoff);
  const open = questions.find((i) => i.x.id === crewOpen) || (busy ? null : questions[0]) || null;
  const rows = items.filter((i) => i !== open);
  const out = open ? [questionCard(open.x, open.n)] : [];
  if (!rows.length) { askRows = { sig: "", el: null }; return out; }
  const room = open || busy ? 1 : 2, folds = rows.length > room; // with a question open, one line
  const few = folds && !crewAll ? rows.slice(0, room - 1) : rows;
  const sig = JSON.stringify([rows.map((i) => [i.x.id, i.x.name, i.n.why, !!i.n.signoff]), few.length, !!open]);
  if (askRows.sig !== sig) {
    const row = ({ x, n }) => h("div", { class: "ask-row" }, av(x), h("b", {}, x.name),
      h("span", { class: "ask-why", title: n.why }, n.signoff ? "finished · " + changeLine(x.signOff) : n.why),
      h("button", { class: "linkish", type: "button", onclick: () => openDrawer(x.id) }, "Open"),
      n.signoff ? h("button", { class: "btn small", type: "button", onclick: () => signOffDialog(x.id) }, "Review changes")
        : h("button", { class: "btn small btn-p", type: "button", onclick: () => { crewOpen = x.id; fillDrawer(); } }, "Answer"));
    askRows = { sig, el: h("div", { class: "ask-rows" }, ...few.map(row),
      folds ? h("button", { class: "ask-more", type: "button", "aria-expanded": String(crewAll), onclick: () => { crewAll = !crewAll; fillDrawer(); } },
        crewAll ? "Show less" : (rows.length - few.length) + (few.length || open ? " more" : "") + " waiting on you: " + rows.slice(few.length).map((i) => i.x.name).join(", ") + " · Show") : null) };
  }
  out.push(askRows.el);
  return out;
}

function drawQuestion(s, need, q) {
  const mine = s.id === openId;
  const yesNo = !q || (isYesNo(q) && q.options.length <= 4 && !q.write);
  const kind = need.signedOut ? "is signed out" : need.signoff ? "finished" : need.asking ? "asks before it starts" : !need.permission ? "needs you" : yesNo ? "needs permission" : "asks";
  const head = h("div", { class: "q-top" }, av(s), h("b", {}, s.name), h("span", { class: "muted" }, kind), h("span", { class: "grow" }),
    mine ? null : h("button", { class: "linkish", type: "button", onclick: () => openDrawer(s.id) }, "Open " + s.name));
  const parts = [head];
  if (!q || (need.permission && yesNo && !q.body)) parts.push(h("div", { class: "q-why" }, need.why));
  if (q) {
    if (q.body) parts.push(h("pre", { class: "q-body", tabindex: "0", "aria-label": "What it asks about" }, q.body));
    parts.push(h("div", { class: "q-q" }, q.question));
  }
  if (need.signedOut) parts.push(h("div", { class: "q-acts" }, signInBtn(s)));
  else if (need.signoff) parts.push(h("div", { class: "q-acts" }, h("button", { class: "btn btn-p", type: "button", onclick: () => signOffDialog(s.id) }, "Review changes")));
  else if (!q && !need.permission) parts.push(h("div", { class: "q-acts" }, mine ? h("button", { class: "btn btn-p", type: "button", onclick: () => $("d-msg").focus() }, "Answer") : inChatBtn(s)));
  else if (yesNo) parts.push(h("div", { class: "q-acts" }, ...permissionBtns(s, q)));
  else parts.push(...questionOptions(s, q, need));
  return h("div", { class: "q-card", "data-for": s.id }, ...parts);
}

function questionOptions(s, q, need) {
  const note = (i) => (q.notes || [])[i] ? h("span", { class: "q-note" }, q.notes[i]) : null;
  const words = (o) => optionLabel(o);
  const end = q.write ? q.write - 1 : q.options.length;
  const dismiss = need.asking ? null : h("button", { class: "linkish", type: "button", title: "Close the question without an answer (Esc)",
    onclick: () => act(async () => { await api("POST", `/api/v1/sessions/${s.id}/keys`, { key: "Escape" }); cards.delete(s.id); pollScreen(); }, "Question closed. Tell " + s.name + " what to do instead.") }, "Skip");
  const key = draftKey(s, q), kept = drafts.get(key);
  if (q.multi) {
    const boxes = q.options.map((o, i) => q.write === i + 1 || /^chat about this/i.test(o) ? null : h("input", { type: "checkbox", checked: (kept ? kept.includes(i) : (q.checked || [])[i]) || null, "data-n": String(i + 1),
      onchange: () => drafts.set(key, boxes.map((b, n) => b && b.checked ? n : -1)) }));
    const submit = h("button", { class: "btn btn-p", type: "button", "data-answer": s.id, onclick: () => {
      const picks = boxes.map((b, i) => b && b.checked ? i + 1 : 0).filter(Boolean);
      reply(s, { picks }, picks.length ? picks.map((n) => words(q.options[n - 1])).join(", ") : "none");
    } }, "Submit");
    return [h("div", { class: "q-opts" }, ...boxes.map((b, i) => b && h("label", { class: "q-opt" }, b, h("span", { class: "q-lbl" }, words(q.options[i]), note(i)))).filter(Boolean)),
      h("div", { class: "q-acts" }, dismiss, submit)];
  }
  const row = (o, i) => h("button", { class: "q-opt", type: "button", "data-answer": s.id, onclick: () => reply(s, { choice: String(i + 1) }, words(o)) },
    h("span", { class: "q-n" }, String(i + 1)), h("span", { class: "q-lbl" }, words(o), note(i)));
  const out = [h("div", { class: "q-opts" }, ...q.options.slice(0, end).map(row))];
  if (q.write) {
    const box = h("input", { type: "text", placeholder: "Or write your own answer…", "aria-label": "Your own answer", value: kept || null, oninput: () => drafts.set(key, box.value) });
    out.push(h("form", { class: "q-write", onsubmit: (e) => { e.preventDefault(); const t = box.value.trim(); if (t) reply(s, { text: t }, t); } },
      box, dismiss, h("button", { class: "btn", type: "submit", "data-answer": s.id }, "Send answer")));
  } else if (dismiss) out.push(h("div", { class: "q-acts" }, dismiss));
  return out;
}

// One button per option of a Claude Code menu; the first is its default.
function askingBtns(s, options) {
  return options.map((o, i) => answerBtn(s, String(i + 1), o, i === 0 ? "btn-p" : "")).reverse();
}

// The answers to a permission request: the options of the menu on the
// agent's screen when Orbyte has read it, else Allow / Allow always / Deny,
// which the daemon matches to that menu's own options.
function permissionBtns(s, q = s.menu) {
  if (q && q.options && q.options.length) {
    // Short names for Claude Code's long options; the full text is the tooltip.
    // Claude Code writes "don’t" with a curly apostrophe.
    const short = (o) => /don['’]?t ask again|always|allow all|(for|during) (this|the) session|auto-accept|from now on/i.test(o) ? "Allow always"
      : /^(yes|allow|approve|proceed)\b/i.test(o) ? "Allow once" : /^(no|deny|reject)\b/i.test(o) ? "Deny" : optionLabel(o);
    // Before it starts, "Yes, I trust this repository" is not "Allow once".
    const labels = q.options.map(s.asking ? optionLabel : short);
    const main = Math.max(0, s.asking ? q.options.findIndex((o) => /^yes\b/i.test(o)) : 0);
    // Two buttons never say the same thing: those that would show their own words.
    const clipped = (o) => { let t = optionLabel(o).replace(/^yes,\s*(and\s*)?/i, ""); t = t.charAt(0).toUpperCase() + t.slice(1); return t.length > 38 ? t.slice(0, 37) + "…" : t; };
    labels.forEach((l, i) => { if (labels.indexOf(l) !== labels.lastIndexOf(l) && labels.indexOf(l) !== i) labels[i] = clipped(q.options[i]); });
    return q.options.map((o, i) => {
      const b = answerBtn(s, String(i + 1), labels[i], i === main ? "btn-p" : "");
      b.dataset.n = String(i + 1);
      b.title = optionLabel(o);
      return b;
    }).sort((a, b) => a.classList.contains("btn-p") - b.classList.contains("btn-p") || Number(b.dataset.n) - Number(a.dataset.n));
  }
  return [answerBtn(s, "deny", "Deny"), answerBtn(s, "always", "Allow always"), answerBtn(s, "allow", "Allow once", "btn-p")];
}

// Option text without Claude Code's key hints: "No, and tell Claude what to
// do differently (esc)" -> "No, and tell Claude what to do differently".
function optionLabel(o) { return String(o).replace(/\s*\((esc|shift\+tab|tab|enter)\)\s*$/i, ""); }

// Answering is immediate: every answer button of this agent is disabled at
// once, the board updates from the daemon's reply, and a question that is
// already gone says so instead of typing anything into the agent.
const answering = new Set();
function answerBtn(s, choice, label, cls) {
  const b = h("button", { class: "btn" + (cls ? " " + cls : ""), type: "button", "data-answer": s.id, title: label }, optionLabel(label));
  b.addEventListener("click", async () => {
    if (answering.has(s.id)) return;
    answering.add(s.id);
    document.querySelectorAll(`[data-answer="${s.id}"]`).forEach((x) => { x.disabled = true; });
    b.classList.add("busy");
    try {
      const x = await api("POST", `/api/v1/sessions/${s.id}/answer`, { choice });
      upsertSession(x);
      flash("Answered " + s.name + ": " + optionLabel(label));
    } catch (e) {
      if (e.data && e.data.session) upsertSession(e.data.session);
      flash(e.message, true);
    } finally {
      answering.delete(s.id);
      cards.delete(s.id); // draw its buttons afresh
      render();
      if (openId) { fillDrawer(); pollScreen(); }
    }
  });
  return b;
}

async function restartAgent(s, force) {
  try {
    const x = await api("POST", `/api/v1/sessions/${s.id}/restart`, { force: !!force });
    upsertSession(x); render(); if (openId) { fillDrawer(); pollScreen(); }
    flash(s.name + " restarted, conversation kept");
  } catch (e) {
    if (e.status === 409 && !force && confirm(e.message + ". Restart anyway?")) return restartAgent(s, true);
    if (e.status !== 409) flash(e.message, true);
  }
}

function upsertSession(x) {
  if (!x || !x.id) return;
  const i = sessions.findIndex((y) => y.id === x.id);
  if (i >= 0) sessions[i] = x; else sessions.push(x);
}

const PLAN_STATE = {
  drafting: ["Core is planning", ""], proposed: ["Plan needs review", "attn"],
  approved: ["Crew at work", ""], done: ["Done", "good"], failed: ["Failed", "bad"], rejected: ["Cancelled", ""],
};

// The repository folder's name, shown on cards so missions in different
// repositories are told apart at a glance.
function repoName(path) { return (path || "").replace(/[\\/]+$/, "").split(/[\\/]/).pop(); }

function planCard(p) {
  const [label, tone] = PLAN_STATE[p.status] || [p.status, ""];
  const done = (p.tasks || []).filter((t) => t.status === "done").length;
  return h("button", { class: "card" + (tone === "attn" ? " attn" : ""), type: "button", onclick: () => planDialog(p.key) },
    h("span", { class: "key", title: p.repoPath }, p.key + (p.repoPath ? " · " + repoName(p.repoPath) : "")),
    h("span", { class: "ttl" }, p.summary || p.ticket.split("\n")[0].replace(/^Jira ticket [A-Z][A-Z0-9]+-\d+:\s*/, "")),
    tone === "attn" ? h("span", { class: "tag tag-you" }, h("span", { class: "dot" }), label) : null,
    h("span", { class: "foot" }, av({ name: "Core", role: "core" }),
      h("span", {}, "Core · " + (p.tasks && p.tasks.length ? (p.status === "approved" ? done + " of " + p.tasks.length + " tasks done" : p.tasks.length + " tasks proposed") : label))));
}

function changeLine(so) {
  const n = (so.commits || []).length + (so.more || 0), f = (so.files || []).length;
  // A merge (the agent merging the latest base in) is not its work: what it
  // brought in is not counted, and it is named apart.
  const m = (so.merges || []).length;
  return n + " commit" + (n === 1 ? "" : "s") + (m ? (m === 1 ? " and a merge" : " and " + m + " merges") : "") + " · " + f + " file" + (f === 1 ? "" : "s") + " · +" + so.added + " −" + so.deleted;
}

// A finished Dev's changes: approve them (and choose QA and Review), or send
// the agent back with notes.
let signOffShown = null; // the changes an open sign-off dialog is about
function signOffMoved() {
  if (!signOffShown) return;
  const { id, head, el } = signOffShown;
  if ($("modal").hidden || !el.isConnected) { signOffShown = null; return; }
  const s = sessions.find((x) => x.id === id);
  const now = s && s.signOff, past = s && s.pastSignOff;
  const text = !s || s.terminated ? "This agent has stopped."
    : now && now.head === head ? ""
    : now ? s.name + " has newer changes than these."
    : past && past.head === head ? s.name + " is working again" + (s.status === "ci_failed" ? " (its CI failed)" : "") + ". You can still approve the changes shown here, or ask for others."
    : "These changes were already answered.";
  if (el.dataset.text === text) return;
  el.dataset.text = text;
  el.hidden = !text;
  el.replaceChildren(h("span", {}, text), now && now.head !== head ? h("button", { class: "btn small", type: "button", onclick: () => signOffDialog(id) }, "Show the newest") : "");
  $("m-err").textContent = "";
  const open = !!s && !s.terminated && ((now && now.head === head) || (!now && past && past.head === head));
  $("m-ok").disabled = !open;
}

// signOffDialog and the review itself: review.js.

function planDialog(key) {
  const p = plans.find((x) => x.key === key);
  if (!p) return;
  const [label] = PLAN_STATE[p.status] || [p.status];
  const tasks = p.tasks || [];
  // What you approve: the end result in a few lines, then who does it. Each
  // task's full instructions stay folded away.
  const changes = (p.changes && p.changes.length) ? p.changes : tasks.filter((t) => t.role === "dev").map((t) => t.title);
  const rows = tasks.map((t) => {
    const agent = t.session ? sessions.find((s) => s.id === t.session) : null;
    const state = { pending: "", running: "Running", done: "Done", failed: "Failed", cancelled: "Stopped" }[t.status] || t.status;
    return h("li", { class: "pt-row" },
      av({ letter: roleLetter(t.role), role: t.role }),
      h("details", { class: "pt-task" },
        h("summary", {},
          h("span", { class: "pt-role" }, ({ dev: "Dev", qa: "QA", review: "Review" })[t.role] || t.role),
          h("span", { class: "pt-title" }, t.title),
          agent ? h("span", { class: "meta" }, agent.name) : null,
          state ? h("span", { class: "pt-state " + t.status }, state) : null),
        h("div", { class: "pt-body" },
          t.dependsOn && t.dependsOn.length ? h("p", { class: "meta" }, "Starts after " + t.dependsOn.map((d) => (tasks.find((x) => x.id === d) || { title: d }).title).join(", ")) : null,
          h("div", { class: "pt-prompt" }, md(t.prompt)))),
      t.note ? h("span", { class: "meta bad-tx pt-note" }, t.note) : null);
  });
  const body = [
    h("p", { class: "meta", title: p.repoPath }, [repoName(p.repoPath), label, p.revisions ? "revision " + p.revisions : "", (p.skip || []).length ? "skipping " + p.skip.join(", ") : ""].filter(Boolean).join(" · ")),
    p.summary ? h("p", { class: "plan-summary" }, p.summary) : h("p", { class: "meta" }, "Core is reading the ticket and the code. The plan appears here when it is ready."),
    changes.length ? h("div", { class: "plan-sec" }, h("h3", { class: "so-h" }, "What will change"), h("ul", { class: "plan-changes" }, changes.map((c) => h("li", {}, c)))) : null,
    rows.length ? h("div", { class: "plan-sec" }, h("h3", { class: "so-h" }, "Who does it"), h("ul", { class: "plan-tasks" }, rows),
      h("p", { class: "meta" }, "Click a task to see the instructions its agent gets.")) : null,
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

// Repository picker: the checkouts Orbyte knows, with the one the Jira
// ticket links to preselected, plus "Other folder…" for a path. A ticket
// that links to a repository not on this computer says so.
function repoPicker(id, issueInput) {
  const OTHER = "__other__";
  const sel = h("select", { id });
  const path = h("input", { id: id + "-path", placeholder: "/Users/you/code/payments-api", "aria-label": "Repository folder" });
  const note = h("small", { class: "repo-note" });
  const force = h("input", { id: id + "-force", type: "checkbox" });
  const forceRow = h("label", { class: "row repo-force", for: id + "-force" }, force, "Use this repository anyway");
  forceRow.hidden = true;
  let known = [];
  let asked = null;
  // Choose the folder in the system's own file chooser (the page can't see
  // your disk, so the daemon opens it), or type the path.
  const browse = h("button", { class: "btn small", type: "button", title: "Choose the repository folder on this computer" }, "Browse…");
  browse.addEventListener("click", async () => {
    browse.disabled = true;
    try {
      const res = await api("POST", "/api/v1/pick-folder", { title: "Choose the repository folder", start: path.value.trim() });
      if (res.path) { path.value = res.path; path.dispatchEvent(new Event("input")); }
    } catch (e) { flash(e.message, true); }
    browse.disabled = false;
  });
  const pathRow = h("div", { class: "path-row" }, path, browse);
  // Clone a repository that isn't on this computer yet; agents then get
  // worktrees from the clone like any other repository.
  const CLONE = "__clone__";
  const cloneUrl = h("input", { id: id + "-clone", placeholder: "https://github.com/acme/api  ·  git@gitlab.example.com:team/api.git", "aria-label": "Repository address to clone", autocomplete: "off", spellcheck: "false" });
  const cloneBtn = h("button", { class: "btn small", type: "button" }, "Clone");
  const cloneRow = h("div", { class: "path-row" }, cloneUrl, cloneBtn);
  const cloneIt = async (address) => {
    address = (address || "").trim();
    if (!address) { cloneUrl.focus(); return; }
    cloneBtn.disabled = true; cloneUrl.disabled = true;
    cloneBtn.textContent = "Cloning…";
    note.classList.remove("warn-tx");
    note.textContent = "Cloning " + address + "… a big repository can take a few minutes.";
    try {
      const res = await api("POST", "/api/v1/repos/clone", { url: address });
      asked = null;
      await load();
      if (known.some((r) => r.path === res.repo.path)) sel.value = res.repo.path;
      store.set("orbyte.repo", res.repo.path);
      cloneUrl.value = "";
      sync();
      note.textContent = res.cloned ? "Cloned " + res.repo.name + " into " + res.repo.path + "."
        : res.repo.name + " is already on this computer: using " + res.repo.path + ".";
    } catch (e) {
      note.textContent = e.message; note.classList.add("warn-tx");
    }
    cloneBtn.disabled = false; cloneUrl.disabled = false; cloneBtn.textContent = "Clone";
  };
  cloneBtn.addEventListener("click", () => cloneIt(cloneUrl.value));
  cloneUrl.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); cloneIt(cloneUrl.value); } });
  const wantedBtn = h("button", { class: "btn small", type: "button", hidden: true }, "Clone it");
  let wantedRepo = "";
  wantedBtn.addEventListener("click", () => { wantedBtn.hidden = true; cloneIt(wantedRepo); });
  const sync = () => {
    pathRow.hidden = sel.value !== OTHER && known.length > 0;
    cloneRow.hidden = sel.value !== CLONE;
  };
  const fill = (res, issue) => {
    known = res.repos || [];
    const last = store.get("orbyte.repo", "");
    const match = known.find((r) => r.match);
    const prev = sel.value && sel.value !== OTHER ? sel.value : "";
    sel.replaceChildren(...known.map((r) => h("option", { value: r.path, title: r.path },
      r.name + (r.remote ? "  ·  " + r.remote : "  ·  " + r.path) + (r.match ? "  ← " + issue : ""))),
      h("option", { value: CLONE }, "Clone a repository…"),
      h("option", { value: OTHER }, "Other folder…"));
    const wanted = res.wanted || [];
    if (match) sel.value = match.path;
    else if (wanted.length) { sel.value = OTHER; path.value = ""; }
    else if (prev && known.some((r) => r.path === prev)) sel.value = prev;
    else if (known.some((r) => r.path === last)) sel.value = last;
    else if (known.length) sel.value = known[0].path;
    else { sel.value = OTHER; path.value = last; }
    note.textContent = !issue || !wanted.length ? (known.length ? "" : "A git repository on this computer")
      : match ? issue + " links to " + wanted[0] + "."
      : issue + " links to " + wanted.join(", ") + ", which is not on this computer yet.";
    note.classList.toggle("warn-tx", !!(issue && wanted.length && !match));
    wantedRepo = issue && wanted.length && !match ? wanted[0] : "";
    wantedBtn.hidden = !wantedRepo;
    wantedBtn.textContent = "Clone " + (wantedRepo.split("/").pop() || "it");
    forceRow.hidden = true; force.checked = false;
    sync();
  };
  const load = async () => {
    const issue = issueInput && !issueInput.disabled ? issueInput.value.trim().toUpperCase() : "";
    if (asked === issue) return;
    asked = issue;
    try { fill(await api("GET", "/api/v1/repos?issue=" + encodeURIComponent(issue)), issue); }
    catch { fill({ repos: [], wanted: [] }, ""); }
  };
  sel.addEventListener("change", () => { sync(); forceRow.hidden = true; force.checked = false; if (!pathRow.hidden) path.focus(); });
  if (issueInput) issueInput.addEventListener("change", load);
  load();
  return {
    el: h("div", { class: "repo-pick" }, sel, pathRow, cloneRow, h("div", { class: "repo-note-row" }, note, wantedBtn), forceRow),
    value: () => (sel.value === CLONE ? "" : sel.value === OTHER || !known.length ? path.value : sel.value).trim(),
    force: () => force.checked,
    // A refusal because the ticket links to another repository: switch to the
    // checkout Orbyte found, or offer to go ahead here.
    mismatch(err) {
      const d = err && err.data;
      if (!d || d.code !== "repo_mismatch") return err;
      const to = (d.suggest || [])[0];
      if (to) {
        if (!known.some((r) => r.path === to)) sel.prepend(h("option", { value: to }, to));
        sel.value = to; sync();
        const r = known.find((x) => x.path === to);
        return new Error("That ticket is for " + d.wanted[0] + ". Switched to " + (r ? r.name : to) + ": press the button again.");
      }
      forceRow.hidden = false;
      return err;
    },
  };
}

// pictureField: pictures attached before an agent exists (the notes of
// Plan with Core). Each is saved to the daemon as soon as it is added, and
// names() lists the saved ones. Paste and drop work on the given text box.
function pictureField(textbox) {
  let pics = [];
  const strip = h("div", { class: "prompt-images" });
  const file = h("input", { type: "file", accept: "image/png,image/jpeg,image/gif,image/webp", multiple: true, hidden: true });
  const draw = () => {
    strip.hidden = !pics.length;
    strip.replaceChildren(...pics.map((p) => h("div", { class: "thumb" + (p.up ? " up" : "") },
      p.url ? h("img", { src: p.url, alt: "", onclick: () => showPicture(p.url) }) : h("span", { class: "thumb-wait" }, "…"),
      h("button", { type: "button", "aria-label": "Remove picture", onclick: () => { pics = pics.filter((x) => x !== p); draw(); } }, "×"))));
  };
  const add = async (body, preview) => {
    const p = { url: preview || "", up: true };
    pics.push(p); draw();
    try {
      const res = await api("POST", "/api/v1/images", body);
      p.name = res.name; p.up = false;
      if (!p.url) p.url = "/api/v1/images/" + res.name;
    } catch (e) { pics = pics.filter((x) => x !== p); flash(e.message, true); }
    draw();
  };
  const addFile = async (f) => {
    if (!f || !/^image\/(png|jpeg|gif|webp)$/.test(f.type)) { flash("Attach a PNG, JPEG, GIF or WebP picture", true); return; }
    if (f.size > 10 * 1024 * 1024) { flash("That picture is over 10 MB", true); return; }
    const data = await readAsDataURL(f);
    add({ data }, data);
  };
  file.addEventListener("change", () => { [...file.files].forEach(addFile); file.value = ""; });
  textbox.addEventListener("paste", (e) => {
    const cd = e.clipboardData;
    if (!cd) return;
    const files = [...(cd.files || [])].filter((f) => f.type.startsWith("image/"));
    if (files.length) { e.preventDefault(); files.forEach(addFile); return; }
    const text = cd.getData("text/uri-list") || cd.getData("text/plain");
    const paths = imagePathsIn(text);
    if (paths.length && paths.length === String(text).split(/\r?\n/).filter((l) => l.trim()).length) {
      e.preventDefault(); paths.forEach((path) => add({ path }));
    }
  });
  textbox.addEventListener("dragover", (e) => { if ([...(e.dataTransfer.items || [])].some((i) => i.kind === "file")) { e.preventDefault(); textbox.classList.add("drop-over"); } });
  textbox.addEventListener("dragleave", () => textbox.classList.remove("drop-over"));
  textbox.addEventListener("drop", (e) => {
    const files = [...(e.dataTransfer.files || [])].filter((f) => f.type.startsWith("image/"));
    textbox.classList.remove("drop-over");
    if (files.length) { e.preventDefault(); files.forEach(addFile); }
  });
  draw();
  const button = h("button", { type: "button", class: "btn pic-add", onclick: () => file.click() },
    h("span", { class: "ed-ico", "aria-hidden": "true" }, strokeIcon(EDITOR_ICON.picture, 14)), "Add picture");
  return {
    el: h("div", { class: "pic-field" }, strip, h("div", { class: "row" }, button, h("small", { class: "meta" }, "or paste / drop a screenshot into the notes")), file),
    names: () => pics.filter((p) => p.name).map((p) => p.name),
    busy: () => pics.some((p) => p.up),
  };
}

function planStartDialog(issueKey) {
  const issue = h("input", { id: "p-issue", value: issueKey || "", placeholder: info.jira ? "PAY-142" : "Jira not configured", disabled: !info.jira });
  const repo = repoPicker("p-repo", issue);
  const task = h("textarea", { id: "p-task", placeholder: "Describe the work, or add notes for a Jira ticket" });
  const pics = pictureField(task);
  const noQA = h("input", { id: "p-noqa", type: "checkbox" });
  const noReview = h("input", { id: "p-noreview", type: "checkbox" });
  modal("Plan with Core", [
    h("p", { class: "meta" }, "A planner reads the ticket and the code, then proposes tasks for Dev, QA and Review. Nothing starts until you approve."),
    field("p-issue", "Jira ticket", issue), field("p-repo", "Repository", repo.el), field("p-task", "Task or notes", task), pics.el,
    h("div", { class: "row" }, h("label", { class: "row", for: "p-noqa" }, noQA, "Skip QA"), h("label", { class: "row", for: "p-noreview" }, noReview, "Skip review")),
  ], "Start planning", async () => {
    const skip = [noQA.checked ? "qa" : "", noReview.checked ? "review" : ""].filter(Boolean);
    if (pics.busy()) throw new Error("A picture is still being saved; try again in a moment.");
    const body = { repo: repo.value(), issue: issue.value.trim(), prompt: task.value.trim(), skip, force: repo.force(), images: pics.names() };
    if (!body.repo) throw new Error("Choose the repository.");
    if (!body.issue && !body.prompt && body.images.length) body.prompt = "See the attached pictures.";
    if (!body.issue && !body.prompt) throw new Error("Enter a Jira ticket or describe the work.");
    let p;
    try { p = await api("POST", "/api/v1/plans", body); } catch (err) { throw repo.mismatch(err); }
    store.set("orbyte.repo", body.repo);
    flash("Core is planning " + p.key);
  });
}

function card(s) {
  const d = doing(s);
  const back = (s.events || []).filter((e) => isOrbyte(e.from) && /ci|review|conflict/.test(e.kind)).length;
  let tag = null;
  if (s.status === "needs_input") tag = h("span", { class: "tag tag-you" }, h("span", { class: "dot" }), "Waiting on you");
  else if (s.status === "pr_ready") tag = h("span", { class: "tag tag-you" }, h("span", { class: "dot" }), "Waiting on you · merge");
  else if (s.status === "ci_failed") tag = h("span", { class: "tag tag-bad" }, "CI failed · sent back");
  else if (s.status === "merge_conflict") tag = h("span", { class: "tag tag-bad" }, "Merge conflict · rebase asked");
  else if (s.status === "merged") tag = h("span", { class: "tag tag-ok" }, "Merged");
  const pr = s.pr;
  const el = h("button", { class: "card" + (d.you ? " attn" : ""), type: "button", "data-key": s.id, onclick: () => openDrawer(s.id),
    draggable: s.role === "dev" && !s.terminated ? "true" : null, title: s.role === "dev" && !s.terminated ? "Drag onto QA or Review & CI to hand it over" : null },
    h("span", { class: "key", title: s.repoPath }, (s.mission || s.name) + " · " + repoName(s.repoPath) + (pr ? " · " + (pr.provider === "gitlab" ? "MR " : "PR ") + prLabel(pr) : "")),
    h("span", { class: "ttl" }, cardTitle(s)),
    s.reviewOf ? h("span", { class: "sub" }, title(s)) : null,
    tag,
    s.status === "needs_input" && s.attention ? h("span", { class: "why" }, s.attention) : null,
    s.watch && s.watch.held ? h("span", { class: "why" }, s.watch.held) : null,
    // A missing sign-in is said once, in the banner above the board.
    s.watch && s.watch.problem && !/No code host login/.test(s.watch.problem) ? h("span", { class: "why bad-tx" }, "Not watching the PR: " + s.watch.problem) : null,
    pr && pr.state === "open" ? h("span", { class: "checks-row" },
      h("span", { class: pr.ci === "passing" ? "ok-tx" : pr.ci === "failing" ? "bad-tx" : "" }, (pr.ci === "passing" ? "✓ " : pr.ci === "failing" ? "✕ " : "") + "CI " + (pr.ci === "none" ? "none" : pr.ci)),
      back ? h("span", { class: "meta" }, "Sent back " + back + "×") : null) : null,
    h("span", { class: "foot" }, av(s), h("span", {}, s.name + " · " + d.text.toLowerCase() + (s.activityAt ? " · " + ago(s.activityAt) : ""))));
  if (el.draggable) {
    el.addEventListener("dragstart", (e) => {
      dragId = s.id;
      dragFrom = column(s);
      e.dataTransfer.effectAllowed = "copy";
      e.dataTransfer.setData("text/plain", s.name);
      el.classList.add("dragging");
      $("board").classList.add("dragging");
      for (const c of $("board").querySelectorAll(".col")) c.classList.toggle("drop-ok", !!DROP[c.dataset.col] && c.dataset.col !== dragFrom);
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
  dragFrom = null;
  const b = $("board");
  b.classList.remove("dragging");
  for (const c of b.querySelectorAll(".col")) c.classList.remove("drop-ok", "drop-over");
  for (const c of b.querySelectorAll(".card.dragging")) c.classList.remove("dragging");
  if (renderPending) { renderPending = false; render(); }
}

function wireDrop(col, role) {
  col.addEventListener("dragover", (e) => {
    // A card's own column is not a drop target: letting go of a card where it
    // already is must not start anything.
    if (!dragId || col.dataset.col === dragFrom) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "copy";
    col.classList.add("drop-over");
  });
  col.addEventListener("dragleave", (e) => { if (!col.contains(e.relatedTarget)) col.classList.remove("drop-over"); });
  col.addEventListener("drop", (e) => {
    e.preventDefault();
    const id = dragId, from = dragFrom;
    endDrag();
    if (id && from !== col.dataset.col) handOver(id, role);
  });
}

function handOver(id, role) {
  const s = sessions.find((x) => x.id === id);
  if (!s) return;
  const what = role === "qa" ? "QA" : "a review";
  const go = async () => {
    const x = await api("POST", `/api/v1/sessions/${s.id}/handoff`, { role });
    flash(x.reused ? x.name + " was already on " + s.name + "'s work: asked it to look again"
      : x.name + " (" + x.roleLabel + ") picked up " + (s.mission || s.name + "'s work"));
  };
  // Already being checked: the agent on it is asked to look again, no copy.
  const already = sessions.some((x) => x.reviewOf === s.id && x.role === role && !x.terminated && !x.archived && x.activity !== "exited");
  if (!already && (s.status === "working" || s.status === "starting")) {
    modal("Hand " + s.name + "'s work to " + what + "?", [
      h("p", {}, s.name + " is still working. " + (role === "qa" ? "QA" : "The reviewer") + " starts from what " + s.name + " has committed so far, on branch " + s.branch + "."),
    ], role === "qa" ? "Hand to QA" : "Start review", go);
    return;
  }
  act(go, "");
}

async function archiveDone() {
  const done = visible().filter((x) => column(x) === "done" && x.role !== "core" && !folded(x));
  // Their stopped QA and Review agents go with them.
  const ids = new Set(done.map((x) => x.id));
  const helpers = visible().filter((x) => x.terminated && folded(x) && ids.has(x.reviewOf));
  for (const x of [...done, ...helpers]) {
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
    h("p", {}, (s.terminated ? "" : s.name + " is stopped first. ") + "Its history, messages and hand-offs are removed from Orbyte and can't be brought back. Its git branch " + s.branch + " stays."),
    s.resident ? null : h("label", { class: "row", for: "f-delwt" }, rm, "Also remove its worktree folder (kept if it has uncommitted changes)"),
  ], "Delete for good", async () => {
    const res = await api("DELETE", `/api/v1/sessions/${s.id}`, { removeWorktree: rm.checked });
    if (openId === s.id) closeDrawer();
    flash("Deleted " + res.name + (res.worktreeRemoved ? ". Worktree removed." : res.worktreeNote ? ". " + res.worktreeNote : ""));
  });
}

// ----- mission view -----

// A page that opens fades in and rises a few pixels: quick, so it never
// slows you down.
function enter(el) {
  if (!el || !motionOn()) return;
  el.animate([{ opacity: 0, transform: "translateY(6px)" }, { opacity: 1, transform: "none" }], { duration: 200, easing: EASE });
}

function openDrawer(id) {
  const fresh = openId !== id;
  if (fresh) hideMenu();
  openId = id;
  lastScreen = null;
  $("d-more").open = false;
  showPage("mission");
  fillDrawer();
  pollScreen();
  // A terminal agent keeps no conversation to read: its Terminal tab is it.
  const x = sessions.find((y) => y.id === id);
  const viaTerm = !!x && TERMINAL_AGENTS.has(x.agent);
  $("v-chat").disabled = viaTerm;
  $("v-chat").title = viaTerm ? agentLabel(x.agent) + " has no Chat view: Orbyte follows it from its terminal." : "";
  if (viaTerm) { view = "terminal"; $("v-term").setAttribute("aria-pressed", "true"); $("v-chat").setAttribute("aria-pressed", "false"); $("d-term").hidden = false; $("d-chat").hidden = true; clearTimeout(chatTimer); fillDrawer(); }
  else setView(store.get("orbyte.view", view));
  if (fresh) enter($("drawer"));
}

function closeDrawer() {
  openId = null;
  showPage("board");
  clearTimeout(screenTimer);
  clearTimeout(chatTimer);
  render();
  enter($("board"));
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
  if (s.status === "pr_ready" && s.pr && s.pr.ci !== "passing") return "Ready to merge, no CI";
  return (STATUS[s.status] || [s.status])[0];
}

// What the person has to do, if anything, and how to answer it.
function needsOf(s) {
  if (s.terminated) return null;
  if (s.status === "needs_input" && s.asking) {
    // A Claude Code menu before the agent runs (folder trust, MCP servers...).
    return { why: "Claude Code asks: " + s.asking.question, asking: s.asking.options || [], permission: true };
  }
  if (s.status === "needs_input" && /signed out/i.test(s.attention || "") && /carry on\.$/.test(s.attention)) {
    return { why: s.attention, signedOut: true };
  }
  if (s.status === "needs_input") {
    const why = s.attention || "Waiting for your input";
    const permission = s.activity === "blocked" || /permission|wants to use/i.test(why);
    return { why, permission };
  }
  if (s.status === "paused" && s.paused && s.paused.gaveUp) return { why: pauseText(s) + ". Orbyte stopped carrying it on.", paused: true };
  if (s.status === "sign_off" && s.signOff) return { why: "Done: " + changeLine(s.signOff) + ". Approve before QA and Review.", signoff: true };
  if (s.status === "pr_ready" && s.pr) return { why: prLabel(s.pr) + (s.pr.ci === "passing" ? " passed CI" : " has no CI") + ". Review it and merge when you are happy.", pr: true };
  return null;
}

// The people and steps of the mission this agent belongs to.
function missionGroup(s) {
  if (s.mission) return sessions.filter((x) => x.mission === s.mission && x.role !== "core");
  const ids = new Set([s.id, s.reviewOf].filter(Boolean));
  return sessions.filter((x) => ids.has(x.id) || (x.reviewOf && ids.has(x.reviewOf)));
}

function finished(x) { return x.terminated || x.status === "merged" || (x.activity === "idle" && x.turns > 0); }

// qaVerdict reads QA's result from its last message to the Dev: tests pass,
// or failures sent back. Null when it has said nothing yet.
function qaVerdict(qa, dev, group) {
  if (!qa || !dev) return null;
  let last = null;
  for (const x of group) for (const e of x.events || []) {
    if (e.kind === "message" && e.from === qa.name && x.id === dev.id && (!last || e.at > last.at)) last = e;
  }
  if (!last) return null;
  const t = last.text || "";
  if (/\b(fail(s|ed|ing|ures?)?|broken|regression|does not work|doesn't work)\b/i.test(t) && !/\b(no|0|zero) fail/i.test(t)) return { at: last.at, bad: true, text: "Found failures" };
  if (/\b(all|every)\b[^.]*\bpass|\btests? pass|\bpassed\b|\blooks good\b|\bverified\b/i.test(t)) return { at: last.at, text: "Tests passed" };
  return { at: last.at, text: "Reported" };
}

// ----- Workflow: where one Dev's work is, from the plan to the merge -----
//
// Every step is in one of six states, and each state has one look:
//   done     finished, with who and when
//   active   an agent or CI is on it now
//   you      your move
//   problem  it stopped or is out of date, and somebody has to decide
//   failed   it ran and the answer is no
//   next / skipped   not reached yet / left out
// A step only says what is on record: an agent that quit without reporting
// is "no result", never green and never "still running".
const FLOW_ICONS = {
  paused: [["path", { d: "M9 6v12M15 6v12" }]],
  done: [["path", { d: "M20 6 9 17l-5-5" }]],
  failed: [["path", { d: "M18 6 6 18M6 6l12 12" }]],
  problem: [["path", { d: "M12 6v7M12 17.5h.01" }]],
  skipped: [["path", { d: "M7 12h10" }]],
};
const plural = (n, one, many) => n + " " + (n === 1 ? one : many || one + "s");
const andList = (a) => (a.length < 2 ? a.join("") : a.slice(0, -1).join(", ") + " and " + a[a.length - 1]);

function lastEvent(x, test) {
  let hit = null;
  for (const e of (x && x.events) || []) if (test(e) && (!hit || e.at >= hit.at)) hit = e;
  return hit;
}

// A paused agent in its step: until when.
function pauseStep(x) { return x.paused && !x.paused.held && !x.paused.gaveUp ? "Paused until " + pauseClock(x.paused.until) : "Paused"; }

// checkStep reads QA or Review: what it reported, or why there is nothing.
function checkStep(role, x, dev, report, words) {
  const at = report && report.at;
  if (x.status === "needs_input") return { state: "you", text: "Needs your answer" };
  if (x.status === "paused") return { state: "paused", text: pauseStep(x) };
  if (x.activity === "active" || x.activity === "starting") return { state: "active", text: words.doing, at: x.activityAt };
  if (report && report.bad) {
    // The Dev has worked since: whether it is fixed, nobody has checked.
    const since = lastEvent(dev, (e) => (e.kind === "turn" || e.kind === "signoff") && e.at > at);
    return since && dev.activity !== "active" ? { state: "problem", text: "Fixes not rechecked", at } : { state: "failed", text: "Found failures", at };
  }
  if (report) {
    const later = lastEvent(dev, (e) => e.kind === "approved" && e.at > at);
    return { state: "done", text: report.text, at, note: later ? "before your last approval" : "" };
  }
  if (x.activity === "exited" || (x.terminated && !(x.turns > 0))) return { state: "problem", text: "Stopped, no result" };
  if (x.turns > 0) return role === "review" ? { state: "done", text: "No comments", at: x.activityAt } : { state: "problem", text: "No result reported" };
  return { state: "active", text: words.doing };
}

function workflow(s) {
  const all = missionGroup(s);
  const plan = s.mission ? plans.find((p) => p.key === s.mission) : null;
  const skip = (plan && plan.skip) || [];
  const last = (role, ok) => all.filter((x) => x.role === role && (!ok || ok(x))).slice(-1)[0];
  // This agent's own work: a ticket can have several Devs, each with a
  // workflow of its own.
  const dev = s.role === "dev" ? s : sessions.find((x) => x.id === s.reviewOf && x.role === "dev") || (s.reviewOf ? null : last("dev"));
  const checks = (role) => (s.role === role ? s : last(role, (x) => !dev || !x.reviewOf || x.reviewOf === dev.id));
  const qa = checks("qa"), rv = checks("review");
  const pr = dev && dev.pr, prn = pr ? prLabel(pr) : "";
  const merged = !!pr && pr.state === "merged", closed = !!pr && pr.state === "closed";
  const busy = !!dev && (dev.activity === "active" || dev.activity === "starting");
  const ready = !!dev && dev.status === "pr_ready";
  const signedOff = lastEvent(dev, (e) => e.kind === "approved");
  const approved = !!dev && (!!dev.approvedHead || !!signedOff);
  const steps = [];
  const add = (key, label, who, st) => { steps.push(Object.assign({ key, label, who: who || null, note: "" }, st)); };
  const you = { name: "You", letter: "Y", cls: "r-you" };

  if (plan) {
    const st = { drafting: ["active", "Planning"], proposed: ["you", "Needs your approval"], approved: ["done", "Approved"], done: ["done", "Done"], failed: ["failed", "Failed"], rejected: ["failed", "Cancelled"] }[plan.status] || ["active", plan.status];
    const t = (plan.tasks || []).find((x) => x.note && (x.status === "failed" || x.status === "cancelled"));
    add("plan", "Plan", { name: "Core", role: "core" }, { state: st[0], text: st[1], at: plan.updatedAt || plan.createdAt, note: st[0] === "failed" ? (t && t.note) || plan.feedback || "" : "" });
  }

  // Dev.
  let why = "";
  if (!dev) {
    const by = ((s.events || []).find((e) => e.kind === "spawn") || {}).from;
    add("dev", "Dev", s.reviewOf && by ? { name: by, role: "dev" } : null, s.reviewOf ? { state: "skipped", text: "Deleted from Orbyte" } : { state: "next", text: "Not started" });
  } else {
    let st;
    if (merged) st = { state: "done", text: "Done" };
    else if (dev.status === "needs_input") st = { state: "you", text: "Needs your answer", at: dev.activityAt };
    else if (dev.status === "paused") st = { state: "paused", text: pauseStep(dev) };
    else if (busy) {
      const turn = lastEvent(dev, (e) => e.kind === "turn");
      const told = lastEvent(dev, (e) => isOrbyte(e.from) && /^(ci|review|conflict)$/.test(e.kind) && (!turn || e.at >= turn.at));
      why = told ? { ci: "fixing the failing CI", review: "answering review comments", conflict: "resolving a merge conflict" }[told.kind] : "";
      st = { state: "active", text: told ? { ci: "Fixing CI", review: "Answering review", conflict: "Resolving conflict" }[told.kind] : dev.activity === "starting" ? "Starting" : "Working", at: dev.activityAt };
    } else if (dev.signOff || approved || pr) st = { state: "done", text: "Done", at: dev.signOff ? dev.signOff.at : dev.activityAt };
    else if (dev.activity === "exited" || dev.terminated) st = { state: "problem", text: dev.cutOff ? "Cut off, not finished" : "Stopped, not finished", at: dev.activityAt };
    else if (dev.turns > 0) st = { state: "you", text: "Waiting for your reply", at: dev.activityAt };
    else st = { state: "next", text: "Waiting for a task" };
    add("dev", "Dev", dev, st);
  }

  // Sign-off.
  if (dev && dev.signOff && !busy) add("signoff", "Sign-off", you, { state: "you", text: "Your approval", at: dev.signOff.at });
  else if (approved) add("signoff", "Sign-off", you, { state: "done", text: "Approved", at: signedOff && signedOff.at, note: pr && pr.headSha && dev.approvedHead && pr.headSha !== dev.approvedHead && !merged ? "newer commits since" : "" });
  else if (merged || qa || rv || (pr && !busy)) add("signoff", "Sign-off", null, { state: "skipped", text: "Not asked" });
  else add("signoff", "Sign-off", null, { state: "next", text: "After Dev" });

  // QA and Review.
  const waits = approved || pr ? "Not started" : "After sign-off";
  const said = qa && dev ? qaVerdict(qa, dev, all) : null;
  if (qa) add("qa", "QA", qa, checkStep("qa", qa, dev, said, { doing: "Testing" }));
  else add("qa", "QA", null, skip.includes("qa") ? { state: "skipped", text: "Skipped" } : merged ? { state: "skipped", text: "Not run" } : { state: "next", text: waits });
  if (rv) {
    const notes = dev ? (dev.events || []).filter((e) => (e.kind === "review" || e.kind === "message") && e.from === rv.name) : [];
    const n = notes.filter((e) => e.kind === "review" && !/^Review summary/.test(e.text)).length;
    add("review", "Review", rv, checkStep("review", rv, dev, notes.length ? { at: notes[notes.length - 1].at, text: n ? plural(n, "comment") : "Reviewed" } : null, { doing: "Reviewing" }));
  } else add("review", "Review", null, skip.includes("review") ? { state: "skipped", text: "Skipped" } : merged ? { state: "skipped", text: "Not run" } : { state: "next", text: waits });

  // CI.
  const failing = pr ? (pr.checks || []).filter((c) => c.failed).map((c) => c.name) : [];
  const ciAt = (lastEvent(dev, (e) => e.kind === "ci" && !isOrbyte(e.from)) || {}).at;
  add("ci", "CI", null, !pr ? { state: "next", text: "After the PR opens" }
    : pr.ci === "passing" ? { state: "done", text: "Passed", at: ciAt, note: pr.checks && pr.checks.length ? plural(pr.checks.length, "check") : "" }
    : pr.ci === "failing" ? { state: "failed", text: "Failed", at: ciAt, note: andList(failing.slice(0, 2)) + (failing.length > 2 ? " +" + (failing.length - 2) : "") }
    : pr.ci === "pending" ? { state: "active", text: "Running" }
    : { state: "skipped", text: "No CI here" });

  // Merge.
  const mergedAt = (lastEvent(dev, (e) => e.kind === "merged") || {}).at;
  add("merge", "Merge", merged || ready ? you : null, merged ? { state: "done", text: "Merged", at: mergedAt }
    : closed ? { state: "failed", text: "Closed, not merged" }
    : pr && pr.conflict ? { state: "failed", text: "Conflict", note: pr.baseBranch ? "with " + pr.baseBranch : "" }
    : ready ? { state: "you", text: "Ready to merge" }
    : { state: "next", text: !pr ? "After the PR opens" : pr.draft ? "PR is a draft" : approved ? "After CI" : "After sign-off" });
  if (merged) for (const x of steps) if (x.state === "problem" || x.state === "you" || x.state === "active") { x.state = "skipped"; if (x.key !== "dev") x.text = "No result"; }

  const by = Object.fromEntries(steps.map((x) => [x.key, x]));
  const F = { steps, now: null, text: "", tone: "", acts: [], dev };
  const say = (key, tone, text, ...acts) => { F.now = by[key] || null; F.tone = tone; F.text = text; F.acts = acts.filter(Boolean); };
  const open = (x) => (x && x.id !== s.id ? { label: "Open " + x.name, run: () => openDrawer(x.id) } : null);
  const write = (x) => ({ label: "Message " + x.name, run: () => { openDrawer(x.id); setTimeout(() => $("d-msg").focus(), 50); } });
  const link = pr ? { label: (ready ? "Merge " : "Open ") + prn, href: pr.url } : null;
  const again = (role) => ({ label: "Start " + (role === "qa" ? "QA" : "Review") + " again", run: () => handOver(dev.id, role) });

  const asks = [dev, qa, rv].find((x) => x && !x.terminated && x.status === "needs_input");
  const slept = [dev, qa, rv].find((x) => x && !x.terminated && x.status === "paused" && x.paused);
  const running = [by.qa, by.review].filter((x) => x.state === "active");
  const stuck = [by.qa, by.review].filter((x) => x.state === "problem");
  if (merged) say("merge", "done", prn + " is merged" + (mergedAt ? " · " + ago(mergedAt) + " ago" : "") + ".", link && { label: "Open " + prn, href: pr.url });
  else if (plan && plan.status === "proposed") say("plan", "you", "Core's plan is waiting for your approval.", { label: "Review plan", run: () => planDialog(plan.key), main: true });
  else if (asks) say(asks === dev ? "dev" : asks === qa ? "qa" : "review", "you", asks.name + " is waiting for your answer.", open(asks));
  else if (slept) say(slept === dev ? "dev" : slept === qa ? "qa" : "review", "paused", slept.name + (slept.paused && slept.paused.kind === "service" ? " was stopped by an error of the service" : " reached its usage limit")
    + (slept.paused && (slept.paused.held || slept.paused.gaveUp) ? " and waits for you." : " and carries on " + (new Date(slept.paused.until) > Date.now() ? pauseAt(slept.paused.until) : "shortly") + "."), open(slept));
  else if (busy) say("dev", "active", dev.name + " is " + (why || (dev.activity === "starting" ? "starting" : "working on it")) + ".", open(dev));
  else if (dev && dev.signOff) say("signoff", "you", dev.name + " is done: " + changeLine(dev.signOff) + ". Approve it to go on.", { label: "Review changes", run: () => signOffDialog(dev.id), main: true });
  else if (closed) say("merge", "failed", prn + " was closed without merging.", { label: "Open " + prn, href: pr.url });
  else if (pr && pr.conflict) say("merge", "failed", prn + " conflicts with " + (pr.baseBranch || "its base branch") + ", and " + dev.name + " has stopped working on it.", dev.terminated ? null : write(dev), link);
  else if (by.ci.state === "failed") say("ci", "failed", "CI failed on " + prn + (failing.length ? " (" + andList(failing.slice(0, 2)) + ")" : "") + ", and " + dev.name + " finished its turn without fixing it.", dev.terminated ? null : write(dev), link);
  else if (running.length) say(running[0].key, "active", andList(running.map((x) => x.who.name + " is " + x.text.toLowerCase())) + "." + (ready ? " You can wait, or merge " + prn + " now." : ""), open(running[0].who), ready ? link : null);
  else if (by.ci.state === "active") say("ci", "active", "CI is running on " + prn + ".", link);
  else if (by.qa.state === "failed") say("qa", "failed", qa.name + " found failures and sent them to " + dev.name + ".", open(qa));
  else if (stuck.length) {
    const recheck = stuck[0].text === "Fixes not rechecked", quiet = stuck[0].text === "No result reported";
    const names = andList(stuck.map((x) => x.who.name));
    say(stuck[0].key, "problem", recheck ? qa.name + " found failures. " + dev.name + " has worked on them, but nobody has tested again."
      : quiet ? names + " finished without reporting a result to " + (dev ? dev.name : "the Dev") + "."
      : names + " stopped before reporting, so " + (stuck.length > 1 ? "this is not tested or reviewed" : stuck[0].key === "qa" ? "this is not tested" : "this is not reviewed") + ".",
      quiet ? open(stuck[0].who) : null, dev && !dev.terminated ? Object.assign(again(stuck[0].key), { main: true }) : null, ready ? link : null);
  } else if (ready) {
    const gaps = [by.ci.state === "skipped" ? "it has no CI" : "", by.qa.state !== "done" ? "QA was not run" : "", by.review.state !== "done" ? "nobody reviewed it" : ""].filter(Boolean);
    say("merge", "you", prn + " is ready to merge" + (gaps.length ? ", but " + andList(gaps) : "") + ".", !rv && !dev.terminated ? { label: "Start a review", run: () => handOver(dev.id, "review") } : null, Object.assign({}, link, { main: true }));
  } else if (by.dev.state === "problem") say("dev", "problem", dev.name + (dev.cutOff ? " was cut off in the middle of its task." : " stopped before finishing."), dev.terminated ? null : { label: dev.cutOff ? "Carry on" : "Open " + dev.name + " again", run: () => restartAgent(dev), main: true });
  else if (by.dev.state === "you") say("dev", "you", dev.name + " ended its turn with nothing to approve. Reply to it, or give it the next step.", dev.id === s.id ? { label: "Reply", run: () => $("d-msg").focus() } : write(dev));
  else if (plan && plan.status === "drafting") say("plan", "active", "Core is planning this.");
  else { const n = steps.find((x) => x.state === "next"); if (n) say(n.key, "", approved && !pr ? "Approved. The PR has not been opened yet." : pr ? prn + " is open." : "Not started yet.", link); }
  return F;
}

// stepEvents is what happened in one step, for its card.
function stepEvents(key, F, s) {
  const dev = F.dev, st = F.steps.find((x) => x.key === key), who = st && st.who;
  return (e, x) => {
    const mine = dev && x.id === dev.id;
    switch (key) {
      case "dev": return mine && !/^(approved|merged|ci|jira|archived)$/.test(e.kind) && !(e.from && !isOrbyte(e.from) && e.kind === "review") || (mine && e.kind === "ci" && isOrbyte(e.from));
      case "signoff": return mine && (e.kind === "signoff" || e.kind === "approved" || /^Asked for changes/.test(e.text || ""));
      case "qa": case "review": return !!who && (x.id === who.id || (mine && (e.from === who.name || (e.kind === "handoff" && (e.text || "").includes(who.name)))));
      case "ci": return mine && e.kind === "ci";
      case "merge": return mine && /^(pr|conflict|merged|wrapped)$/.test(e.kind);
      case "plan": return x.role === "core";
    }
    return false;
  };
}
// Facts under a step's name in its card.
function stepFacts(key, F) {
  const dev = F.dev, out = [];
  if (!dev) return out;
  if (key === "dev") {
    const n = (k) => (dev.events || []).filter((e) => isOrbyte(e.from) && e.kind === k).length;
    const back = [["ci", "CI"], ["review", "review"], ["conflict", "conflicts"]].map(([k, l]) => [n(k), l]).filter(([c]) => c);
    out.push("Started " + clock(dev.createdAt));
    if (dev.turns) out.push(plural(dev.turns, "turn"));
    if (back.length) out.push("Sent back " + back.reduce((a, [c]) => a + c, 0) + "× (" + back.map(([c, l]) => l + " " + c).join(", ") + ")");
  }
  if (key === "ci" && dev.pr) for (const c of (dev.pr.checks || []).filter((c) => c.failed)) out.push("Failed: " + c.name);
  if ((key === "ci" || key === "merge") && dev.pr) out.push(prLabel(dev.pr) + (dev.pr.baseBranch ? " into " + dev.pr.baseBranch : ""));
  return out;
}

let stepOpen = null; // the step whose card is open: { id, key }
function closeStep() { stepOpen = null; $("step-pop").hidden = true; for (const b of document.querySelectorAll(".flow-step[aria-expanded=true]")) b.setAttribute("aria-expanded", "false"); }
function drawStep(s, F) {
  const pop = $("step-pop");
  if (!stepOpen || stepOpen.id !== s.id) { if (!pop.hidden) closeStep(); return; }
  const st = F.steps.find((x) => x.key === stepOpen.key), b = $("d-pipe").querySelector('[data-step="' + stepOpen.key + '"]');
  if (!st || !b) return closeStep();
  const rows = timeline(s, stepEvents(st.key, F, s), 6);
  const facts = stepFacts(st.key, F);
  pop.replaceChildren(
    h("div", { class: "sp-head" }, h("b", {}, st.label), h("span", { class: "fs-" + st.state }, st.text + (st.note ? ", " + st.note : "")), h("span", { class: "grow" }),
      st.who && st.who.id && st.who.id !== s.id ? h("button", { class: "linkish", type: "button", onclick: () => { closeStep(); openDrawer(st.who.id); } }, "Open " + st.who.name) : null),
    facts.length ? h("div", { class: "meta" }, facts.join(" · ")) : null,
    rows.length ? h("ol", { class: "timeline sp-list" }, ...rows) : h("p", { class: "meta" }, st.state === "next" ? "Not reached yet." : "Nothing recorded for this step."));
  pop.hidden = false;
  const r = b.getBoundingClientRect();
  pop.style.left = Math.max(12, Math.min(r.left - 6, innerWidth - pop.offsetWidth - 12)) + "px";
  pop.style.top = Math.min(r.bottom + 8, innerHeight - pop.offsetHeight - 12) + "px";
}
document.addEventListener("pointerdown", (e) => { if (stepOpen && !e.target.closest("#step-pop, .flow-step")) closeStep(); });
document.addEventListener("keydown", (e) => { if (e.key === "Escape" && stepOpen) { e.preventDefault(); e.stopImmediatePropagation(); closeStep(); } }, true);

const stepStates = new Map(); // each agent's step states, to see one finish
function drawFlow(s) {
  const F = workflow(s), was = stepStates.get(s.id) || {}, now = {};
  $("d-pipe").replaceChildren(...F.steps.map((st) => {
    now[st.key] = st.state;
    const fresh = rendered && was[st.key] && was[st.key] !== "done" && st.state === "done";
    const when = st.at && (st.state === "done" || st.state === "active" || st.state === "failed" || st.state === "problem" || st.state === "you") ? ago(st.at) : "";
    const under = [st.who && st.who.name, when && (st.state === "done" || st.state === "failed" ? when + " ago" : when)].filter(Boolean).join(" · ");
    const cur = F.now === st;
    return h("li", { class: "flow-li fs-" + st.state + (cur ? " current" : "") + (fresh ? " just-done" : ""), "aria-current": cur ? "step" : null },
      h("button", { class: "flow-step", type: "button", "data-step": st.key, "aria-expanded": String(!!stepOpen && stepOpen.id === s.id && stepOpen.key === st.key),
        title: st.note ? st.text + ", " + st.note : null,
        onclick: () => { stepOpen = stepOpen && stepOpen.key === st.key && stepOpen.id === s.id ? null : { id: s.id, key: st.key }; if (stepOpen) drawFlow(s); else closeStep(); } },
        h("span", { class: "node", "aria-hidden": "true" }, FLOW_ICONS[st.state] ? strokeIcon(FLOW_ICONS[st.state], 11) : null),
        h("span", { class: "fl" }, st.label),
        h("span", { class: "ft" }, st.text),
        h("span", { class: "fw" }, st.note || under)));
  }));
  stepStates.set(s.id, now);
  const head = $("d-head");
  head.hidden = !F.text;
  head.className = "flow-head fs-" + (F.tone || "next");
  head.replaceChildren(h("span", { class: "fh-tag" }, { you: "Your move", active: "In progress", paused: "Paused", problem: "Needs a decision", failed: "Blocked", done: "Finished" }[F.tone] || "Next"),
    h("span", { class: "fh-text" }, F.text),
    ...F.acts.map((a) => a.href ? h("a", { class: "btn small" + (a.main ? " btn-p" : ""), href: a.href, target: "_blank", rel: "noopener" }, a.label)
      : h("button", { class: "btn small" + (a.main ? " btn-p" : ""), type: "button", onclick: a.run }, a.label)));
  drawStep(s, F);
}


function timeline(s, only, max = 40) {
  const group = s.resident ? [s] : missionGroup(s);
  const items = [];
  // What you type yourself lives in the live terminal; hand-offs are what
  // passes between agents, Core and Orbyte.
  for (const x of group) for (const e of x.events || []) if (only ? only(e, x) : !(e.kind === "message" && e.from === "You")) items.push({ e, x });
  items.sort((a, b) => new Date(a.e.at) - new Date(b.e.at));
  const lastNeed = {};
  for (const { e, x } of items) if (e.kind === "needs") lastNeed[x.id] = e;
  const orbyte = () => av({ letter: "O", role: "core" });
  const agentNamed = (name) => sessions.find((y) => y.name === name && !y.terminated);
  return items.slice(-max).map(({ e, x }) => {
    let dot = av(x), line, extra = e.text, meta = "";
    switch (e.kind) {
      case "spawn":
        line = x.resident ? e.text : x.name + " (" + x.roleLabel + ") picked up the work";
        if (x.resident || x.reviewOf) extra = "";
        if (e.from) meta = "Started by " + e.from;
        break;
      case "message":
        if (isOrbyte(e.from)) { dot = orbyte(); line = "Orbyte → " + x.name; }
        else { const from = agentNamed(e.from); dot = from ? av(from) : av({ name: e.from || "?", role: "core" }); line = e.from + " → " + x.name; }
        break;
      case "needs":
        dot = av({ letter: "?" }, "r-you");
        line = x.name + (lastNeed[x.id] === e && x.status === "needs_input" ? " needs you" : " asked you");
        break;
      case "turn": line = x.name + " finished a turn"; extra = ""; break;
      case "review":
        if (isOrbyte(e.from)) { dot = orbyte(); line = "Orbyte → " + x.name; }
        else if (e.from && e.from !== x.name) {
          const by = agentNamed(e.from);
          dot = by ? av(by) : dot;
          line = e.from + " → " + x.name + " (on the PR)";
          extra = e.text.replace(/^Commented on the PR /, "");
        } else { line = x.name + " replied on the PR"; extra = e.text.replace(/^Replied on the PR /, ""); }
        break;
      case "ci":
      case "conflict":
        if (isOrbyte(e.from)) { dot = orbyte(); line = "Orbyte → " + x.name; break; }
        if (e.kind === "conflict" || /fail/i.test(e.text)) dot = av({ letter: "!" }, "r-bad");
        line = x.name + ": " + e.text; extra = "";
        break;
      case "approved": dot = av({ letter: "Y" }, "r-you"); line = e.text; extra = ""; break;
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
  $("d-title").replaceChildren(...(s.resident
    ? [h("span", { class: "core-mark", "aria-hidden": "true" }, h("img", { src: "core.svg", alt: "" })), "Core, your orchestrator"]
    : [title(s)]));
  $("d-title").title = s.resident ? "" : title(s);
  const meta = [];
  if (s.resident) meta.push(h("span", {}, "Tell Core what you want; it assigns the work and watches the crew"));
  else {
    meta.push(h("span", {}, av(s), s.name + " · " + s.roleLabel + (s.terminated ? " · stopped" : "")));
    if (s.mission) meta.push(h("span", { class: "mono" }, s.mission));
    if (s.branch) meta.push(h("span", { class: "mono" }, s.branch));
  }
  // What it is doing is said once: in the line over its workflow.
  if (s.resident) meta.push(h("span", {}, statusLabel(s) + (s.activityAt ? " · " + ago(s.activityAt) : "")));
  if (s.createdAt) meta.push(h("span", {}, "Started " + clock(s.createdAt)));
  $("d-meta").replaceChildren(...meta);
  $("d-stop").hidden = s.terminated || s.activity !== "active";

  const nb = $("d-needs");
  // In Core's chat the whole crew's questions are here too: you answer them
  // where you talk, not in each agent's terminal.
  const asks = [];
  if (s.status === "paused" && s.paused) asks.push(pauseCard(s));
  else if (need && !need.pr) asks.push(questionCard(s, need));
  if (s.resident) asks.push(...crewAsks(s, asks.length > 0));
  nb.hidden = !asks.length;
  // Leave cards that did not change where they are: focus and typing stay.
  if (asks.length !== nb.children.length || asks.some((c, i) => nb.children[i] !== c)) {
    const c = $("d-chat"), low = c.scrollHeight - c.scrollTop - c.clientHeight < 60;
    nb.replaceChildren(...asks);
    if (low) c.scrollTop = c.scrollHeight; // the newest message stays above the box
  }

  const w = s.watch || {};
  const strip = $("d-watch");
  strip.hidden = !(w.problem || w.held);
  strip.className = "strip" + (w.problem ? "" : " held");
  strip.textContent = w.problem ? (/No code host login/.test(w.problem) ? "This repository's code host isn't connected, so Orbyte can't open or watch its pull request. Connect it in Settings › Connections." : "Orbyte can't watch this PR: " + w.problem) : w.held || "";

  const pipe = $("d-pipe");
  pipe.classList.toggle("crew-strip", !!s.resident && workers.length > 0);
  pipe.classList.toggle("flow", !s.resident);
  if (s.resident) { $("d-head").hidden = true; closeStep(); }
  if (s.resident) {
    // One line however many agents there are: who needs you first, those
    // that have stopped last.
    const rank = (x) => (doing(x).you || x.status === "sign_off" ? 0 : x.status === "exited" ? 2 : 1);
    pipe.replaceChildren(...(workers.length ? workers.slice().sort((a, b) => rank(a) - rank(b)).map((x) => {
      const d = doing(x);
      return h("li", { class: "chip" + (rank(x) === 0 ? " you" : d.bad ? " bad" : "") + (x.status === "exited" ? " gone" : "") },
        h("button", { type: "button", onclick: () => openDrawer(x.id),
          title: x.name + " · " + x.roleLabel + shortAgent(x.agent) + (x.mission ? " · " + x.mission : "") + "\n" + crewLine(x) },
          av(x), h("b", {}, x.name), stateBadge(x)));
    }) : [h("li", { class: "step s-none" }, h("span", { class: "bar" }), h("span", { class: "lbl" }, "Crew"), h("span", { class: "sub" }, "No workers yet. Ask Core to plan a ticket."))]));
  } else {
    drawFlow(s);
  }

  const acts = [];
  if (!s.terminated && s.role === "dev" && !s.pr) acts.push(h("button", { type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/pr`, {}), "PR opened") }, "Open PR / MR"));
  if (!s.terminated && s.role === "dev") {
    acts.push(h("button", { type: "button", onclick: () => handOver(s.id, "qa") }, "Hand to QA"));
    acts.push(h("button", { type: "button", onclick: () => handOver(s.id, "review") }, "Start review"));
  }
  if (s.pr) acts.push(h("a", { href: s.pr.url, target: "_blank", rel: "noopener" }, "Open " + (s.pr.provider === "gitlab" ? "MR " : "PR ") + prLabel(s.pr)));
  if (!s.resident) acts.push(h("button", { type: "button", onclick: () => renameDialog(s) }, "Rename"));
  if (!s.terminated) acts.push(h("button", { type: "button", title: "Starts " + agentLabel(s.agent) + " again in the same folder, conversation kept where it can be: for a sign-in or certificate that changed, or an agent that is stuck.", onclick: () => restartAgent(s) }, s.resident ? "Restart Core" : "Restart agent"));
  if (!s.terminated) acts.push(h("button", { type: "button", onclick: () => stopDialog(s) }, s.resident ? "Stop Core" : "Stop agent"));
  if (s.archived) acts.push(h("button", { type: "button", onclick: () => act(() => api("POST", `/api/v1/sessions/${s.id}/archive`, { archived: false }), s.name + " restored") }, "Restore from archive"));
  else if (!(s.resident && !s.terminated)) acts.push(h("button", { type: "button", onclick: () => archiveAgent(s) }, s.terminated ? "Archive" : "Stop and archive"));
  if (!(s.resident && !s.terminated)) acts.push(h("button", { class: "btn-danger", type: "button", onclick: () => deleteDialog(s) }, "Delete…"));
  for (const a of acts) a.addEventListener("click", () => { $("d-more").open = false; });
  $("d-actions").replaceChildren(...acts);
  drawEditors(s);

  $("d-hist-h").textContent = s.resident ? "Crew updates" : "Hand-offs";
  const hist = $("d-hist");
  const wasBottom = hist.scrollHeight - hist.scrollTop - hist.clientHeight < 40;
  const items = timeline(s);
  $("d-hist-count").textContent = items.length ? items.length + (items.length === 1 ? " event" : " events") : "";
  hist.replaceChildren(...(items.length ? items : [h("li", { class: "meta" }, "Nothing has happened yet.")]));
  if (wasBottom) hist.scrollTop = hist.scrollHeight;

  const facts = s.resident
    ? [["Workers", workers.filter((x) => x.status !== "exited").length + " running"], ["Tokens", usageText(s.usage)]]
    : [["Agent", s.name + " (" + s.roleLabel + ")"], ["Runs on", agentLabel(s.agent) + (s.model ? " · " + s.model : "")], ["Branch", s.branch], ["Worktree", s.worktree], ["Repository", s.remoteUrl || s.repoPath], ["Tokens", usageText(s.usage)]];
  if (s.mission) facts.push(["Mission " + s.mission, usageText(missionUsage(s.mission))]);
  if (s.pr) for (const c of (s.pr.checks || []).filter((c) => c.failed)) facts.push(["Failed check", c.name]);
  $("d-facts").replaceChildren(...facts.flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, h("code", {}, v || "-"))]));

  $("d-term-label").textContent = s.name;
  $("d-term-meta").replaceChildren(h("span", { class: "dot", style: "background: var(--" + (doing(s).you ? "acct" : doing(s).ok ? "ok" : "mu") + ")" }),
    // Which coding agent runs it, and where: the branch it works on (its
    // folder is in the tooltip). Core works in no repository.
    " " + agentLabel(s.agent) + (s.model ? " · " + s.model : ""),
    s.role === "core" ? " · plans and watches the crew, edits no code"
      : s.branch ? " · on " : "", s.role !== "core" && s.branch ? h("span", { class: "mono" }, s.branch) : "");
  $("d-term-meta").title = s.role === "core" ? "Core runs in its own folder (" + (s.worktree || "") + "), not in a repository"
    : s.worktree ? "Works in its own copy of the repository: " + s.worktree : "";
  $("d-attach").hidden = s.terminated || s.activity === "exited";
  $("d-changes").hidden = s.role !== "dev" || s.terminated || !s.worktree || !(s.turns || s.signOff || s.pr || s.activity === "active");
  $("d-msg").placeholder = s.terminated ? s.name + " has stopped" : view === "chat" ? "Message " + s.name + "…" : "Type to " + s.name + ", or a / command like in Claude Code";
  $("d-msg").disabled = s.terminated;
  if (s.activity === "exited" && !s.terminated) $("d-msg").placeholder = s.name + " is closed. A message opens it again, with its conversation";

  const u = s.usage || {};
  const tok = (u.input || 0) + (u.cacheWrite || 0) + (u.cacheRead || 0) + (u.output || 0);
  const back = (s.events || []).filter((e) => (isOrbyte(e.from) && /ci|review|conflict/.test(e.kind)) || (e.kind === "message" && e.from && e.from !== "You" && e.from !== "Orbyte")).length;
  const tiles = [["Tokens", fmtTok(tok)], ["Turns", String(s.turns || 0)]];
  // Core's go in the line under its name: the conversation gets the space.
  $("d-tiles").hidden = !!s.resident;
  if (s.resident) $("d-meta").append(h("span", {}, fmtTok(tok) + " tokens"), h("span", {}, workers.filter((x) => x.status !== "exited").length + " agents running"));
  else {
    tiles.push([s.pr ? (s.pr.provider === "gitlab" ? "MR " : "PR ") + prLabel(s.pr) : "Pull request", s.pr ? (s.pr.state !== "open" ? s.pr.state : s.pr.ci === "none" ? "No CI" : "CI " + s.pr.ci) : "Not open"]);
    tiles.push(["Sent back", back + "×"]);
  }
  $("d-tiles").replaceChildren(...tiles.map(([k, v]) => h("div", { class: "stat" }, h("span", { class: "meta" }, k), h("b", {}, v))));
  if (view === "chat") renderLive();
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
    const { screen, suggested } = await api("GET", `/api/v1/sessions/${id}/screen`);
    if (id !== openId) return;
    if (screen !== lastScreen) {
      lastScreen = screen;
      const cleaned = cleanScreen(screen);
      const lines = cleaned.lines;
      // A greyed-out suggestion from Claude Code is nobody's words: not shown.
      const draft = suggested ? "" : cleaned.draft;
      const term = $("d-term");
      const atBottom = term.scrollHeight - term.scrollTop - term.clientHeight < 40;
      term.replaceChildren(...(lines.length ? lines.map((l) => h("span", { class: lineClass(l) }, l + "\n")) : [h("span", { class: "t-dim" }, "(no output yet)")]));
      if (atBottom) term.scrollTop = term.scrollHeight;
      const s = sessions.find((x) => x.id === id);
      const tail = (screen || "").replace(/\s+$/, "").split("\n").slice(-30).join("\n");
      // A question the card can show is answered there; one Orbyte could not
      // read gets the agent's screen and the keys to answer it, here.
      const unread = s && s.status === "needs_input" && !openQuestion(s) && s.activity === "blocked" && Date.now() - Date.parse(s.activityAt) > 4000;
      const menu = MENU.test(tail) && (unread || !(s && s.status === "needs_input" && (openQuestion(s) || s.activity === "blocked" || /permission|wants to use/i.test(s.attention || ""))));
      menuOpen = menu;
      const kb = $("d-keys");
      kb.hidden = true;
      if (!menu && inlineMenu && inlineMenu.id === id) hideMenu();
      if (menu) readMenu(id).then((m) => {
        if (id !== openId) return;
        if (m && m.options && m.options.length) { kb.hidden = true; showMenu(id, m); }
        else if (!inlineMenu) kb.hidden = false; // a menu Orbyte cannot read: the key buttons
      });
      if (menu) {
        const key = (k, label) => h("button", { class: "btn", type: "button", title: "Press " + k,
          onclick: async () => { try { await api("POST", `/api/v1/sessions/${id}/keys`, { key: k }); setTimeout(pollScreen, 250); } catch (e) { flash(e.message, true); } } }, label || k);
        kb.replaceChildren(...[view === "chat" ? h("pre", { class: "q-body" }, tail.split("\n").slice(-18).join("\n")) : null,
          h("span", { class: "muted" }, "Menu open: use your arrow keys, Enter, Esc or s in the prompt, or"), key("Up", "↑"), key("Down", "↓"), key("Space", "Space"), key("Enter", "Enter"), key("Escape", "Esc"),
          /session only/i.test(tail) ? key("s", "s · this session only") : null,
          ...["1", "2", "3", "4", "5"].map((n) => key(n))].filter(Boolean));
      }
      const mode = modeOf(screen, id);
      const [modeLabel, modeCls] = mode || ["", ""];
      const chip = $("d-mode");
      chip.hidden = !s || (s.agent && s.agent !== "claude") || s.terminated || !screen || !mode;
      chip.className = "mode-chip" + (modeCls ? " " + modeCls : "");
      chip.textContent = "Mode: " + modeLabel;
      const d = $("d-draft");
      d.hidden = !draft;
      if (draft) d.replaceChildren(h("span", { class: "muted" }, "Typed in " + (s ? s.name : "the agent") + "'s box, not sent yet:"), h("code", {}, draft),
        h("button", { class: "btn small primary", type: "button", onclick: () => act(async () => { await api("POST", `/api/v1/sessions/${id}/keys`, { key: "Enter" }); pollScreen(); }, "Sent") }, "Send it"));
    }
  } catch { /* the board shows connection errors */ }
  screenTimer = setTimeout(pollScreen, 1500);
}

// ----- Chat view -----
// The same Claude Code session as the terminal, read from its transcript and
// shown as messages: what was sent, Claude's replies, and each tool call.

let view = store.get("orbyte.view", "terminal") === "chat" ? "chat" : "terminal";
// The open agent's conversation as the page holds it: items by their number
// in the whole conversation, the oldest one loaded, and where the daemon's
// log is (gen, rev), so each look asks only for what changed.
let chatTimer = null, chatFastUntil = 0;
let chat = { for: null, gen: -1, rev: -1, start: 0, base: 0, items: new Map(), els: new Map(), note: "", seen: -1 };
function resetChat(id) {
  chat = { for: id, gen: -1, rev: -1, start: 0, base: 0, items: new Map(), els: new Map(), note: "", seen: -1 };
  $("d-chat").replaceChildren();
  $("d-newreply").hidden = true;
}

function setView(v) {
  view = v;
  store.set("orbyte.view", v);
  $("v-term").setAttribute("aria-pressed", String(v === "terminal"));
  $("v-chat").setAttribute("aria-pressed", String(v === "chat"));
  $("d-term").hidden = v !== "terminal";
  $("d-chat").hidden = v !== "chat";
  document.querySelector(".term-panel").classList.toggle("chat-mode", v === "chat");
  $("d-newreply").hidden = true;
  clearTimeout(chatTimer);
  if (openId) fillDrawer();
  if (v === "chat" && openId) pollChat();
}

async function pollChat() {
  clearTimeout(chatTimer);
  if (!openId || view !== "chat") return;
  const id = openId;
  if (chat.for !== id) resetChat(id);
  try {
    const q = chat.gen >= 0 ? `?gen=${chat.gen}&since=${chat.rev}` : "";
    const res = await api("GET", `/api/v1/sessions/${id}/chat${q}`);
    if (id !== openId) return;
    if (res.same) { drawPending(id); renderLive(); }
    else takeChat(res);
  } catch { /* the board shows connection errors */ }
  // Right after you send, look more often so the reply shows up quickly.
  chatTimer = setTimeout(pollChat, Date.now() < chatFastUntil ? 350 : 1500);
}

// takeChat merges a page or a delta into what the page holds, then draws.
function takeChat(res) {
  if (res.note && !(res.items || []).length) { chat.note = res.note; chat.gen = -1; renderChat(); return; }
  if (res.gen !== chat.gen && res.mode !== "page") {
    // A new conversation (after /clear), or the first look: start over.
    chat.items = new Map();
    for (const el of chat.els.values()) el.remove();
    chat.els = new Map();
  }
  if (res.mode === "tail" || (res.mode !== "page" && res.gen !== chat.gen)) chat.start = res.start;
  if (res.mode === "page") chat.start = Math.min(chat.start, res.start);
  chat.gen = res.gen; chat.rev = res.rev; chat.base = res.base; chat.note = "";
  for (const it of res.items || []) {
    const had = chat.items.get(it.n);
    if (had && had.full && it.out) it.full = had.full; // output already fetched
    chat.items.set(it.n, it);
  }
  for (const n of [...chat.items.keys()]) if (n < chat.base) chat.items.delete(n); // no longer kept
  renderChat();
}

// "Show earlier": the page before the oldest one shown, keeping your place.
async function chatEarlier(btn) {
  const id = openId, box = $("d-chat");
  btn.disabled = true;
  try {
    const res = await api("GET", `/api/v1/sessions/${id}/chat?before=${chat.start}`);
    if (id !== openId) return;
    const h0 = box.scrollHeight, t0 = box.scrollTop;
    takeChat(res);
    box.scrollTop = t0 + (box.scrollHeight - h0);
  } catch (e) { flash(e.message, true); btn.disabled = false; }
}

// Steps the agent takes between two messages (commands, edits, reads) are
// one collapsed "Worked" line, so the conversation reads as messages.
function chatUnits(items) {
  const out = [];
  items.forEach((it) => {
    const last = out[out.length - 1];
    if (it.kind === "tool") {
      if (last && last.kind === "work") { last.tools.push(it); return; }
      out.push({ kind: "work", tools: [it], n: it.n });
      return;
    }
    // A turn's steps end when the reply (or anything else) comes.
    if (last && last.kind === "work" && !last.until) last.until = it.at;
    out.push(it);
  });
  return out;
}

// unitSig is what a drawn unit depends on: when it changes, the unit is drawn
// again (cheap to work out, unlike comparing whole items).
function unitSig(u, isLast) {
  if (u.kind === "work") return "w" + u.tools.map((t) => t.n + (t.done ? "d" : "") + (t.error ? "e" : "") + (t.out ? "o" : "")).join(",") + (u.until || "") + (isLast ? "L" : "");
  return u.kind + u.n + ":" + (u.text || "").length + (u.from || "") + (u.updates ? u.updates.length : 0) + (u.images || 0);
}

// Only new or changed turns are drawn, in place, so a long conversation stays
// quick, keeps its place, and open steps stay open.
function renderChat() {
  const box = $("d-chat");
  const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 80 || !chat.els.size;
  const s = sessions.find((x) => x.id === openId);
  let headEl = $("c-head"), live = $("c-live");
  if (!headEl || !live) {
    box.replaceChildren();
    chat.els = new Map();
    headEl = h("div", { id: "c-head", class: "c-head" });
    live = h("div", { class: "c-live", id: "c-live" });
    box.append(headEl, live);
  }
  const items = [...chat.items.values()].sort((a, b) => a.n - b.n);
  settlePending(openId, items);
  const units = chatUnits(items);
  const more = chat.start > chat.base;
  headEl.replaceChildren(...[
    more ? h("button", { class: "c-more", type: "button", onclick: (e) => chatEarlier(e.currentTarget) }, "Show earlier messages") : null,
    !units.length ? h("div", { class: "c-empty" }, chat.note || "No messages yet.") : null].filter(Boolean));
  const firstDraw = chat.els.size === 0;
  const anchor = live;
  const keep = new Set();
  let prev = headEl;
  units.forEach((u, i) => {
    const key = (u.kind === "work" ? "w" : "m") + u.n, sig = unitSig(u, i === units.length - 1);
    keep.add(key);
    let el = chat.els.get(key);
    if (!el || el.dataset.sig !== sig) {
      const old = el;
      const open = new Set(old ? [...old.querySelectorAll("details[open]"), ...(old.matches("details[open]") ? [old] : [])].map((d) => d.dataset.k) : []);
      el = u.kind === "work" ? workGroup(u, s, open, i === units.length - 1) : chatItem(u, u.n, s, open);
      el.dataset.sig = sig;
      el.dataset.u = key;
      if (old) old.replaceWith(el);
      else if (!firstDraw) el.classList.add("c-in");
      chat.els.set(key, el);
    }
    if (prev.nextSibling !== el) box.insertBefore(el, prev.nextSibling === live || !prev.nextSibling ? anchor : prev.nextSibling);
    prev = el;
  });
  for (const [k, el] of chat.els) if (!keep.has(k)) { el.remove(); chat.els.delete(k); }
  // The newest reply keeps its Copy showing, as in Claude.
  const replies = box.querySelectorAll(":scope > .c-assistant");
  replies.forEach((el, i) => el.classList.toggle("c-last", i === replies.length - 1));
  drawPending(openId);
  renderLive();
  const lastN = units.length ? units[units.length - 1].n : -1;
  const replied = !firstDraw && lastN > chat.seen && units.slice(-3).some((u) => u.kind === "assistant" && u.n > chat.seen);
  chat.seen = Math.max(chat.seen, lastN);
  if (atBottom) box.scrollTo({ top: box.scrollHeight, behavior: firstDraw ? "auto" : "smooth" });
  else if (replied) $("d-newreply").hidden = false;
}

// A turn's steps as one folded row, as orchestrator.inc lays them out:
// "Worked for 2m 10s · ran 3 commands, edited 2 files". Open it for each
// step; open a step for its output, fetched only then.
function workGroup(u, s, open, isLast) {
  const k = "w" + u.n;
  const tools = u.tools;
  const running = tools.find((t) => !t.done);
  const failed = tools.filter((t) => t.error).length;
  const count = {};
  tools.forEach((t) => { const v = toolVerb(t.tool); count[v] = (count[v] || 0) + 1; });
  const parts = Object.entries(count).map(([v, n]) => v.replace("{n}", n).replace(/\{s\}/g, n === 1 ? "" : "s"));
  const from = tools[0].at ? Date.parse(tools[0].at) : 0;
  const to = u.until ? Date.parse(u.until) : tools[tools.length - 1].at ? Date.parse(tools[tools.length - 1].at) : 0;
  const took = from && to > from ? span(to - from) : "";
  const summary = running && isLast
    ? [h("span", { class: "dot pulse", style: "background: var(--acct)" }), h("b", {}, toolName(running.tool)), running.input ? h("span", { class: "mono" }, running.input) : null]
    : [h("span", { class: "dot", style: "background: var(--" + (failed ? "bad" : "ok") + ")" }), h("b", {}, took ? "Worked for " + took : "Worked"),
      h("span", { class: "c-parts" }, parts.join(", ") + (failed ? " · " + failed + " failed" : ""))];
  const d = h("details", { class: "c-work", "data-k": k },
    h("summary", {}, ...summary.filter(Boolean)),
    h("div", { class: "c-steps" }, ...tools.map((t) => {
      const tk = "t" + t.n;
      const color = !t.done ? "mu" : t.error ? "bad" : "ok";
      const out = h("pre", {}, t.full != null ? t.full : !t.done ? "Running…" : t.out ? "Loading…" : "(no output)");
      const st = h("details", { class: "c-tool" + (t.error ? " bad" : ""), "data-k": tk },
        h("summary", {}, h("span", { class: "dot", style: "background: var(--" + color + ")" }), h("b", {}, toolName(t.tool)), t.input ? h("span", { class: "mono" }, t.input) : null),
        out);
      const load = () => { if (st.open && t.out && t.full == null) toolOutput(t, out); };
      st.addEventListener("toggle", load);
      if (open.has(tk)) { st.open = true; load(); }
      return st;
    })));
  if (open.has(k)) d.open = true;
  return d;
}

// toolOutput fetches one step's output when its row is opened.
async function toolOutput(t, pre) {
  try {
    const it = await api("GET", `/api/v1/sessions/${chat.for}/chat/item?n=${t.n}`);
    t.full = it.result || "(no output)";
    const kept = chat.items.get(t.n);
    if (kept) kept.full = t.full;
  } catch (e) { t.full = null; pre.textContent = "Could not load the output: " + e.message; return; }
  pre.textContent = t.full;
}

// span: a duration in words, short ("45s", "2m 10s", "1h 5m").
function span(ms) {
  const s = Math.round(ms / 1000);
  if (s < 60) return s + "s";
  if (s < 3600) return Math.floor(s / 60) + "m" + (s % 60 ? " " + (s % 60) + "s" : "");
  return Math.floor(s / 3600) + "h " + Math.floor((s % 3600) / 60) + "m";
}

// copyText puts text on the clipboard and says whether it could. It copies
// straight from the click first: webviews such as WebKitGTK allow that, and
// not after waiting on the async clipboard (which is why copy buttons could
// fail there). With what ("Command"), it also says so in a note.
async function copyText(text, what) {
  const ok = await copyNow(text);
  if (what) flash(ok ? what + " copied" : "Could not copy: select it and press Ctrl+C", !ok);
  return ok;
}
async function copyNow(text) {
  // Copy straight from the click first (webviews such as WebKitGTK allow it
  // there, not after waiting), then the async clipboard.
  const ta = h("textarea", { style: "position: fixed; top: 0; left: 0; opacity: 0" });
  ta.value = text;
  document.body.append(ta);
  ta.focus();
  ta.select();
  let ok = false;
  try { ok = document.execCommand("copy"); } catch { /* not allowed */ }
  ta.remove();
  if (ok) return true;
  try { await navigator.clipboard.writeText(text); return true; } catch { return false; }
}

function toolVerb(t) {
  return { Bash: "ran {n} command{s}", Shell: "ran {n} command{s}", shell: "ran {n} command{s}", exec_command: "ran {n} command{s}",
    Read: "read {n} file{s}", Edit: "edited {n} file{s}", MultiEdit: "edited {n} file{s}", Write: "wrote {n} file{s}", apply_patch: "patched {n} file{s}",
    Grep: "searched {n} time{s}", Glob: "listed files {n} time{s}", WebFetch: "fetched {n} page{s}", WebSearch: "searched the web {n} time{s}",
    TodoWrite: "updated the to-do list", Task: "started {n} sub-agent{s}", Agent: "started {n} sub-agent{s}" }[t] || "used " + t + (t ? "" : "a tool");
}

// Messages you sent, until the agent's conversation shows them. They stay
// (per agent) for as long as that takes: an agent reads a message when it
// finishes its current step, which can be minutes.
const pendingBy = {};
function showPending(text) {
  if (!openId) return null;
  const p = { text: text.trim(), at: Date.now() };
  (pendingBy[openId] = pendingBy[openId] || []).push(p);
  drawPending(openId);
  const box = $("d-chat");
  if (box) box.scrollTo({ top: box.scrollHeight, behavior: "smooth" });
  $("d-newreply").hidden = true;
  return { remove() { pendingBy[openId] = (pendingBy[openId] || []).filter((x) => x !== p); drawPending(openId); } };
}

function normText(t) { return String(t || "").replace(/\[Image #\d+\]|\S*\/\.orbyte\/images\/\S+/g, " ").replace(/\s+/g, " ").trim(); }

function settlePending(id, items) {
  const list = pendingBy[id];
  if (!list || !list.length) return;
  // "Terminal" is Orbyte's guess when it has no record of who sent the words:
  // if they are the ones just sent from here, they are these.
  const seen = items.filter((it) => it.kind === "user" && ["You", "Terminal"].includes(it.from || "You"));
  const s = sessions.find((x) => x.id === id);
  const idle = s && s.status !== "working" && s.status !== "starting";
  const lastReply = Math.max(0, ...items.filter((it) => it.kind === "assistant" && it.at).map((it) => Date.parse(it.at)));
  pendingBy[id] = list.filter((p) => {
    if (idle && lastReply > p.at + 1000 && Date.now() - p.at > 8000) return false; // answered
    const want = normText(p.text).slice(0, 60);
    return !seen.some((it) => {
      const got = normText(it.text);
      const when = it.at ? Date.parse(it.at) : 0;
      if (when && when < p.at - 5000) return false; // the same words, said earlier
      return (want && got.startsWith(want)) || (!want && it.images && when >= p.at - 5000);
    });
  });
}

// drawPending shows messages you sent that the agent has not read yet in
// a tray just above the box (as Claude Code queues them), so the
// conversation itself stays in the order things happened.
function drawPending(id) {
  const tray = $("d-queue");
  if (!tray || id !== openId) return;
  const s = sessions.find((x) => x.id === id);
  const list = pendingBy[id] || [];
  tray.hidden = !list.length;
  if (!list.length) { tray.replaceChildren(); return; }
  const busy = s && (s.status === "working" || s.status === "starting");
  const name = s ? s.name : "The agent";
  const late = !busy && list.some((p) => Date.now() - p.at > 10000);
  // Queued only when the agent is busy; otherwise it is on its way, and if
  // it has not shown up after a while, say so and offer the terminal.
  tray.replaceChildren(
    h("div", { class: "q-head" }, h("b", {}, busy ? (list.length === 1 ? "Queued" : list.length + " queued") : late ? "Not read yet" : "Sending"),
      h("span", {}, busy ? name + " reads " + (list.length === 1 ? "it" : "them") + " when its current step ends"
        : late ? name + " has not shown " + (list.length === 1 ? "this" : "these") + " in its conversation yet." : "to " + name + "…"),
      late ? h("button", { class: "linkish", type: "button", onclick: () => setView("terminal") }, "Open its terminal") : null),
    ...list.map((p) => h("div", { class: "q-msg" }, h("span", { class: "q-text" }, normText(p.text) || "(picture)"))));
}

// Pictures sent with a message: thumbnails for the ones Orbyte saved.
function imagesOf(text, id, count) {
  const names = [...String(text || "").matchAll(/\/\.orbyte\/images\/([0-9]{8}-[0-9]{6}-[0-9a-f]{6}\.(?:png|jpg|gif|webp))/g)].map((m) => m[1]);
  if (!names.length && !count) return null;
  const imgs = names.map((n) => {
    const url = `/api/v1/sessions/${id}/images/${n}`;
    return h("a", { href: url, class: "c-pic", onclick: (e) => { e.preventDefault(); showPicture(url); } },
      h("img", { src: url, alt: "Picture sent to the agent", loading: "lazy" }));
  });
  if (!names.length && count) imgs.push(h("span", { class: "c-imgnote" }, count === 1 ? "1 picture" : count + " pictures"));
  return h("div", { class: "c-images" }, ...imgs);
}

function renderLive() {
  const el = $("c-live");
  const s = sessions.find((x) => x.id === openId);
  if (!el || !s) return;
  const d = doing(s);
  const busy = s.status === "working" || s.status === "starting";
  el.classList.toggle("busy", busy && !d.you);
  el.replaceChildren(...(busy || d.you ? [d.you ? h("span", { class: "dot", style: "background: var(--acct)" }) : h("span", { class: "c-spark", "aria-hidden": "true" }, "✻"),
    h("span", {}, d.you ? s.name + " is waiting on you" + (s.attention ? ": " + s.attention : "") : "Working…")] : []));
}

function chatItem(it, i, s, open) {
  const when = it.at ? h("time", {}, clock(it.at)) : null;
  if (it.kind === "assistant") {
    // As in Claude: the reply as plain text, with Copy and the time under it.
    const copy = h("button", { class: "c-copy", type: "button", title: "Copy this reply", "aria-label": "Copy this reply" }, copyIcon(), h("span", {}, "Copy"));
    copy.addEventListener("click", () => copied(copy, it.text));
    return h("div", { class: "c-msg c-assistant" }, h("div", { class: "c-body" }, md(it.text)), h("div", { class: "c-acts" }, copy, when));
  }
  if (it.kind === "user" && it.updates && it.updates.length) {
    // What Orbyte told Core about the crew: one collapsed line, not a message.
    const n = it.updates.length, k = "u" + i;
    const d = h("details", { class: "c-updates" + (it.text ? "" : " c-alone"), "data-k": k },
      h("summary", {}, h("span", { class: "dot", style: "background: var(--acct)" }),
        it.text ? n + " crew update" + (n === 1 ? "" : "s") + " went to Core with your message" : "Orbyte told Core about " + n + " crew update" + (n === 1 ? "" : "s"),
        when && !it.text ? when : null),
      h("ul", {}, it.updates.map((u) => h("li", {}, u))));
    if (open.has(k)) d.open = true;
    if (!it.text) return d;
    return h("div", { class: "c-pair" }, d, chatItem(Object.assign({}, it, { updates: null }), i, s, open));
  }
  if (it.kind === "user" && isSetup(it, s)) {
    // The instructions Orbyte starts Core with: one folded line, as Claude
    // keeps its own instructions out of the conversation.
    const k = "s" + i;
    const d = h("details", { class: "c-setup", "data-k": k },
      h("summary", {}, h("span", { class: "dot", style: "background: var(--acct)" }), "Orbyte set " + (s ? s.name : "the agent") + " up with its instructions", when),
      h("div", { class: "c-body" }, md(it.text)));
    if (open.has(k)) d.open = true;
    return d;
  }
  if (it.kind === "user") {
    const from = it.from || "You";
    const kind = from === "You" ? "" : isOrbyte(from) || /^Plan /.test(from) ? " c-from-orbyte" : " c-from-agent";
    // Messages from agents or Orbyte are not yours: say who sent them.
    const label = it.task ? "Task · from " + from : from === "You" ? "You" : from === "Terminal" ? "Typed in the terminal" : from + " → " + (s ? s.name : "this agent");
    const body = normText(it.text) ? h("div", { class: "c-body" }, md(it.text.replace(/\S*\/\.orbyte\/images\/\S+/g, "").trim())) : null;
    // Your own messages are bubbles with no name, as in Claude; the time
    // shows when you point at one. Anyone else's say who sent them.
    const head = from === "You" && !it.task ? null : h("div", { class: "c-who" }, label, when);
    const el = h("div", { class: "c-msg c-user" + kind + (from === "Terminal" ? " c-from-agent" : "") + (it.task ? " c-task" : ""), title: from === "You" && it.at ? clock(it.at) : null }, head, body, imagesOf(it.text, openId, it.images));
    // A task starts folded to a few lines, whatever its length: it is the
    // brief, not the conversation.
    if (it.task && (it.text.split("\n").length > 3 || it.text.length > 240)) {
      const t = h("button", { class: "linkish c-toggle", type: "button" }, "Show the whole task");
      t.addEventListener("click", () => { const o = el.classList.toggle("open"); t.textContent = o ? "Show less" : "Show the whole task"; });
      el.append(t);
    }
    return el;
  }
  if (it.kind === "tool") {
    const k = String(i) + it.tool;
    const color = !it.done ? "mu" : it.error ? "bad" : "ok";
    const d = h("details", { class: "c-tool" + (it.error ? " bad" : ""), "data-k": k },
      h("summary", {}, h("span", { class: "dot", style: "background: var(--" + color + ")" }), h("b", {}, toolName(it.tool)), it.input ? h("span", { class: "mono" }, it.input) : null),
      it.result ? h("pre", {}, it.result) : h("pre", {}, it.done ? "(no output)" : "Running…"));
    if (open.has(k)) d.open = true;
    return d;
  }
  return h("div", { class: "c-note" + (it.error ? " bad" : "") }, it.text);
}

// isSetup: the role instructions Orbyte gives Core when it starts it.
function isSetup(it, s) {
  return /Reply "Ready\." now and wait for the user's first instruction\.\s*$/.test(it.text || "");
}

function toolName(t) {
  return { Bash: "Ran", Read: "Read", Edit: "Edited", MultiEdit: "Edited", Write: "Wrote", Grep: "Searched", Glob: "Listed",
    WebFetch: "Fetched", WebSearch: "Searched the web", TodoWrite: "Updated the to-do list", Task: "Started a sub-agent", Agent: "Started a sub-agent", Shell: "Shell" }[t] || t;
}

// codeBlock is a fenced block as Claude shows one: its language on a bar
// with a Copy button, the code below.
function codeBlock(text, lang) {
  const copy = h("button", { class: "c-codecopy", type: "button", title: "Copy code", "aria-label": "Copy code" }, copyIcon(), h("span", {}, "Copy"));
  copy.addEventListener("click", () => copied(copy, text));
  return h("div", { class: "c-code" }, h("div", { class: "c-codebar" }, h("span", {}, lang || "text"), copy), h("pre", {}, h("code", {}, text)));
}

function copyIcon() {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 16 16"); svg.setAttribute("width", "14"); svg.setAttribute("height", "14"); svg.setAttribute("aria-hidden", "true");
  svg.setAttribute("fill", "none"); svg.setAttribute("stroke", "currentColor"); svg.setAttribute("stroke-width", "1.4");
  const r = document.createElementNS("http://www.w3.org/2000/svg", "rect");
  r.setAttribute("x", "5.5"); r.setAttribute("y", "5.5"); r.setAttribute("width", "8"); r.setAttribute("height", "8"); r.setAttribute("rx", "1.5");
  const p = document.createElementNS("http://www.w3.org/2000/svg", "path");
  p.setAttribute("d", "M3.5 10.5h-.5a1 1 0 0 1-1-1v-6.5a1 1 0 0 1 1-1h6.5a1 1 0 0 1 1 1v.5");
  svg.append(r, p);
  return svg;
}

// copied copies text from a copy button's click and says so on the button.
async function copied(btn, text) {
  const label = btn.querySelector("span") || btn;
  const ok = await copyText(text);
  label.textContent = ok ? "Copied" : "Could not copy";
  btn.classList.toggle("done", ok);
  setTimeout(() => { label.textContent = "Copy"; btn.classList.remove("done"); }, 1600);
}

// A small, safe Markdown subset (built as DOM, never as HTML): paragraphs,
// headings, lists, tables, fenced code, `code`, **bold** and links.
function md(text) {
  const out = [];
  const lines = String(text || "").replace(/\r/g, "").split("\n");
  let para = [], list = null;
  const flushPara = () => { if (para.length) { out.push(h("p", {}, ...inline(para.join("\n")))); para = []; } };
  const flushList = () => { if (list) { out.push(list); list = null; } };
  for (let i = 0; i < lines.length; i++) {
    const l = lines[i];
    const fence = l.match(/^\s*```\s*([\w+#.-]*)/);
    if (fence) {
      flushPara(); flushList();
      const code = [];
      for (i++; i < lines.length && !/^\s*```/.test(lines[i]); i++) code.push(lines[i]);
      out.push(codeBlock(code.join("\n"), fence[1]));
      continue;
    }
    // A table: a | row, then a |---| row.
    if (/^\s*\|.*\|\s*$/.test(l) && i + 1 < lines.length && /^\s*\|?\s*:?-{2,}/.test(lines[i + 1])) {
      flushPara(); flushList();
      const cells = (row) => row.trim().replace(/^\|/, "").replace(/\|$/, "").split("|").map((c) => c.trim());
      const head = cells(l);
      const rows = [];
      for (i += 2; i < lines.length && /^\s*\|/.test(lines[i]); i++) rows.push(cells(lines[i]));
      i--;
      out.push(h("div", { class: "md-table" }, h("table", {},
        h("thead", {}, h("tr", {}, head.map((c) => h("th", {}, ...inline(c))))),
        h("tbody", {}, rows.map((r) => h("tr", {}, head.map((_, j) => h("td", {}, ...inline(r[j] || "")))))))));
      continue;
    }
    const head = l.match(/^#{1,6}\s+(.*)$/);
    const bullet = l.match(/^\s*[-*•]\s+(.*)$/);
    const num = l.match(/^\s*\d+[.)]\s+(.*)$/);
    if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(l)) { flushPara(); flushList(); out.push(h("hr", {})); }
    else if (head) { flushPara(); flushList(); out.push(h("h4", {}, ...inline(head[1]))); }
    else if (bullet || num) {
      flushPara();
      const tag = bullet ? "ul" : "ol";
      if (!list || list.tagName.toLowerCase() !== tag) { flushList(); list = h(tag, {}); }
      list.append(h("li", {}, ...inline((bullet || num)[1])));
    } else if (!l.trim()) { flushPara(); flushList(); }
    else { flushList(); para.push(l); }
  }
  flushPara(); flushList();
  return out;
}

function bareURL(u) {
  for (;;) {
    const c = u[u.length - 1];
    const open = { ")": "(", "]": "[", "}": "{" }[c];
    if (/[.,;:!?*…]/.test(c) || (open && u.split(open).length < u.split(c).length)) u = u.slice(0, -1);
    else return u;
  }
}

function inline(t) {
  const parts = [];
  const re = /`([^`]+)`|\*\*([^*]+)\*\*|\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)|(https?:\/\/[^\s<>"'`|]+)/g;
  const link = (href, text) => h("a", { href, target: "_blank", rel: "noopener" }, text);
  let last = 0, m;
  while ((m = re.exec(t))) {
    if (m.index > last) parts.push(t.slice(last, m.index));
    if (m[5] !== undefined) {
      // A bare address: the punctuation after it is the sentence's.
      const u = bareURL(m[5]);
      parts.push(link(u, u));
      last = re.lastIndex = m.index + u.length;
      continue;
    }
    parts.push(m[1] !== undefined ? (/^https?:\/\/[^\s<>"']+$/.test(m[1]) ? h("code", {}, link(m[1], m[1])) : h("code", {}, m[1]))
      : m[2] !== undefined ? h("b", {}, ...inline(m[2]))
      : link(m[4], m[3]));
    last = re.lastIndex;
  }
  if (last < t.length) parts.push(t.slice(last));
  return parts;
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
  $("m-body").replaceChildren(...[].concat(body).filter((x) => x != null));
  $("m-ok").textContent = okText;
  $("m-ok").hidden = !onSubmit;
  $("m-ok").disabled = false;
  $("m-err").textContent = "";
  modalSubmit = onSubmit;
  modalOnClose = null;
  $("modal").hidden = false;
  const first = $("m-body").querySelector("input, textarea, select, button");
  if (first) first.focus();
}
// modalOnClose runs once when the dialog is closed without its OK button
// (Close, Esc, a click outside): a command menu presses Esc in the agent.
let modalOnClose = null;
function closeModal() {
  $("modal").hidden = true; $("modal").classList.remove("wide", "cmd-menu", "review"); modalSubmit = null;
  $("m-cancel").textContent = "Close";
  const f = modalOnClose; modalOnClose = null;
  if (f) f();
}

function field(id, label, input, hint) {
  return h("div", { class: "field" }, h("label", { for: id }, label), input, hint ? h("small", {}, hint) : null);
}

function spawnDialog(issueKey) {
  const task = h("textarea", { id: "f-task", placeholder: issueKey ? "Optional extra instructions" : "What should the agent do?" });
  const role = h("select", { id: "f-role" }, h("option", { value: "dev" }, "Dev"), h("option", { value: "qa" }, "QA"), h("option", { value: "review" }, "Review"));
  const name = h("input", { id: "f-name", placeholder: "Default: next free name for the role" });
  const issue = h("input", { id: "f-issue", value: issueKey || "", placeholder: info.jira ? "PAY-142 (optional)" : "Jira not configured" , disabled: !info.jira });
  const repo = repoPicker("f-repo", issue);
  modal(issueKey ? "Start an agent on " + issueKey : "Start an agent", [
    field("f-repo", "Repository", repo.el),
    field("f-task", issueKey ? "Extra instructions" : "Task", task),
    field("f-role", "Role", role), field("f-name", "Name", name), field("f-issue", "Jira ticket", issue),
  ], "Start", async () => {
    const body = { repo: repo.value(), prompt: task.value.trim(), role: role.value, name: name.value.trim(), issue: issue.value.trim(), force: repo.force() };
    if (!body.repo) throw new Error("Choose the repository.");
    if (!body.prompt && !body.issue) throw new Error("Describe the task or enter a Jira ticket.");
    let s;
    try { s = await api("POST", "/api/v1/sessions", body); } catch (err) { throw repo.mismatch(err); }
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

// Import from Jira: the tickets your JQL picks (Settings › Jira), or any
// ticket you search for by key or words.
async function jiraDialog(query) {
  const q = h("input", { id: "j-q", value: query || "", placeholder: "Ticket key (PAY-142) or words to search", autocomplete: "off", spellcheck: "false" });
  // The dialog is already a form, so this search is a row, not a nested form.
  const go = h("button", { class: "btn", type: "button", onclick: () => jiraDialog(q.value.trim()) }, "Search");
  q.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); jiraDialog(q.value.trim()); } });
  const form = h("div", { class: "row" }, q, go);
  q.style.flex = "1";
  const text = (query || "").trim();
  let jql = "";
  if (/^[A-Za-z][A-Za-z0-9]+-\d+$/.test(text)) jql = "key = " + text.toUpperCase();
  else if (text) jql = 'text ~ "' + text.replace(/["\\]/g, " ") + '" ORDER BY updated DESC';
  modal("Import from Jira", [form, h("p", { class: "meta" }, "Loading…")], "", null);
  q.focus();
  try {
    const res = await api("GET", "/api/v1/jira/issues" + (jql ? "?jql=" + encodeURIComponent(jql) : ""));
    const issues = res.issues || [];
    const list = issues.length
      ? h("ul", { class: "issues" }, issues.map((i) => h("li", {},
          h("div", {}, h("span", { class: "key" }, i.key + " · " + (i.type || "") + " · " + (i.status || "")), h("span", {}, i.summary)),
          h("button", { class: "btn", type: "button", onclick: () => planStartDialog(i.key) }, "Plan with Core"),
          h("button", { class: "btn", type: "button", onclick: () => spawnDialog(i.key) }, "Start agent"))))
      : h("p", { class: "meta" }, text
          ? "No ticket matches \u201c" + text + "\u201d."
          : "No tickets match your Jira search. By default Orbyte lists open tickets labelled \u201corbyte\u201d: add that label in Jira, change Which tickets in Settings, or search above for any ticket.");
    $("m-body").replaceChildren(form, h("p", { class: "meta mono" }, res.jql), list);
    q.focus();
  } catch (e) {
    $("m-body").replaceChildren(form, h("p", { class: "m-err" }, e.message));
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
  if (!$("modal").hidden) closeModal(); else if (document.querySelector("details.menu[open]")) document.querySelectorAll("details.menu[open]").forEach((m) => { m.open = false; }); else if (openId) closeDrawer(); else if (!$("settings").hidden && e.target.tagName !== "INPUT" && e.target.tagName !== "SELECT") closeSettings();
  else if (!$("prs").hidden && e.target.tagName !== "SELECT") { showPage("board"); render(); }
  else if (!$("usage").hidden) { showPage("board"); render(); }
});
$("new-btn").addEventListener("click", () => spawnDialog());
$("add-agent").addEventListener("click", () => spawnDialog());
$("jira-btn").addEventListener("click", () => jiraDialog());
$("plan-btn").addEventListener("click", () => planStartDialog());
async function startCore() {
  try {
    const core = await api("POST", "/api/v1/core", {});
    if (!sessions.find((s) => s.id === core.id)) sessions.push(core);
    openDrawer(core.id);
  } catch (e) { flash(e.message, true); }
}

// ----- settings -----

const MODEL_CHOICES = [["", "Default"], ["opus", "Opus"], ["sonnet", "Sonnet"], ["haiku", "Haiku"], ["fable", "Fable"]];
const ROLE_NAMES = [["", "Every agent"], ["dev", "Dev agents"], ["qa", "QA agents"], ["review", "Review agents"], ["core", "Core"]];
let settingsData = null;

function showPage(which) {
  $("main").hidden = which !== "board";
  $("drawer").hidden = which !== "mission";
  $("settings").hidden = which !== "settings";
  document.body.classList.toggle("in-settings", which === "settings");
  $("prs").hidden = which !== "prs";
  $("usage").hidden = which !== "usage";
  $("nav-usage").classList.toggle("on", which === "usage");
  $("settings-btn").classList.toggle("on", which === "settings");
  $("nav-prs").classList.toggle("on", which === "prs");
  if (which !== "prs") clearTimeout(prsTimer);
  const core = sessions.find((x) => x.resident && !x.terminated);
  $("nav-missions").classList.toggle("on", which === "board" || (which === "mission" && !(core && openId === core.id)));
  window.scrollTo(0, 0);
}

let settingsPage = store.get("orbyte.settingsPage", "general");
let settingsQuery = "";
async function openSettings(page) {
  if (typeof page === "string") settingsPage = page;
  if (openId) { openId = null; clearTimeout(screenTimer); clearTimeout(chatTimer); }
  showPage("settings");
  $("settings").replaceChildren(h("div", { class: "set-wrap" }, h("p", { class: "meta" }, "Loading settings…")));
  try {
    settingsData = await api("GET", "/api/v1/settings");
    try { phoneData = await api("GET", "/api/v1/phone"); } catch { phoneData = null; }
    try { updData = await api("GET", "/api/v1/update"); } catch { /* older daemon */ }
    renderSettings();
    // Look for a release now if the last look is old, without holding up the page.
    if (updData && updData.check) refreshUpdate("stale");
    refreshClaudeCode(false);
  } catch (e) {
    $("settings").replaceChildren(h("div", { class: "set-wrap" }, h("h1", {}, "Settings"), h("p", { class: "bad-tx" }, e.message)));
  }
}

function closeSettings() { showPage("board"); render(); }

// ---- Pull requests: every PR/MR the crew opened, grouped by what it needs.
let prsTimer = null, prsData = null, prsFilter = { repo: "", state: "open" };
const PR_STAGES = [["ready", "Ready to merge"], ["fixing", "Needs fixing"], ["progress", "In review"], ["merged", "Merged"], ["closed", "Closed"]];
function prStage(p) {
  if (p.state === "merged" || p.state === "closed") return p.state;
  if (p.conflict || p.ci === "failing") return "fixing";
  if (p.draft || p.ci === "pending") return "progress";
  return "ready";
}
async function openPRs() {
  if (openId) { openId = null; clearTimeout(screenTimer); clearTimeout(chatTimer); }
  showPage("prs");
  if (!prsData) $("prs").replaceChildren(h("div", { class: "set-wrap" }, h("p", { class: "meta" }, "Loading pull requests…")));
  await loadPRs();
}
async function loadPRs() {
  clearTimeout(prsTimer);
  try { prsData = (await api("GET", "/api/v1/prs")).prs || []; } catch (e) { if (!prsData) $("prs").replaceChildren(h("div", { class: "set-wrap" }, h("h1", {}, "Pull requests"), h("p", { class: "bad-tx" }, e.message))); }
  updatePRCount();
  if (!$("prs").hidden && prsData) renderPRs();
  if (!$("prs").hidden) prsTimer = setTimeout(loadPRs, 5000);
}
function updatePRCount() {
  const n = (prsData || []).filter((p) => prStage(p) === "ready").length;
  $("nav-prs-n").textContent = n ? String(n) : "";
}
function renderPRs() {
  const all = prsData || [];
  const repos = [...new Set(all.map((p) => p.repo))].sort();
  if (prsFilter.repo && !repos.includes(prsFilter.repo)) prsFilter.repo = "";
  const shown = all.filter((p) => (!prsFilter.repo || p.repo === prsFilter.repo) &&
    (prsFilter.state === "all" || (prsFilter.state === "open" ? p.state === "open" : p.state === "merged")));
  const seg = (val, label) => h("button", { type: "button", class: "seg", "aria-pressed": String(prsFilter.state === val),
    onclick: () => { prsFilter.state = val; renderPRs(); } }, label);
  const repoSel = h("select", { class: "pr-repo", "aria-label": "Project",
    onchange: (e) => { prsFilter.repo = e.target.value; renderPRs(); } },
    h("option", { value: "" }, "All projects"), ...repos.map((r) => h("option", { value: r, selected: r === prsFilter.repo }, r)));
  const ciLabel = { passing: "CI passed", failing: "CI failing", pending: "CI running", none: "No pipeline", "": "No pipeline" };
  const card = (p) => {
    const kind = p.provider === "gitlab" ? "MR" : "PR", ref = (p.provider === "gitlab" ? "!" : "#") + p.number;
    const st = prStage(p);
    const tags = [
      p.state === "open" ? h("span", { class: "pr-tag ci-" + (p.ci || "none") }, ciLabel[p.ci || ""] || p.ci) : null,
      p.draft ? h("span", { class: "pr-tag" }, "Draft") : null,
      p.conflict ? h("span", { class: "pr-tag ci-failing" }, "Conflicts") : null];
    return h("li", { class: "pr-card st-" + st },
      h("div", { class: "pr-main" },
        h("a", { class: "pr-title", href: p.url, target: "_blank", rel: "noopener" }, p.title || "(untitled)"),
        h("div", { class: "meta pr-meta" },
          h("span", { class: "mono" }, kind + " " + ref), h("span", {}, p.repo),
          p.branch ? h("span", { class: "mono pr-branch", title: p.branch }, p.branch) : null,
          h("span", {}, "by " + p.agent), p.at ? h("span", {}, ago(p.at)) : null)),
      h("div", { class: "pr-side" }, ...tags,
        p.live ? h("button", { class: "btn small", type: "button", onclick: () => openDrawer(p.agentId) }, "Open agent") : null,
        h("a", { class: "btn small" + (st === "ready" ? " btn-p" : ""), href: p.url, target: "_blank", rel: "noopener" }, st === "ready" ? "Merge on " + (p.provider === "gitlab" ? "GitLab" : "GitHub") : "View " + kind)));
  };
  const groups = PR_STAGES.map(([k, title]) => {
    const items = shown.filter((p) => prStage(p) === k);
    if (!items.length) return null;
    return h("section", { class: "pr-group" },
      h("h2", { class: "pr-h" }, title, h("span", { class: "count" }, String(items.length))),
      h("ul", { class: "pr-list" }, ...items.map(card)));
  }).filter(Boolean);
  const empty = h("div", { class: "pr-empty" },
    h("p", {}, all.length ? "Nothing matches these filters." : "No pull or merge requests yet."),
    h("p", { class: "meta" }, all.length ? "" : "When a Dev agent finishes and you sign off its work, it opens one here."));
  $("prs").replaceChildren(h("div", { class: "set-wrap pr-wrap" },
    h("nav", { class: "crumbs", "aria-label": "Breadcrumb" }, h("button", { class: "crumb-link", type: "button", onclick: () => { showPage("board"); render(); } }, "Missions"), h("span", { "aria-hidden": "true" }, "/"), h("span", { "aria-current": "page" }, "Pull requests")),
    h("div", { class: "pr-top" }, h("h1", {}, "Pull requests"),
      h("div", { class: "pr-filters" }, repos.length > 1 ? repoSel : null,
        h("div", { class: "seg-group", role: "group", "aria-label": "Show" }, seg("open", "Open"), seg("merged", "Merged"), seg("all", "All")))),
    ...(groups.length ? groups : [empty])));
}

let phoneData = null;

// The Phone section: turn the phone app on, pair a phone by QR code, and
// manage paired phones. Changes apply at once; no restart.
let pairAfterRender = false;

// ---- Usage: tokens and what they would cost at API prices, by day, project,
// agent, model and role.
let usageDays = 30;
async function openUsage() {
  if (openId) { openId = null; clearTimeout(screenTimer); clearTimeout(chatTimer); }
  showPage("usage");
  $("usage").replaceChildren(h("div", { class: "set-wrap" }, h("p", { class: "meta" }, "Adding up usage…")));
  let r;
  try { r = await api("GET", "/api/v1/usage?days=" + usageDays); }
  catch (e) { $("usage").replaceChildren(h("div", { class: "set-wrap" }, h("h1", {}, "Usage"), h("p", { class: "bad-tx" }, e.message))); return; }
  const seg = (d) => h("button", { type: "button", class: "seg", "aria-pressed": String(usageDays === d), onclick: () => { usageDays = d; openUsage(); } }, d + " days");
  const tile = (label, value, sub) => h("div", { class: "u-tile" }, h("span", { class: "meta" }, label), h("strong", {}, value), sub ? h("span", { class: "meta" }, sub) : null);
  const byCost = r.costUsd > 0;
  const max = Math.max(...r.byDay.map((d) => byCost ? d.costUsd : d.tokens), 0) || 1;
  const chart = h("div", { class: "u-chart", role: "img", "aria-label": "Spend per day" },
    ...r.byDay.map((d) => {
      const v = byCost ? d.costUsd : d.tokens;
      return h("div", { class: "u-col", title: d.label + ": " + (byCost ? fmtUSD(d.costUsd) + " · " : "") + fmtTok(d.tokens) + " tokens" },
        h("div", { class: "u-bar" + (v ? "" : " zero"), style: "height:" + Math.max(v / max * 100, v ? 3 : 1) + "%" }));
    }));
  const axis = h("div", { class: "u-axis meta" }, h("span", {}, r.byDay[0] ? r.byDay[0].label : ""), h("span", {}, r.byDay.length ? r.byDay[r.byDay.length - 1].label : ""));
  const table = (title, rows, cols) => rows.length ? h("section", { class: "set-sec u-sec" },
    h("header", {}, h("h2", {}, title)),
    h("table", { class: "u-table" },
      h("thead", {}, h("tr", {}, ...cols.map((c) => h("th", { class: c.num ? "num" : "" }, c.label)))),
      h("tbody", {}, ...rows.slice(0, 15).map((g) => h("tr", {}, ...cols.map((c) => h("td", { class: c.num ? "num" : "" }, c.get(g)))))))) : null;
  const share = (g) => {
    const tot = byCost ? r.costUsd : r.tokens, v = byCost ? g.costUsd : g.tokens;
    const pct = tot ? Math.round(v / tot * 100) : 0;
    return h("span", { class: "u-share" }, h("i", { style: "width:" + pct + "%" }), h("b", {}, pct + "%"));
  };
  const costCol = { label: "Cost", num: true, get: (g) => fmtUSD(g.costUsd) };
  const tokCol = { label: "Tokens", num: true, get: (g) => fmtTok(g.tokens) };
  const shareCol = { label: "Share", get: share };
  $("usage").replaceChildren(h("div", { class: "set-wrap u-wrap" },
    h("nav", { class: "crumbs", "aria-label": "Breadcrumb" }, h("button", { class: "crumb-link", type: "button", onclick: () => { showPage("board"); render(); } }, "Missions"), h("span", { "aria-hidden": "true" }, "/"), h("span", { "aria-current": "page" }, "Usage")),
    h("div", { class: "pr-top" }, h("h1", {}, "Usage"),
      h("div", { class: "seg-group", role: "group", "aria-label": "Period" }, seg(7), seg(30), seg(90))),
    h("p", { class: "meta u-note" }, "Cost is what the same tokens would cost at Anthropic's API prices. On a Claude subscription you pay your plan instead, so read it as how much work the crew did."
      + (r.unpriced ? " " + r.unpriced + " messages came from models without a known price and count as $0." : "") + (r.estimated ? " Some older work kept only its token counts, so its cost is an estimate." : "")),
    h("div", { class: "u-tiles" },
      tile("Cost at API prices", fmtUSD(r.costUsd), r.from + " to " + r.to),
      tile("Tokens", fmtTok(r.tokens)),
      tile("Messages", r.messages.toLocaleString()),
      tile("Agents", String(r.agents), r.byMission.length ? plural(r.byMission.length, "mission") : null)),
    h("section", { class: "set-sec u-sec" }, h("header", {}, h("h2", {}, byCost ? "Cost per day" : "Tokens per day")), h("div", { class: "u-chart-wrap" }, chart, axis)),
    h("div", { class: "u-tables" },
    table("By project", r.byProject, [{ label: "Project", get: (g) => g.label }, shareCol, tokCol, costCol]),
    table("By mission", r.byMission, [{ label: "Mission", get: (g) => h("span", { class: "mono" }, g.label) }, { label: "Project", get: (g) => g.project || "" }, shareCol, tokCol, costCol]),
    table("By agent", r.byAgent, [{ label: "Agent", get: (g) => g.label }, { label: "Role", get: (g) => g.role }, { label: "Mission", get: (g) => g.mission ? h("span", { class: "mono" }, g.mission) : "" }, tokCol, costCol]),
    table("By model", r.byModel, [{ label: "Model", get: (g) => h("span", { class: "mono" }, g.label) }, shareCol, tokCol, costCol]),
    table("By role", r.byRole, [{ label: "Role", get: (g) => g.label }, shareCol, tokCol, costCol])),
    r.messages ? null : h("p", { class: "meta" }, "No usage in this period yet. It appears here as agents finish their turns.")));
}

// ---- Updates: check GitHub releases, install and restart from inside the app.
let updData = null, updTimer = null;
function updLabel(u) { return "Orbyte " + u.latest; }
const UPD_BUSY = ["downloading", "verifying", "installing", "restarting"];
function updBusy(u) { return !!u && UPD_BUSY.includes(u.state); }
function mb(n) { return (n / 1048576).toFixed(n < 10485760 ? 1 : 0) + " MB"; }
// updProgress: the steps of an update and a bar, for Settings. Downloading shows how much has arrived; the other steps run on.
function updProgress(u) {
  const steps = [["downloading", "Download"], ["installing", "Install"], ["restarting", "Restart"]];
  const at = u.state === "verifying" ? 0 : steps.findIndex(([k]) => k === u.state);
  const pct = u.state === "downloading" && u.total > 0 ? Math.min(100, Math.round(u.done * 100 / u.total)) : -1;
  let detail = u.message || "";
  if (u.state === "downloading") detail = u.total > 0 ? mb(u.done) + " of " + mb(u.total) + " · " + pct + "%" : u.done > 0 ? mb(u.done) + " downloaded" : "Starting the download…";
  const bar = h("div", { class: "pbar" + (pct < 0 ? " pbar-run" : ""), role: "progressbar", "aria-label": u.message || "Updating",
    "aria-valuemin": "0", "aria-valuemax": "100" }, h("i", {}));
  if (pct >= 0) { bar.firstChild.style.width = pct + "%"; bar.setAttribute("aria-valuenow", String(pct)); }
  const stepsEl = h("ol", { class: "upd-steps" }, ...steps.map(([, label], i) =>
      h("li", { class: i < at ? "done" : i === at ? "now" : "" }, h("span", { class: "sdot", "aria-hidden": "true" }, i < at ? "✓" : String(i + 1)), label)));
  return h("div", { class: "upd-prog", "data-key": updKey(u, pct) },
    stepsEl,
    bar,
    h("span", { class: "meta upd-detail" }, detail));
}
// updKey is what changes the progress's shape: the step, and whether the
// download's size is known. Within one key only the bar and text move.
function updKey(u, pct) { return u.state + (pct >= 0 ? ":sized" : ":run"); }

// patchProgress moves an existing progress in place (bar width, text), so
// polling doesn't rebuild it: a rebuilt bar starts again from zero and its
// running animation restarts, which flickers. False when it must be rebuilt.
function patchProgress(prog, u) {
  if (!prog) return false;
  const pct = u.state === "downloading" && u.total > 0 ? Math.min(100, Math.round(u.done * 100 / u.total)) : -1;
  if (prog.dataset.key !== updKey(u, pct)) return false;
  const fresh = updProgress(u);
  const bar = prog.querySelector(".pbar > i");
  if (pct >= 0 && bar) { bar.style.width = pct + "%"; prog.querySelector(".pbar").setAttribute("aria-valuenow", String(pct)); }
  prog.querySelector(".upd-detail").textContent = fresh.querySelector(".upd-detail").textContent;
  return true;
}

// updatePill draws the bar at the foot of the sidebar: an update to get, the
// download as a ring that fills, then the restart.
const UB_ICON = { get: "M18 11v13M12.5 18.5 18 24l5.5-5.5", restart: "M24.5 18a6.5 6.5 0 1 1-2-4.7M24.5 10.5v4h-4", bad: "M18 11.5v8M18 24v.2" };
function updatePill() {
  const u = updData, bar = $("upd-bar");
  const st = u && u.state;
  bar.hidden = !(u && (updBusy(u) || u.available));
  if (bar.hidden) return;
  let title, sub = u.latest || "", icon = "get", ring = 0, spin = false;
  if (st === "downloading") {
    title = "Downloading update";
    spin = !(u.total > 0);
    ring = spin ? 25 : Math.min(100, Math.round(u.done * 100 / u.total));
    sub = spin ? "Starting…" : mb(u.done) + " of " + mb(u.total);
  } else if (st === "verifying") { title = "Checking the download"; ring = 100; sub = ""; }
  else if (st === "installing" || st === "restarting") {
    title = st === "installing" ? "Installing update" : u.slow ? "Still restarting" : "Restarting Orbyte";
    // The password request of a .deb install must be seen.
    sub = u.slow ? "Taking longer than usual. Click to reload." : /password/i.test(u.message || "") ? u.message : "";
    icon = "restart"; ring = 25; spin = true;
  } else if (st === "failed") { title = "Update failed"; sub = "Click to see why"; icon = "bad"; ring = 0; }
  else if (u.ready) { title = "Restart to update"; icon = "restart"; ring = 100; }
  else title = "Update available";
  bar.className = "upd-bar" + (spin ? " spin" : "") + (st === "failed" ? " bad" : "") + (u.ready && !updBusy(u) ? " ready" : "");
  $("ub-title").textContent = title;
  $("ub-sub").textContent = sub;
  $("ub-sub").hidden = !sub;
  $("ub-fill").setAttribute("stroke-dasharray", ring + " 100");
  $("ub-ico").setAttribute("d", UB_ICON[icon]);
  bar.title = u.message || "Orbyte " + u.latest;
}
$("upd-bar").addEventListener("click", () => {
  const u = updData;
  if (!u) return;
  if (u.slow) { location.reload(); return; }
  if (updBusy(u)) return;
  if (u.state === "failed" || !u.canInstall) { openSettings("updates"); return; }
  if (u.ready) restartDialog(); else downloadUpdate();
});

// whatsNew: release notes open with "What's new"; the install steps after it
// are for people downloading by hand, so they are left out here.
function whatsNew(u) { return (u.notes || "").split(/^##\s+Install\b/m)[0].replace(/^##\s+What's new\s*$/m, "").trim(); }

// restartDialog shows what the downloaded version brings and asks to
// restart into it.
function restartDialog() {
  const u = updData;
  if (!u || !u.ready || updBusy(u)) return;
  const news = whatsNew(u);
  const how = u.method === "deb" ? "Installing asks for your password. " : "";
  modal("Restart to update", [
    h("p", { class: "meta ru-ver" }, "Orbyte " + u.latest + " · you have " + u.current),
    h("div", { class: "ru-notes" }, h("h3", { class: "so-h" }, "What's new"),
      news ? md(news) : h("p", { class: "meta" }, "This release has no notes here. ", u.url ? h("a", { href: u.url, target: "_blank", rel: "noopener" }, "See it on GitHub") : null)),
    h("p", { class: "meta" }, how + "Orbyte closes for a few seconds and comes back. Running agents keep working."),
  ], "Restart & install", async () => { await installUpdate(); });
  $("m-cancel").textContent = "Later";
  $("m-ok").focus();
}

async function downloadUpdate() {
  const from = updData && updData.current;
  try { updData = await api("POST", "/api/v1/update/download", {}); } catch (e) { flash(e.message, true); return; }
  askRestart = true;
  updatePill();
  redrawUpdRow();
  watchUpdate(from);
}
// You asked for the download here: the restart is offered when it is done,
// unless you are busy typing or in another dialog (the bar keeps it).
let askRestart = false;
function offerRestart() {
  if (!askRestart || !updData || !updData.ready) return;
  askRestart = false;
  const el = document.activeElement;
  if (!$("modal").hidden || document.hidden || (el && /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName))) return;
  restartDialog();
}

// ---- Open an agent's folder in an app (Files, Terminal, VS Code, IntelliJ…).
let editorList = null;
function lastEditor() { try { return localStorage.getItem("orbyte.editor") || ""; } catch { return ""; } }
async function loadEditors() {
  try { editorList = await api("GET", "/api/v1/editors"); } catch { editorList = []; }
}
// Generic icons (no product logos): a folder, a terminal, and a code mark
// tinted per editor.
const EDITOR_ICON = {
  files: [["path", { d: "M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" }]],
  terminal: [["rect", { x: 3, y: 4, width: 18, height: 16, rx: 2 }], ["path", { d: "m7 9 3 3-3 3M13 15h4" }]],
  copy: [["rect", { x: 8, y: 8, width: 12, height: 12, rx: 2 }], ["path", { d: "M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2" }]],
  code: [["path", { d: "m8 8-4 4 4 4M16 8l4 4-4 4M13.5 6l-3 12" }]],
  picture: [["rect", { x: 3, y: 3, width: 18, height: 18, rx: 2 }], ["circle", { cx: 9, cy: 9, r: 2 }], ["path", { d: "m21 15-5-5L5 21" }]],
};
const EDITOR_TINT = { vscode: "#3b8eea", cursor: "#9aa0a6", intellij: "#e5487b", antigravity: "#7c6cf0", windsurf: "#22b3a6", zed: "#f0a830", files: "#5b9bd5", terminal: "#8a8f98" };
// strokeIcon builds a line icon from [tag, attributes] shapes, with DOM calls only.
function strokeIcon(shapes, size) {
  const NS = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(NS, "svg");
  for (const [k, v] of Object.entries({ width: size, height: size, viewBox: "0 0 24 24", fill: "none", stroke: "currentColor",
    "stroke-width": 2, "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true" })) svg.setAttribute(k, v);
  for (const [tag, attrs] of shapes) {
    const el = document.createElementNS(NS, tag);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
    svg.append(el);
  }
  return svg;
}
// editorIcon: the app's own icon from this computer when the daemon found
// one, otherwise a plain line icon.
function editorIcon(id, size, src) {
  const plain = () => strokeIcon(EDITOR_ICON[id] || EDITOR_ICON.code, size || 16);
  const span = h("span", { class: "ed-ico", "aria-hidden": "true", style: "color:" + (EDITOR_TINT[id] || "var(--mu)") });
  if (src) {
    const img = h("img", { class: "app-ico", src, alt: "", width: size || 16, height: size || 16 });
    img.addEventListener("error", () => img.replaceWith(plain()), { once: true });
    span.append(img);
  } else span.append(plain());
  return span;
}

async function openIn(s, e) {
  try { localStorage.setItem("orbyte.editor", e.id); } catch { /* private mode */ }
  try {
    await api("POST", `/api/v1/sessions/${s.id}/open`, { editor: e.id });
    flash("Opened " + s.name + "'s folder in " + e.label);
  } catch (err) { flash(err.message, true); }
  drawEditors(s);
}

function drawEditors(s) {
  const box = $("d-open");
  if (!editorList) { loadEditors().then(() => { if (openId === s.id) drawEditors(s); }); return; }
  // Core works in no code folder of its own, so there is nothing to open.
  box.hidden = s.role === "core" || s.resident || !s.worktree;
  if (box.hidden) return;
  const menu = box.querySelector("details");
  const last = editorList.find((e) => e.id === lastEditor()) || editorList[0];
  const main = $("d-open-main");
  if (last) {
    main.replaceChildren(editorIcon(last.id, 16, last.icon));
    main.title = "Open in " + last.label;
    main.setAttribute("aria-label", "Open in " + last.label);
    main.onclick = () => openIn(s, last);
  } else {
    main.replaceChildren(editorIcon("copy"));
    main.title = "Copy path";
    main.onclick = () => copyText(s.worktree, "Path");
  }
  const items = editorList.map((e) =>
    h("button", { type: "button", class: e === last ? "on" : "", onclick: () => { menu.open = false; openIn(s, e); } }, editorIcon(e.id, 18, e.icon), e.label));
  if (items.length) items.push(h("div", { class: "menu-sep", role: "separator" }));
  items.push(h("button", { type: "button", title: s.worktree, onclick: () => { menu.open = false; copyText(s.worktree, "Path"); } }, editorIcon("copy"), "Copy path"));
  $("d-editors").replaceChildren(...items);
}

// ---- Agent updates (Claude Code, Codex): a card when a newer version is out.
let agentUpd = [], ccTimer = null;
function ccDismissed(a) { try { return localStorage.getItem("orbyte.skip." + a.id) === a.latest; } catch { return false; } }
async function refreshClaudeCode(force) {
  try { agentUpd = await api("GET", "/api/v1/agent-updates" + (force ? "?refresh=1" : "")); } catch { return; }
  drawClaudeCode();
  clearTimeout(ccTimer);
  if (agentUpd.some((a) => a.state === "updating")) ccTimer = setTimeout(() => refreshClaudeCode(false), 1500);
}
async function updateAgent(a) {
  try { await api("POST", `/api/v1/agent-updates/${a.id}/update`); } catch (e) { flash(e.message, true); return; }
  refreshClaudeCode(false);
}
// agentMark: the agent's own icon when the app ships one, otherwise a plain badge.
const AGENT_TINT = { claude: "#D97757", codex: "#8a8f98" };
function agentMark(a, size) {
  if (a.icon && a.iconDark) {
    return h("span", { class: "agent-mark" },
      h("img", { class: "ico-light", src: a.icon, alt: "", width: size, height: size }),
      h("img", { class: "ico-dark", src: a.iconDark, alt: "", width: size, height: size }));
  }
  if (a.icon) return h("img", { class: "agent-mark", src: a.icon, alt: "", width: size, height: size });
  return h("span", { class: "agent-mark agent-badge", "aria-hidden": "true", style: `width:${size}px;height:${size}px;color:${AGENT_TINT[a.id] || "var(--mu)"}` },
    strokeIcon(EDITOR_ICON.terminal, Math.round(size * 0.62)));
}
function agentRow(a) {
  const busy = a.state === "updating";
  let status;
  if (busy) status = "Updating…";
  else if (a.state === "failed") status = "Update failed: " + a.message;
  else if (!a.installed) status = a.label + " was not found on this computer.";
  else if (a.available) status = a.label + " " + a.latest + " is available.";
  else if (a.state === "updated") status = a.message;
  else if (a.checkError) status = "Could not check for updates: " + a.checkError;
  else status = "You have the latest version.";
  const check = h("button", { class: "btn", type: "button", disabled: busy, onclick: () => refreshClaudeCode(true) }, "Check now");
  const upd = a.installed ? h("button", { class: "btn" + (a.available ? " btn-p" : ""), type: "button", disabled: busy, onclick: () => updateAgent(a) }, busy ? "Updating…" : "Update") : null;
  return h("div", { class: "set-row agent-row", id: "s-agent-" + a.id },
    h("div", { class: "lbl" }, h("label", {}, agentMark(a, 18), a.label + " " + (a.installed || "")),
      busy ? h("div", { class: "pbar pbar-run" }, h("i", {})) : h("span", { class: "meta " + (a.state === "failed" || (a.checkError && !a.available) ? "bad-tx" : "") }, status),
      h("span", { class: "meta" }, "Running agents keep their version until you restart them; new agents get the new one.")),
    h("div", { class: "ctl inline upd-btns" }, check, upd));
}
function ccRow() {
  return agentUpd.length ? h("div", { id: "s-cc" }, ...agentUpd.map(agentRow)) : h("div", { id: "s-cc" });
}
function drawClaudeCode() {
  const cards = agentUpd.filter((a) => a.state === "updating" || a.state === "failed" || (a.available && !ccDismissed(a))).map((a) => {
    const busy = a.state === "updating";
    return h("div", { class: "cc-card", id: "cc-" + a.id },
      h("div", { class: "cc-head" },
        agentMark(a, 22),
        h("strong", {}, a.label),
        busy ? null : h("button", { class: "icon-x", type: "button", "aria-label": "Hide until the next version", title: "Hide until the next version",
          onclick: () => { try { localStorage.setItem("orbyte.skip." + a.id, a.latest); } catch { /* private mode */ } drawClaudeCode(); } }, "×")),
      busy ? h("div", { class: "pbar pbar-run", role: "progressbar", "aria-label": "Updating " + a.label }, h("i", {})) : null,
      h("span", { class: "meta cc-ver" + (a.state === "failed" ? " bad-tx" : "") }, busy ? "Updating to v" + a.latest + "…" : a.state === "failed" ? "Update failed: " + a.message : "Update available · v" + a.installed + " → v" + a.latest),
      busy ? null : h("button", { class: "btn", type: "button", onclick: () => updateAgent(a) }, a.state === "failed" ? "Retry" : "Update"));
  });
  $("cc-cards").replaceChildren(...cards);
  for (const a of agentUpd) {
    if (a.state === "updated" && a.message && drawClaudeCode.seen?.[a.id] !== a.message) flash(a.message);
    (drawClaudeCode.seen ||= {})[a.id] = a.message;
  }
  const sec = $("s-cc");
  if (sec) sec.replaceWith(ccRow());
}

// ---- Plan usage limits: how much of the 5-hour and weekly windows each
// agent's subscription has used, as Claude Code and Codex report them.
function until(t) {
  const d = (new Date(t).getTime() - Date.now()) / 60000;
  if (!isFinite(d) || d <= 0) return "now";
  if (d < 60) return Math.round(d) + " min";
  if (d < 48 * 60) return Math.floor(d / 60) + " h " + Math.round(d % 60) + " min";
  return Math.round(d / 1440) + " days";
}
// left: time until t, short ("2h 48m", "4d 6h", "12m").
function left(t) {
  const m = Math.max(0, Math.round((Date.parse(t) - Date.now()) / 60000));
  if (m < 60) return m + "m";
  if (m < 48 * 60) return Math.floor(m / 60) + "h " + (m % 60) + "m";
  return Math.floor(m / 1440) + "d " + Math.floor((m % 1440) / 60) + "h";
}
function limitMeter(l) {
  const main = l.fiveHour || l.week;
  const pct = Math.max(0, Math.min(100, Math.round(main.usedPercent)));
  const label = agentLabel(l.agent);
  const line = (name, w) => w ? name + ": " + Math.round(w.usedPercent) + "% used" + (w.resetsAt ? ", resets in " + until(w.resetsAt) : "") : null;
  // The numbers come with an agent's reply, so with every agent idle they
  // stand still: say how old they are, and why.
  const age = l.at ? Date.now() - Date.parse(l.at) : 0;
  const old = age > 10 * 60 * 1000;
  const tip = [label + " plan usage", line("5-hour", l.fiveHour), line("Weekly", l.week),
    l.at ? "\nAs of " + ago(l.at) + " ago, the last time an agent got a reply. " + label + " only reports usage with a reply, so what you use elsewhere (claude.ai, your own " + label + ") shows up after the next one." : null].filter(Boolean).join("\n");
  const known = (agentUpd || []).find((a) => a.id === l.agent);
  const bar = h("span", { class: "lim-bar", role: "meter", "aria-valuemin": "0", "aria-valuemax": "100", "aria-valuenow": String(pct), "aria-label": label + " " + (l.fiveHour ? "5-hour" : "weekly") + " usage" }, h("i", {}));
  bar.firstChild.style.width = pct + "%";
  // "42% 2h 48m · 59% 4d 6h": each window's use and the time to its reset.
  const win = (w, cls) => h("span", { class: "lim-w " + cls }, Math.round(w.usedPercent) + "%" + (w.resetsAt ? " " + left(w.resetsAt) : ""));
  const wins = [];
  if (l.fiveHour) wins.push(win(l.fiveHour, "lim-w1"));
  if (l.week) {
    if (wins.length) wins.push(h("span", { class: "lim-sep lim-w2" }, "·"));
    wins.push(win(l.week, wins.length ? "lim-w2" : "lim-w1"));
  }
  return h("div", { class: "lim" + (pct >= 90 ? " lim-bad" : pct >= 75 ? " lim-warn" : "") + (old ? " lim-old" : ""), title: tip },
    agentMark({ id: l.agent, icon: known ? known.icon : l.agent === "claude" ? "/agents/claude.svg" : "" }, 14),
    bar, ...wins,
    old ? h("span", { class: "lim-age" }, ago(l.at) + " ago") : null);
}
async function refreshLimits() {
  let res;
  try { res = await api("GET", "/api/v1/limits?explain=1"); } catch { return; }
  const list = res.limits || [], box = $("limits");
  const rows = list.map(limitMeter);
  if (!list.some((l) => l.agent === "claude")) {
    // Say why Claude Code has no meter, instead of showing nothing.
    const tip = res.claude === "no-plan-limits"
      ? "Claude Code reports no plan usage limits here: it signs in with an API key or a company gateway, which have none to show."
      : "Claude Code hasn't reported plan usage yet. It does on Pro and Max plans, from agents started since this update, after their first reply.";
    rows.unshift(h("div", { class: "lim lim-none", title: tip },
      agentMark({ id: "claude", icon: "/agents/claude.svg" }, 14),
      h("span", { class: "lim-why" }, res.claude === "no-plan-limits" ? "No plan limits" : "No usage reported yet")));
  }
  box.replaceChildren(...rows);
}

// ---- Status bar, right side: what is running.
let statsData = {};
async function refreshStats() {
  try { statsData = await api("GET", "/api/v1/stats"); } catch { return; }
  drawStatusBar();
}
function fmtBytes(n) {
  if (n >= 1 << 30) return (n / (1 << 30)).toFixed(1) + " GB";
  if (n >= 1 << 20) return Math.round(n / (1 << 20)) + " MB";
  return Math.round(n / 1024) + " KB";
}
function sbItem(id, text, tip, warn) {
  const el = $(id);
  el.hidden = text === null;
  if (text === null) return;
  el.lastElementChild.textContent = text;
  el.title = tip;
  el.classList.toggle("sb-warn", !!warn);
}
function drawStatusBar() {
  const live = visible().filter((x) => !x.terminated);
  const working = live.filter((x) => x.status === "working" || x.activity === "active").length;
  const core = live.some((x) => x.role === "core");
  sbItem("sb-agents", live.length ? String(live.length) : null,
    live.length + (live.length === 1 ? " agent" : " agents") + " running" + (core ? ", Core included" : "") + " · " + working + " working right now");
  const wts = visible().filter((x) => x.role !== "core" && x.worktree).length;
  sbItem("sb-wt", wts ? String(wts) : null, wts + (wts === 1 ? " worktree" : " worktrees") + ": each agent works in its own copy of the repository");
  const mem = statsData.memBytes || 0;
  sbItem("sb-mem", mem ? fmtBytes(mem) : null,
    "Memory used by the agents and everything they started (builds, tests, servers): " + fmtBytes(mem) + " across " + (statsData.processes || 0) + " processes");
  const hosts = (info.codeHosts || []).map((x) => x === "gitlab" ? "GitLab" : x === "github" ? "GitHub" : x);
  if (info.jira) hosts.push("Jira");
  const issues = info.issues || [];
  sbItem("sb-hosts", hosts.length ? hosts.length + (hosts.length === 1 ? " host" : " hosts") : null,
    "Connected: " + hosts.join(", ") + (issues.length ? "\n" + issues.map((x) => x.text).join("\n") : ""), issues.length);
}

async function refreshUpdate(force) {
  const q = force === "stale" ? "?refresh=stale" : force ? "?refresh=1" : "";
  try { updData = await api("GET", "/api/v1/update" + q); } catch { return; }
  updatePill();
  if (updBusy(updData) && !updTimer) watchUpdate(updData.current);
  redrawUpdRow();
}
// While an update installs, watch it; once the daemon comes back as a new
// version, reload so the new UI is used.
let updAway = 0; // when the daemon went away during an update
async function watchUpdate(from) {
  clearTimeout(updTimer);
  let u = null;
  try { u = await api("GET", "/api/v1/update"); } catch { /* restarting */ }
  if (!u && updData && ["installing", "restarting"].includes(updData.state)) {
    // The daemon is away while it restarts into the new version.
    updAway = updAway || Date.now();
    updData = { ...updData, state: "restarting", message: "Starting the new version…", slow: Date.now() - updAway > 45000 };
    updatePill();
  }
  if (u) updAway = 0;
  if (u) {
    updData = u;
    updatePill();
    if (u.current !== from) { location.reload(); return; }
    redrawUpdRow();
    if (u.state === "ready") { offerRestart(); return; }
    if (u.state === "failed" || (!u.state && !u.available)) return;
  }
  updTimer = setTimeout(() => watchUpdate(from), updData && updData.state === "downloading" ? 400 : 900);
}
async function installUpdate() {
  const from = updData && updData.current;
  updData = await api("POST", "/api/v1/update/install", {});
  updatePill();
  redrawUpdRow();
  watchUpdate(from);
}
// redrawUpdRow refreshes the Orbyte row in Settings › Updates, wherever
// Settings shows it.
function redrawUpdRow() {
  const r = $("s-upd-row");
  if (!r) return;
  if (updBusy(updData) && patchProgress(r.querySelector(".upd-prog"), updData)) return;
  const sec = updatesSection(null);
  const fresh = sec && sec.querySelector("#s-upd-row");
  if (fresh) r.replaceWith(fresh);
}
function updatesSection(f, row, toggle) {
  const u = updData;
  if (!u) return null;
  const when = (t) => t && !String(t).startsWith("0001") ? new Date(t).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" }) : "";
  let status, tone = null;
  if (updBusy(u)) { status = u.message; tone = true; }
  else if (u.state === "failed") { status = "Update failed: " + u.message; tone = false; }
  else if (u.ready) { status = "Orbyte " + u.latest + " is downloaded. Restart to install it."; tone = true; }
  else if (u.available) { status = "Orbyte " + u.latest + " is available" + (when(u.published) ? " (released " + when(u.published) + ")" : "") + "."; tone = true; }
  else if (u.checkError) { status = "Could not check for updates: " + u.checkError; tone = false; }
  else if (u.latest) { status = "You have the latest version."; tone = true; }
  else { status = u.check ? "Not checked yet." : "Automatic checks are off."; }
  const busy = updBusy(u);
  const check = h("button", { class: "btn", type: "button", disabled: busy }, "Check now");
  check.addEventListener("click", async () => { check.disabled = true; check.textContent = "Checking…"; await refreshUpdate(true); });
  const install = u.available && u.canInstall ? h("button", { class: "btn btn-p", type: "button", disabled: busy, onclick: () => (u.ready ? restartDialog() : downloadUpdate()) },
    busy ? "Updating…" : u.ready ? "Restart to update" : "Download update") : null;
  const how = { app: "Replaces Orbyte.app and restarts.", deb: "Installs the new package (asks for your password), then restarts.", binary: "Replaces the orbyte binary and restarts.", source: "" }[u.method] || "";
  const news = whatsNew(u);
  // Without notes (found through github.com's page when the API was busy),
  // point at the release page instead.
  const notes = u.available && news ? h("details", { class: "upd-notes", open: true }, h("summary", {}, "What's new in " + u.latest), md(news))
    : u.available && u.url ? h("a", { class: "meta", href: u.url, target: "_blank", rel: "noopener" }, "What's new in " + u.latest + " (on GitHub)") : null;
  const rows = [
    h("div", { class: "set-row", id: "s-upd-row" },
      h("div", { class: "lbl" }, h("label", {}, "Orbyte " + u.current),
        busy ? updProgress(u) : h("span", { class: "meta " + (tone === false ? "bad-tx" : "") }, status),
        u.lastResult ? h("span", { class: "meta ok-tx" }, u.lastResult) : null,
        !u.canInstall && u.available && u.why ? h("span", { class: "meta" }, u.why) : null,
        u.available && u.canInstall && how ? h("span", { class: "meta" }, how + " Running agents keep working.") : null,
        notes),
      h("div", { class: "ctl inline upd-btns" }, check, install)),
  ];
  if (f && row && toggle) {
    rows.push(row("s-upd-check", "Check for updates automatically", "Looks for a new release on GitHub when Orbyte starts, every hour, and when you open Settings. Nothing is installed without you.",
      toggle("s-upd-check", f.updateCheck ?? u.check, (x) => { f.updateCheck = x; }), "updateCheck", true));
  }
  return h("section", { class: "set-sec", id: "s-upd", "aria-labelledby": "s-upd-h" },
    h("header", {}, h("h2", { id: "s-upd-h" }, "Updates"), h("span", { class: "meta" }, "New versions install from here, without downloading anything yourself.")),
    ...rows, ccRow());
}

// When the phone finds the address but the page never loads, a firewall
// is the usual cause; Linux desktops often block incoming ports.
function firewallHint(info) {
  const port = ((info.addr || "").split(":").pop()) || "7734";
  if (/^127\./.test(info.addr || "")) return null;
  return h("span", { class: "meta" }, "Page doesn't load on the phone? Check it is on the same Wi-Fi (or on Tailscale), then ",
    info.os === "linux"
      ? ["let the port through the firewall: ", h("code", {}, "sudo ufw allow " + port + "/tcp"), " (Ubuntu) or ", h("code", {}, "sudo firewall-cmd --add-port=" + port + "/tcp"), " (Fedora)."]
      : ["allow incoming connections for orbyte if macOS asks, or in System Settings › Network › Firewall."]);
}

// pairView is what you need to pair a phone: the QR code, or the address
// and code to type.
function pairView(x, info) {
  return [
    x.qr ? h("img", { class: "pair-qr", src: "data:image/svg+xml;charset=utf-8," + encodeURIComponent(x.qr), alt: "QR code for the pairing link", width: "220", height: "220" }) : null,
    h("span", { class: "meta" }, "Scan it with the Orbyte app for iPhone or Android, or with the phone's camera to pair in the browser. It works once, for 10 minutes."),
    h("code", { class: "code pair-link" }, x.url),
    h("span", { class: "meta" }, "Or open ", h("code", {}, x.url.split("/pair")[0]), " on the phone and enter the code"),
    h("span", { class: "pair-code mono" }, x.code),
    firewallHint(info),
  ].filter(Boolean);
}

// phoneDialog pairs a phone from the sidebar: the QR code at once, or first
// the address your phone can reach.
async function phoneDialog() {
  let p;
  try { p = phoneData = await api("GET", "/api/v1/phone"); } catch (e) { flash(e.message, true); return; }
  phoneLabel();
  const body = h("div", { class: "phone-dlg" });
  const n = (p.devices || []).length;
  const manage = h("button", { class: "linkish", type: "button", onclick: () => { closeModal(); openSettings("phone"); } }, n ? "Manage " + (n === 1 ? "your phone" : "your " + n + " phones") : "Phone settings");
  const show = async (info) => {
    try {
      const x = await api("POST", "/api/v1/phone/pair", {});
      body.replaceChildren(...pairView(x, info), manage);
    } catch (e) { body.replaceChildren(h("p", { class: "bad-tx" }, e.message), manage); }
  };
  if (p.listening) await show(p);
  else {
    const on = async (addr) => {
      try { p = phoneData = await api("POST", "/api/v1/phone/enable", { addr }); phoneLabel(); await show(p); }
      catch (e) { flash(e.message, true); }
    };
    const list = (p.suggest || []).map((a) => h("div", { class: "addr-choice" },
      h("div", { class: "lbl" }, h("code", {}, a.addr), h("span", { class: "meta" }, a.label)),
      h("button", { class: "btn btn-p", type: "button", onclick: () => on(a.addr) }, "Turn on and pair")));
    body.replaceChildren(
      h("p", { class: "meta" }, p.error || (list.length ? "Pick an address of this computer your phone can reach. Only phones you pair get in." : "No Tailscale or Wi-Fi address found. Connect this computer to a network first.")),
      ...list, manage);
  }
  modal("Connect your phone", body, "", null);
}
function phoneLabel() {
  const n = ((phoneData && phoneData.devices) || []).length;
  $("phone-label").textContent = n === 0 ? "Connect phone" : n === 1 ? "1 phone connected" : n + " phones connected";
}

function phoneSection(f, row, text, conn) {
  const p = phoneData || { devices: [], suggest: [] };
  // The address is saved in Settings too: reload both so a later Save keeps it.
  const refresh = async (x) => {
    phoneData = x || await api("GET", "/api/v1/phone");
    try { settingsData = await api("GET", "/api/v1/settings"); } catch { /* keep the old copy */ }
    renderSettings();
  };
  const pairBox = h("div", { class: "pair-box", id: "pair-box", hidden: true });
  const pair = async () => {
    try {
      const x = await api("POST", "/api/v1/phone/pair", {});
      pairBox.hidden = false;
      pairBox.replaceChildren(...pairView(x, p));
      pairBox.scrollIntoView({ block: "nearest", behavior: "smooth" });
    } catch (e) { flash(e.message, true); }
  };
  const enable = async (addr) => {
    try { pairAfterRender = true; await refresh(await api("POST", "/api/v1/phone/enable", { addr })); }
    catch (e) { pairAfterRender = false; flash(e.message, true); }
  };

  let body;
  if (p.listening && pairAfterRender) { pairAfterRender = false; setTimeout(pair, 0); }
  if (p.listening) {
    const off = h("button", { class: "btn", type: "button", onclick: async () => {
      try { await refresh(await api("POST", "/api/v1/phone/disable", {})); flash("Phone app turned off"); } catch (e) { flash(e.message, true); }
    } }, "Turn off");
    body = [
      conn(true, "Phone app on", [h("code", {}, p.url)]),
      h("div", { class: "set-row" },
        h("div", { class: "lbl" }, h("span", {}, "Pair a phone"), h("span", { class: "meta" }, "Shows a QR code for the Orbyte phone app or the phone's camera.")),
        h("div", { class: "ctl" }, h("div", { class: "acts-row" }, h("button", { class: "btn btn-p", type: "button", onclick: pair }, "Pair a phone"), p.shell ? null : off), pairBox)),
    ];
  } else {
    const custom = h("input", { id: "s-phone-addr", value: p.addr || "", placeholder: "100.64.0.5:7734", autocomplete: "off", spellcheck: "false" });
    const choices = (p.suggest || []).map((a) => h("div", { class: "addr-choice" },
      h("div", { class: "lbl" }, h("code", {}, a.addr), h("span", { class: "meta" }, a.label)),
      h("button", { class: "btn btn-p", type: "button", onclick: () => enable(a.addr) }, "Turn on and pair")));
    body = [
      conn(false, "Phone app off", [p.error ? p.error : "Turn it on to pair a phone. Pick an address of this computer your phone can reach."]),
      p.shell ? h("p", { class: "meta set-note" }, "The address is set in your shell by ", h("code", {}, p.shell), ".")
        : h("div", { class: "addr-list" }, choices.length ? choices : h("p", { class: "meta" }, "No Tailscale or Wi-Fi address found. Connect to a network, or type an address."),
          h("div", { class: "addr-choice" }, h("div", { class: "lbl" }, h("label", { for: "s-phone-addr" }, "Another address"), custom),
            h("button", { class: "btn", type: "button", onclick: () => enable(custom.value.trim()) }, "Turn on"))),
    ];
  }
  const devices = (p.devices || []).map((d) => h("div", { class: "set-row" },
    h("div", { class: "lbl" }, h("span", {}, d.name), h("span", { class: "meta" }, "Paired " + clock(d.created) + " · last seen " + ago(d.lastSeen) + " ago")),
    h("div", { class: "ctl inline" }, h("button", { class: "btn", type: "button", onclick: async () => {
      try { await refresh(await api("DELETE", "/api/v1/phone/devices/" + encodeURIComponent(d.id))); flash(d.name + " removed"); } catch (e) { flash(e.message, true); }
    } }, "Remove"))));
  return h("section", { class: "set-sec", "aria-labelledby": "s-phone-h" },
    h("header", {}, h("h2", { id: "s-phone-h" }, "Phone"), h("span", { class: "meta" }, "Answer agents, review plans and open merges from your phone. Only paired phones get in.")),
    ...body,
    row("s-remote-url", "Phone URL", "Only when phones reach it another way, such as the HTTPS address of Tailscale Serve (best for the iPhone app). Save to apply.", text("s-remote-url", f.remote.url, "https://your-mac.your-tailnet.ts.net", (x) => { f.remote.url = x; }), "remote.url"),
    ...devices);
}

function renderSettings(savedNote) {
  const v = settingsData;
  const f = JSON.parse(JSON.stringify(v.file || {}));
  f.models = f.models || {}; f.agents = f.agents || {}; f.jira = f.jira || {}; f.repos = f.repos || {}; f.notify = f.notify || {}; f.remote = f.remote || {};
  const shell = v.shell || {};
  let dirty = false;
  const changed = () => { dirty = true; saveBtn.disabled = false; status.textContent = "Unsaved changes"; };

  // A setting the shell sets is shown, not edited.
  const lock = (key, input) => {
    if (!shell[key]) return null;
    input.disabled = true;
    const eff = v.effective[key];
    if (input.type === "checkbox") input.checked = !!eff;
    else if (input.tagName === "INPUT" && eff !== undefined) input.value = eff;
    return h("span", { class: "shell-note" }, "Set in your shell by ", h("code", {}, shell[key]), ". Remove it from " + RC_FILE + " to change it here.");
  };
  const row = (id, label, help, input, key, inline) => h("div", { class: "set-row" },
    h("div", { class: "lbl" }, h("label", { for: id }, label), help ? h("span", { class: "meta" }, help) : null),
    h("div", { class: "ctl" + (inline ? " inline" : "") }, input, key ? lock(key, input) : null));
  const toggle = (id, checked, on) => {
    const el = h("input", { id, type: "checkbox" });
    el.checked = !!checked;
    el.addEventListener("change", () => { on(el.checked); changed(); });
    return el;
  };
  const text = (id, value, placeholder, on) => {
    const el = h("input", { id, value: value || "", placeholder: placeholder || "", autocomplete: "off", spellcheck: "false" });
    el.addEventListener("input", () => { on(el.value.trim()); changed(); });
    return el;
  };
  const modelSelect = (role) => {
    const key = role ? "model." + role : "model";
    const cur = f.models[role] || "";
    const known = MODEL_CHOICES.some(([id]) => id === cur);
    const sel = h("select", { id: "s-model-" + (role || "all") },
      ...MODEL_CHOICES.map(([id, label]) => h("option", { value: id }, role && id === "" ? "Same as every agent" : label)),
      h("option", { value: "custom" }, "Another model id…"));
    sel.value = known ? cur : "custom";
    const custom = h("input", { placeholder: "e.g. claude-sonnet-5-5", value: known ? "" : cur, autocomplete: "off", spellcheck: "false" });
    custom.hidden = sel.value !== "custom";
    sel.addEventListener("change", () => {
      custom.hidden = sel.value !== "custom";
      f.models[role] = sel.value === "custom" ? custom.value.trim() : sel.value;
      changed();
    });
    custom.addEventListener("input", () => { f.models[role] = custom.value.trim(); changed(); });
    const wrap = h("div", { class: "ctl" }, sel, custom);
    const note = lock(key, sel);
    if (note) {
      const e = (v.effective.models || {})[role] || "";
      const k = MODEL_CHOICES.some(([id]) => id === e);
      sel.value = k ? e : "custom";
      custom.value = k ? "" : e;
      custom.hidden = k;
      custom.disabled = true;
      wrap.append(note);
    }
    return wrap;
  };

  const max = h("input", { id: "s-max", type: "number", min: "0", max: "100", value: f.maxAgents ?? "", placeholder: String(v.defaults.maxAgents) });
  max.addEventListener("input", () => { f.maxAgents = max.value === "" ? null : Number(max.value); changed(); });

  const agents = h("section", { class: "set-sec", "aria-labelledby": "s-agents-h" },
    h("header", {}, h("h2", { id: "s-agents-h" }, "Agents"), h("span", { class: "meta" }, "Applies to agents started from now on.")),
    row("s-max", "Agents running at once", "Workers only; Core does not count. 0 means no limit.", max, "maxAgents"),
    ...ROLE_NAMES.map(([role, label]) => h("div", { class: "set-row" },
      h("div", { class: "lbl" }, h("label", { for: "s-model-" + (role || "all") }, role ? label : "Model"),
        h("span", { class: "meta" }, role ? "Overrides the model above for " + (role === "core" ? "Core" : label) + "." : "Passed to Claude Code as --model; your own Claude Code default is unchanged.")),
      modelSelect(role))),
    ...[["dev", "Dev agents"], ["qa", "QA agents"], ["review", "Review agents"]].map(([role, label]) => {
      // Claude Code and Codex, then the CLIs followed from their terminal,
      // marked when they are not installed here.
      const term = ((v.connections || {}).terminal || []);
      const sel = h("select", { id: "s-agent-" + role },
        h("option", { value: "claude" }, "Claude Code"), h("option", { value: "codex" }, "Codex (OpenAI)"),
        ...term.map((t) => h("option", { value: t.id, title: t.found ? "Needs " + t.needs : "Not installed: " + t.install }, t.label + (t.found ? "" : " (not installed)"))));
      sel.value = f.agents[role] || "claude";
      sel.addEventListener("change", () => { f.agents[role] = sel.value; changed(); });
      return row("s-agent-" + role, "Coding agent: " + label, role === "dev" ? "Which CLI does the work. Core always runs on Claude Code. Codex uses its own sign-in and the Codex model below. Antigravity, Gemini CLI, OpenCode, Copilot and Grok use their own sign-in and model settings; Orbyte types their task in and follows them from their terminal, so they have no Chat view." : null, sel, "agent." + role);
    }),
    row("s-codex-model", "Codex model", "Passed to Codex as --model. Empty: Codex's default.", text("s-codex-model", f.codexModel, "Codex default", (x) => { f.codexModel = x; }), "codexModel"),
    (() => {
      const sel = h("select", { id: "s-perm" },
        h("option", { value: "" }, "Claude Code's own default"),
        h("option", { value: "default" }, "Manual: ask before acting"),
        h("option", { value: "acceptEdits" }, "Accept edits, ask for commands"),
        h("option", { value: "auto" }, "Auto: Claude decides, with safeguards"),
        h("option", { value: "plan" }, "Plan first"));
      sel.value = f.permissionMode || "";
      sel.addEventListener("change", () => { f.permissionMode = sel.value; changed(); });
      return row("s-perm", "Permission mode", "How Dev, QA and Review agents start (--permission-mode); agents already running keep their mode. Auto lets Claude approve safe steps itself. It still asks before reading files outside the agent's folder, for risky actions, and after it blocks 3 steps in a row. If your Claude account or gateway doesn't offer auto, Claude Code starts in Manual. Switch a running agent with the Mode button or Shift+Tab in its message box.", sel, "permissionMode");
    })(),
    row("s-wrapup", "Wrap up agents when their PR merges", "Two minutes after a merge, once the Dev is quiet, Orbyte stops it and its QA and Review agents and removes their worktrees if nothing is uncommitted. Branches stay. A Dev you or Core gave more to do after the merge keeps running.", toggle("s-wrapup", f.wrapUp ?? v.effective.wrapUp, (x) => { f.wrapUp = x; }), "wrapUp", true),
    row("s-resume", "Carry on by themselves", "When a usage limit stops agents in the middle of their work, they carry on once it resets. Agents cut off by a restart of this computer are opened again and go on where they were. Off: they wait for you.", toggle("s-resume", f.autoResume ?? v.effective.autoResume, (x) => { f.autoResume = x; }), "autoResume", true),
    row("s-signoff", "Approve Dev work before QA and Review", "When a Dev agent finishes, you see its summary, commits and files and approve them before QA or Review starts, or send it back with notes.", toggle("s-signoff", f.signOff ?? v.effective.signOff, (x) => { f.signOff = x; }), "signOff", true),
    row("s-review", "Review every new PR", "Start a Review agent when a Dev agent opens a pull request.", toggle("s-review", f.autoReview ?? v.effective.autoReview, (x) => { f.autoReview = x; }), "autoReview", true),
    row("s-core", "Start Core with Orbyte", "Core starts when the daemon starts. Takes effect on restart.", toggle("s-core", f.coreAutostart ?? v.effective.coreAutostart, (x) => { f.coreAutostart = x; }), "coreAutostart", true),
    row("s-core-live", "Core follows the crew", "On: Core hears what its agents do as it happens (a few updates at a time), answers what it can, and tells you what needs you, without being asked. Off: it hears with your next message, which uses fewer tokens.", toggle("s-core-live", f.coreLive ?? v.effective.coreLive, (x) => { f.coreLive = x; }), "coreLive", true));

  const repoRows = (v.repos || []).map((path) => {
    const r = Object.assign({ baseBranch: "", skipQA: false, skipReview: false }, f.repos[path] || {});
    const set = () => { f.repos[path] = { baseBranch: r.baseBranch, skipQA: r.skipQA, skipReview: r.skipReview }; changed(); };
    const base = h("input", { value: r.baseBranch, placeholder: "Base branch: auto", "aria-label": "Base branch for " + path, autocomplete: "off", spellcheck: "false" });
    base.addEventListener("input", () => { r.baseBranch = base.value.trim(); set(); });
    const qa = h("input", { type: "checkbox" }); qa.checked = r.skipQA;
    qa.addEventListener("change", () => { r.skipQA = qa.checked; set(); });
    const rv = h("input", { type: "checkbox" }); rv.checked = r.skipReview;
    rv.addEventListener("change", () => { r.skipReview = rv.checked; set(); });
    return h("div", { class: "repo-row" }, h("span", { class: "path" }, path), base,
      h("label", {}, qa, "Skip QA"), h("label", {}, rv, "Skip review"));
  });
  const repos = h("section", { class: "set-sec", "aria-labelledby": "s-repos-h" },
    h("header", {}, h("h2", { id: "s-repos-h" }, "Repositories"),
      h("span", { class: "meta" }, "The branch PRs are opened against, and what Core's plans leave out by default. A plan can still change both.")),
    ...(repoRows.length ? repoRows : [h("div", { class: "conn" }, h("span", { class: "meta" }, "Repositories appear here once an agent or a plan has worked in one."))]));

  const c = v.connections || {};
  const conn = (ok, title, lines) => h("div", { class: "conn" }, h("span", { class: "dot " + (ok === null ? "" : ok ? "up" : "down") }),
    h("div", {}, h("span", {}, title), ...lines.map((l) => h("span", { class: "meta" }, ...[].concat(l)))));
  const gh = c.github || {}, gl = c.gitlab || {}, jr = c.jira || {}, cl = c.claude || {};
  const secretsAt = c.secrets || {};
  const jira = h("section", { class: "set-sec", "aria-labelledby": "s-jira-h" },
    h("header", {}, h("h2", { id: "s-jira-h" }, "Jira"), h("span", { class: "meta" }, "Site, email and search take effect when Orbyte restarts; the rest at once.")),
    jiraStatus(jr),
    row("s-jira-url", "Site", "Your Atlassian address.", text("s-jira-url", f.jira.url, "https://yourco.atlassian.net", (x) => { f.jira.url = x; }), "jira.url"),
    row("s-jira-email", "Email", "The account the API token belongs to.", text("s-jira-email", f.jira.email, "you@yourco.com", (x) => { f.jira.email = x; }), "jira.email"),
    tokenBox("jira", "Jira", { connected: jr.connected, tokenSet: jr.tokenSet, from: jr.from }, secretsAt.jira,
      jr.tokenSet ? "API token " + (jr.from === "orbyte" ? "saved here" : "from your shell") : "No API token yet. Save the site and email above first.",
      "https://id.atlassian.com/manage-profile/security/api-tokens", "Use an Atlassian API token made with the email above."),
    row("s-jira-jql", "Which tickets", "A JQL search for Import from Jira.", text("s-jira-jql", f.jira.jql, v.defaults["jira.jql"], (x) => { f.jira.jql = x; }), "jira.jql"),
    row("s-jira-sync", "Keep Jira in sync", "Orbyte comments approved plans, your sign-offs (with the agent's summary and files), PRs and merges on the ticket. Comments people add to the ticket, and edits to its description, go to the Dev agent working on it. You are told if someone closes a ticket an agent is still on.", toggle("s-jira-sync", f.jira.sync ?? v.effective["jira.sync"], (x) => { f.jira.sync = x; }), "jira.sync", true),
    row("s-jira-start", "When a Dev starts", "Move the ticket to this status and comment the branch. Empty: leave the status alone.", text("s-jira-start", f.jira.startStatus, "In Progress", (x) => { f.jira.startStatus = x; }), "jira.startStatus"),
    row("s-jira-review", "When a PR opens", "Move the ticket to this status. Empty: leave it.", text("s-jira-review", f.jira.reviewStatus, "In Review", (x) => { f.jira.reviewStatus = x; }), "jira.reviewStatus"),
    row("s-jira-done", "When merged", "Move the ticket to this status. Empty: leave it.", text("s-jira-done", f.jira.doneStatus, "Done", (x) => { f.jira.doneStatus = x; }), "jira.doneStatus"),
    row("s-jira-auto", "Plan new tickets", "Every few minutes, tickets that newly match the search go to Core to plan in their repository. Tickets already there when you turn this on are left alone; every plan still waits for your approval.", toggle("s-jira-auto", f.jira.autoPlan ?? v.effective["jira.autoPlan"], (x) => { f.jira.autoPlan = x; }), "jira.autoPlan", true));

  const ghWeb = /api\.github\.com/.test(gh.api || "") || !gh.api ? "https://github.com" : String(gh.api).replace(/\/api\/v3\/?$/, "");
  const glWeb = String(gl.url || "https://gitlab.com").replace(/\/$/, "");
  const hosts = h("section", { class: "set-sec", "aria-labelledby": "s-hosts-h" },
    h("header", {}, h("h2", { id: "s-hosts-h" }, "GitHub and GitLab"), h("span", { class: "meta" }, "Paste a token here and Orbyte checks it, keeps it in your system keychain (never in its settings) and restarts to use it. Your agents keep running. Address changes take effect on restart.")),
    tokenBox("github", "GitHub", gh, secretsAt.github,
      gh.connected ? "Using " + ({ orbyte: "the token saved here", "gh auth token": "your gh login", environment: "a token from your shell" }[gh.from] || "a token") + " · " + gh.api : "Add a token, or sign in with gh auth login.",
      ghWeb + "/settings/tokens", "Use a classic token with the repo scope (and read:org for organisation repositories)."),
    row("s-gh-api", "GitHub Enterprise API", "Leave empty for github.com.", text("s-gh-api", f.githubApiUrl, "https://github.yourco.com/api/v3", (x) => { f.githubApiUrl = x; }), "githubApiUrl"),
    tokenBox("gitlab", "GitLab", gl, secretsAt.gitlab,
      gl.connected ? "Using " + ({ orbyte: "the token saved here", environment: "a token from your shell" }[gl.from] || "a token") + " · " + gl.url : "Add a token for " + (gl.url || "https://gitlab.com") + ".",
      glWeb + "/-/user_settings/personal_access_tokens?name=Orbyte&scopes=api", "Use a personal access token with the api scope. For self-hosted GitLab, set its address below first."),
    row("s-gl-url", "GitLab address", "For self-hosted GitLab. Leave empty for gitlab.com.", text("s-gl-url", f.gitlabUrl, "https://gitlab.yourco.com", (x) => { f.gitlabUrl = x; }), "gitlabUrl"),
    conn(cl.found, cl.found ? "Claude Code found" : "Claude Code not found",
      [cl.found ? [h("code", {}, cl.command)] : [h("code", {}, cl.command), " is not on the daemon's PATH. Install Claude Code, then restart Orbyte."]]),
    conn((c.codex || {}).found ? true : null, (c.codex || {}).found ? "Codex found" : "Codex not installed (optional)",
      [(c.codex || {}).found ? [h("code", {}, c.codex.command)] : ["Only needed for agents you set to Codex above. Install it with ", h("code", {}, "npm i -g @openai/codex"), ", sign in with ", h("code", {}, "codex login"), ", then restart Orbyte."]]));

  const ntfyOn = !!v.effective["notify.ntfy"];
  const notes = h("section", { class: "set-sec", "aria-labelledby": "s-notify-h" },
    h("header", {}, h("h2", { id: "s-notify-h" }, "Notifications"), h("span", { class: "meta" }, "When an agent needs you, a plan needs review, a PR is ready to merge, or an agent stops.")),
    row("s-notify-desktop", "Desktop notifications", IS_MAC ? "In macOS Notification Center. Not sent while the Orbyte window is in front." : window.orbyteTitleBar ? "From Orbyte's icon next to the clock. Not sent while the Orbyte window is in front." : "Through notify-send. Not sent while the Orbyte window is in front.", toggle("s-notify-desktop", f.notify.desktop ?? v.effective["notify.desktop"], (x) => { f.notify.desktop = x; }), "notify.desktop", true),
    conn(ntfyOn ? true : null, ntfyOn ? "Instant phone alerts on (ntfy)" : "Instant phone alerts: not set up (optional)",
      [ntfyOn ? ["Each alert is pushed to your phone the moment it happens, through the ntfy topic in ", h("code", {}, "ORBYTE_NTFY_URL"), "."]
        : [((phoneData && (phoneData.devices || []).length) ? "Your paired phone's Orbyte app checks in on its own, but iOS only lets it do that every 15 minutes or more in the background. " : "")
          + "For alerts the moment something happens, install the ntfy app, subscribe to a long random topic, then add ", h("code", {}, "export ORBYTE_NTFY_URL=https://ntfy.sh/<your-topic>"), " to " + RC_FILE + " and restart Orbyte."]]),
    h("div", { class: "set-row" },
      h("div", { class: "lbl" }, h("span", {}, "Try it"), h("span", { class: "meta" }, "Sends a test to every channel that is on.")),
      h("button", { class: "btn", type: "button", onclick: () => act(async () => {
        const r = await api("POST", "/api/v1/notify/test", {});
        const say = (k, label) => r[k] === "sent" ? label + " sent" : r[k] === "off" ? label + " off" : label + " failed: " + r[k];
        flash(say("desktop", "Desktop") + " · " + say("ntfy", "Instant phone alert"), r.desktop !== "sent" && r.ntfy !== "sent");
      }) }, "Send a test")));

  // How much fits on the screen, on every system.
  const density = h("div", { class: "seg-group", role: "group", "aria-label": "Density", id: "s-density" }, ...[["", "Comfortable"], ["compact", "Compact"]].map(([v, label]) =>
    h("button", { type: "button", class: "seg", "aria-pressed": String(store.get("orbyte.density", "") === v), onclick: (e) => {
      store.set("orbyte.density", v);
      document.documentElement.classList.toggle("compact", v === "compact");
      for (const b of e.currentTarget.parentElement.children) b.setAttribute("aria-pressed", String(b === e.currentTarget));
    } }, label)));
  const motionBox = h("input", { id: "s-motion", type: "checkbox" });
  motionBox.checked = store.get("orbyte.motion", "on") !== "off";
  motionBox.addEventListener("change", () => {
    store.set("orbyte.motion", motionBox.checked ? "on" : "off");
    document.documentElement.classList.toggle("no-motion", !motionBox.checked);
  });
  // Each theme as a small preview of itself: its background, a card, a line
  // of text and its accent.
  const themeSel = h("div", { class: "theme-grid", id: "s-theme", role: "group", "aria-label": "Theme" },
    ...THEMES.map((t) => {
      const b = h("button", { class: "theme-tile", type: "button", "data-tid": t.id, "aria-pressed": String(currentTheme() === t.id), title: t.name,
        onclick: (e) => switchTheme(t.id, e) },
        h("span", { class: "tt-prev" }, h("span", { class: "tt-card" }, h("span", { class: "tt-l1" }), h("span", { class: "tt-l2" }), h("span", { class: "tt-acc" }))),
        h("span", { class: "tt-name" }, t.name));
      const p = b.firstChild, c = p.firstChild;
      p.style.background = t.bg;
      c.style.background = t.surf;
      c.children[0].style.background = t.tx;
      c.children[1].style.background = t.tx;
      c.children[2].style.background = t.brand;
      return b;
    }));
  const look = h("section", { class: "set-sec", "aria-labelledby": "s-look-h" },
    h("header", {}, h("h2", { id: "s-look-h" }, "Appearance"), h("span", { class: "meta" }, "Saved in this window, applied at once.")),
    h("div", { class: "set-row theme-row" }, h("div", { class: "lbl" }, h("span", {}, "Theme"), h("span", { class: "meta" }, "Orbyte follows your system's light or dark until you pick one.")), themeSel),
    row("s-motion", "Animations", "Cards glide between columns, open into their mission, steps fill as they finish, and a merged PR gets a little confetti. Off when your system asks for less motion.", motionBox, null, true),
    row("s-density", "Density", "Compact fits more agents, cards and conversation on the screen.", density, null, true));

  const status = h("span", { class: "meta" }, savedNote || "All changes saved");
  const saveBtn = h("button", { class: "btn btn-p", type: "button", disabled: true }, "Save changes");
  saveBtn.addEventListener("click", async () => {
    saveBtn.disabled = true;
    status.textContent = "Saving…";
    try {
      const body = Object.assign({}, f);
      if (body.maxAgents === null || body.maxAgents === undefined || Number.isNaN(body.maxAgents)) delete body.maxAgents;
      settingsData = await api("PUT", "/api/v1/settings", body);
      dirty = false;
      renderSettings("Saved");
      api("GET", "/api/v1/info").then((x) => { info = x; }).catch(() => {});
    } catch (e) { status.textContent = e.message; status.className = "meta bad-tx"; saveBtn.disabled = false; }
  });

  const restartLabels = { "jira.url": "Jira site", "jira.email": "Jira email", "jira.jql": "Jira tickets", gitlabUrl: "GitLab address", githubApiUrl: "GitHub Enterprise API", coreAutostart: "Start Core" };
  const restart = (v.restart || []).length ? h("div", { class: "restart-note", role: "status" },
    h("span", {}, "Saved changes to " + v.restart.map((k) => restartLabels[k] || k).join(", ") + " take effect when Orbyte restarts. Running agents keep working."),
    h("button", { class: "btn", type: "button", onclick: restartDaemon }, "Restart Orbyte")) : null;

  // Pages, as in a settings app: a list on the left, one page at a time on
  // the right, each in titled groups of rows. The sections built above are
  // taken apart into those groups.
  const parts = (sec) => {
    const head = sec.querySelector(":scope > header");
    const title = head ? (head.querySelector("h2") || {}).textContent : "";
    const desc = head ? (head.querySelector(".meta") || {}).textContent : "";
    return { title, desc, rows: [...sec.children].filter((c) => c !== head) };
  };
  const pick = (rows, ids) => rows.filter((r) => ids.some((id) => r.querySelector("#" + id)));
  const ag = parts(agents);
  const modelIds = ROLE_NAMES.map(([role]) => "s-model-" + (role || "all"));
  const group = (title, desc, rows) => ({ title, desc, rows: rows.filter(Boolean) });
  const ph = parts(phoneSection(f, row, text, conn)), up = parts(updatesSection(f, row, toggle)), rp = parts(repos), jp = parts(jira), hs = parts(hosts), nt = parts(notes), lk = parts(look);
  const PAGES = [
    { id: "general", title: "General", icon: "M12 3v3m0 12v3m9-9h-3M6 12H3m15.4-6.4-2.1 2.1M7.7 16.3l-2.1 2.1m12.8 0-2.1-2.1M7.7 7.7 5.6 5.6M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8z",
      desc: "How many agents run, and Core.", groups: [group("Crew", "Applies to agents started from now on.", pick(ag.rows, ["s-max"])), group("Core", null, pick(ag.rows, ["s-core", "s-core-live"]))] },
    { id: "agents", title: "Agents and models", icon: "M4 7h16M4 12h16M4 17h10",
      desc: "Which coding agent and model each role uses, and how much it may do without asking.",
      groups: [group("Permissions", null, pick(ag.rows, ["s-perm"])),
        group("Allowed without asking", "Orbyte's own commands, and what you chose Allow always for, kept per repository and given to every new agent there. Your organisation's Claude Code rules can still make an agent ask.", [approvalsRows()]),
        group("Models", "Passed to Claude Code as --model; your own Claude Code default is unchanged.", pick(ag.rows, modelIds)),
        group("Coding agent", "Dev, QA and Review can run on Claude Code or Codex.", pick(ag.rows, ["s-agent-dev", "s-agent-qa", "s-agent-review", "s-codex-model"]))] },
    { id: "workflow", title: "Workflow", icon: "M5 6h4v4H5zM15 14h4v4h-4zM9 8h6v8",
      desc: "What happens between a Dev agent finishing and a merge, and after it.",
      groups: [group("Checks", null, pick(ag.rows, ["s-signoff", "s-review", "s-wrapup", "s-resume"])), group("Repositories", rp.desc, rp.rows)] },
    { id: "connections", title: "Connections", icon: "M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1",
      desc: hs.desc, groups: [group("GitHub", "Pull requests, CI checks and reviews. A token saved here, or your gh login.", hs.rows.slice(0, 2)),
        group("GitLab", "Merge requests, pipelines and reviews, with a personal access token.", hs.rows.slice(2, 4)),
        group("Coding agents", "The CLIs the crew runs in.", hs.rows.slice(4))] },
    { id: "jira", title: "Jira", icon: "M12 3 4 11l8 8 8-8zM12 8l3 3-3 3-3-3z", desc: jp.desc, groups: [group(null, null, jp.rows)] },
    { id: "notifications", title: "Notifications", icon: "M6 8a6 6 0 1 1 12 0c0 7 3 8 3 8H3s3-1 3-8M10 20a2 2 0 0 0 4 0", desc: nt.desc, groups: [group(null, null, nt.rows)] },
    { id: "phone", title: "Phone", icon: "M8 3h8a1 1 0 0 1 1 1v16a1 1 0 0 1-1 1H8a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zM11 18h2", desc: ph.desc, groups: [group(null, null, ph.rows)] },
    { id: "updates", title: "Updates", icon: "M4 12a8 8 0 0 1 14-5.3L20 9M20 4v5h-5M20 12a8 8 0 0 1-14 5.3L4 15m0 5v-5h5", desc: up.desc, groups: [group(null, null, up.rows)] },
    { id: "appearance", title: "Appearance", icon: "M12 3a9 9 0 1 0 0 18c1 0 1.5-.8 1.5-1.5 0-1.2-1-1.5-1-2.5S13.3 15 14.5 15H17a4 4 0 0 0 4-4c0-4.4-4-8-9-8z", desc: lk.desc, groups: [group(null, null, lk.rows)] },
  ];
  if (!PAGES.some((pg) => pg.id === settingsPage)) settingsPage = "general";

  const icon = (d) => {
    const NS = "http://www.w3.org/2000/svg";
    const svg = document.createElementNS(NS, "svg");
    for (const [k, v] of Object.entries({ width: "16", height: "16", viewBox: "0 0 24 24", fill: "none", stroke: "currentColor", "stroke-width": "1.7", "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true" })) svg.setAttribute(k, v);
    const path = document.createElementNS(NS, "path");
    path.setAttribute("d", d);
    svg.append(path);
    return svg;
  };
  const card = (g) => g.rows.length ? h("div", { class: "sg" },
    g.title || g.desc ? h("div", { class: "sg-head" }, g.title ? h("h3", {}, g.title) : null, g.desc ? h("p", { class: "meta" }, g.desc) : null) : null,
    h("div", { class: "sg-card" }, ...g.rows)) : null;
  const rowText = (r) => r.textContent.toLowerCase();
  const pane = h("div", { class: "sp-pane" });
  const nav = h("nav", { class: "sp-nav", "aria-label": "Settings sections" });
  const drawPane = () => {
    const q = settingsQuery.trim().toLowerCase();
    let content;
    if (q) {
      // Search: the matching rows from every page, under their page's name.
      const hits = PAGES.map((pg) => ({ pg, groups: pg.groups.map((g) => ({ title: g.title, desc: null, rows: g.rows.filter((r) => rowText(r).includes(q)) })).filter((g) => g.rows.length) })).filter((x) => x.groups.length);
      content = [h("div", { class: "sp-head" }, h("h1", {}, "Search"), h("p", { class: "meta" }, hits.length ? "Settings that mention “" + settingsQuery.trim() + "”." : "No setting mentions “" + settingsQuery.trim() + "”.")),
        ...hits.map((x) => card({ title: x.pg.title + (x.groups[0].title ? " · " + x.groups[0].title : ""), rows: x.groups.flatMap((g) => g.rows) }))];
    } else {
      const pg = PAGES.find((x) => x.id === settingsPage);
      content = [h("div", { class: "sp-head" }, h("h1", {}, pg.title), pg.desc ? h("p", { class: "meta" }, pg.desc) : null), ...pg.groups.map(card)];
    }
    const pgNow = PAGES.find((x) => x.id === settingsPage);
    pane.replaceChildren(
      h("div", { class: "sp-top" }, h("span", { class: "meta" }, "Settings"), h("span", { class: "meta", "aria-hidden": "true" }, "/"), h("span", {}, q ? "Search" : pgNow.title),
        h("button", { class: "icon-btn sp-close", type: "button", "aria-label": "Close settings", title: "Close (Esc)", onclick: closeSettings }, icon("M6 6l12 12M18 6 6 18"))),
      h("div", { class: "sp-content" }, restart, ...content.filter(Boolean)),
      h("div", { class: "set-bar" }, status, h("button", { class: "btn", type: "button", onclick: closeSettings }, "Done"), saveBtn));
    nav.querySelectorAll(".sp-item").forEach((b) => b.classList.toggle("on", !q && b.dataset.page === settingsPage));
  };
  const search = h("input", { class: "sp-search", type: "search", placeholder: "Search settings", "aria-label": "Search settings", value: settingsQuery });
  search.addEventListener("input", () => { settingsQuery = search.value; drawPane(); });
  nav.append(
    h("button", { class: "sp-back", type: "button", onclick: closeSettings }, icon("M15 18l-6-6 6-6"), "Back to missions"),
    search,
    ...PAGES.flatMap((pg, i) => {
      const heading = { general: "Crew", connections: "Connect", updates: "App" }[pg.id];
      const b = h("button", { class: "sp-item", type: "button", "data-page": pg.id }, icon(pg.icon), h("span", {}, pg.title),
        pg.id === "connections" && (info.issues || []).length ? h("span", { class: "sp-dot", title: "Needs attention" }) : null,
        pg.id === "updates" && updData && updData.available ? h("span", { class: "sp-dot ok", title: "Update available" }) : null);
      b.addEventListener("click", () => { settingsPage = pg.id; store.set("orbyte.settingsPage", pg.id); settingsQuery = ""; search.value = ""; drawPane(); pane.scrollTop = 0; });
      return heading ? [h("div", { class: "sp-group" + (i ? "" : " first") }, heading), b] : [b];
    }));
  drawPane();
  $("settings").replaceChildren(h("div", { class: "sp" }, nav, pane));
}

// Settings › Agents › Allowed without asking.
function approvalsRows() {
  const box = h("div", { class: "appr" }, h("p", { class: "meta" }, "Loading…"));
  const chip = (t) => h("code", { class: "appr-rule", title: t }, t.replace(/^Bash\((.*)\)$/, "$1").replace(/\{worktree\}/g, "<agent's folder>"));
  api("GET", "/api/v1/approvals").then((a) => {
    const items = [h("div", { class: "appr-repo" }, h("strong", {}, "Every agent · Orbyte's own commands"), h("div", { class: "appr-list" }, ...(a.orbyte || []).map(chip)))];
    const repos = (a.repos || []).sort((x, y) => x.name.localeCompare(y.name));
    if (!repos.length) items.push(h("p", { class: "meta" }, "Nothing approved yet. When you choose Allow always, it is remembered here for every agent on that repository."));
    for (const r of repos) {
      items.push(h("div", { class: "appr-repo" }, h("strong", { title: r.repo }, r.name),
        h("div", { class: "appr-list" }, ...r.rules.map((rule) => {
          const item = h("span", { class: "appr-item" }, chip(rule));
          item.append(h("button", { class: "appr-x", type: "button", title: "Forget this: agents on " + r.name + " ask again", "aria-label": "Remove " + rule,
            onclick: async () => {
              try { await api("POST", "/api/v1/approvals/remove", { repo: r.repo, rule }); item.remove(); flash("Removed. Agents on " + r.name + " will ask again."); }
              catch (err) { flash(err.message, true); }
            } }, "×"));
          return item;
        }))));
    }
    box.replaceChildren(...items);
  }).catch(() => box.replaceChildren(h("p", { class: "meta" }, "Restart Orbyte to see this list.")));
  return box;
}

// What Jira still needs, in plain words, with a button to try the details
// you have now (saved or from your shell) before restarting.
function jiraStatus(jr) {
  const missing = jr.missing || [];
  const names = { site: "the site", email: "the email", token: "an API token" };
  let title = jr.connected ? "Connected to " + jr.site : "Not connected";
  const lines = [];
  if (!jr.connected && missing.length) {
    title = "Not connected: needs " + missing.map((m) => names[m]).join(" and ");
    if (missing.includes("site") || missing.includes("email")) lines.push(["Fill in the missing details below, save, then restart Orbyte."]);
  } else if (!jr.connected) {
    lines.push(["Everything is filled in. Test it, then restart Orbyte to connect."]);
  }
  lines.push(jr.tokenSet ? ["API token: " + (jr.from === "orbyte" ? "saved here" : "from your shell (ORBYTE_JIRA_TOKEN)") + ". Change it below."]
    : ["API token: add it below."]);
  if (jr.error) lines.push([jr.error]);
  const result = h("span", { class: "meta" });
  const test = h("button", { class: "btn", type: "button" }, "Test connection");
  test.addEventListener("click", async () => {
    test.disabled = true;
    result.className = "meta";
    result.textContent = "Testing…";
    try {
      const r = await api("POST", "/api/v1/settings/jira/test", {});
      result.className = "meta " + (r.ok ? "ok-tx" : "bad-tx");
      result.textContent = r.ok ? "Works: signed in as " + r.user + (jr.connected ? "." : ". Restart Orbyte to connect.") : r.error;
    } catch (e) { result.className = "meta bad-tx"; result.textContent = e.message; }
    test.disabled = false;
  });
  return h("div", { class: "conn" }, h("span", { class: "dot " + (jr.connected ? "up" : "down") }),
    h("div", {}, h("span", {}, title), ...lines.map((l) => h("span", { class: "meta" }, ...l)),
      h("span", { class: "row", style: "margin-top: 6px" }, test, result)));
}

// tokenBox: one service's sign-in. Status on the left; on the right, a link
// to where that service's tokens are made and managed, and Add / Change /
// Remove. The token is checked against the service before it is saved, and
// is never shown again (the daemon does not hand it back).
function tokenBox(name, label, st, savedIn, status, manageURL, scopeHelp) {
  const saved = st.from === "orbyte";
  const input = h("input", { id: "s-tok-" + name, class: "tok-input", type: "password", autocomplete: "off", spellcheck: "false", placeholder: "Paste your " + label + " token", "aria-label": label + " token" });
  const result = h("span", { class: "meta tok-result", role: "status" });
  const save = h("button", { class: "btn btn-ink", type: "button" }, "Check and save");
  const cancel = h("button", { class: "btn", type: "button" }, "Cancel");
  const form = h("div", { class: "tok-form", hidden: true },
    h("div", { class: "tok-row" }, input, save, cancel),
    h("span", { class: "meta" }, scopeHelp), result);
  const get = h("a", { class: "btn btn-q tok-get", href: manageURL, target: "_blank", rel: "noopener", title: "Opens the page where your " + label + " tokens are made and managed" },
    "Get token", h("span", { "aria-hidden": "true" }, "↗"));
  const open = h("button", { class: "btn", type: "button", id: "s-tok-" + name + "-open" }, st.connected || st.tokenSet ? "Change token" : "Add token");
  const remove = saved ? h("button", { class: "btn btn-q btn-danger", type: "button" }, "Remove") : null;
  const acts = h("div", { class: "tok-acts" }, get, open, remove);
  const show = (on) => { form.hidden = !on; open.hidden = on; if (!on) { input.value = ""; result.textContent = ""; } };
  open.addEventListener("click", () => { show(true); input.focus(); });
  cancel.addEventListener("click", () => show(false));
  const go = async () => {
    save.disabled = true;
    result.className = "meta tok-result";
    result.textContent = "Checking with " + label + "…";
    try {
      const r = await api("PUT", "/api/v1/settings/tokens/" + name, { token: input.value });
      input.value = "";
      if (!r.ok) { result.className = "meta tok-result bad-tx"; result.textContent = r.error; save.disabled = false; return; }
      result.className = "meta tok-result ok-tx";
      result.textContent = "Signed in as " + r.user + ". Saved in " + r.where + ". Restarting Orbyte to use it…";
      setTimeout(restartDaemon, 1200);
    } catch (e) { result.className = "meta tok-result bad-tx"; result.textContent = e.message; save.disabled = false; }
  };
  save.addEventListener("click", go);
  input.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); go(); } if (e.key === "Escape") show(false); });
  if (remove) remove.addEventListener("click", () => act(async () => {
    if (!confirm("Remove the " + label + " token saved in Orbyte? Orbyte restarts, then uses a token from your shell if you have one.")) return;
    await api("DELETE", "/api/v1/settings/tokens/" + name);
    flash(label + " token removed. Restarting Orbyte…");
    setTimeout(restartDaemon, 800);
  }));
  const where = saved && savedIn ? " Kept in " + savedIn + "." : "";
  return h("div", { class: "conn tok", id: "s-conn-" + name }, h("span", { class: "dot " + (st.connected ? "up" : "down") }),
    h("div", { class: "tok-info" }, h("span", {}, st.connected ? label + " connected" : label + " not connected"), h("span", { class: "meta" }, status + where)),
    acts, form);
}

// The daemon runs on this computer, so the browser's OS is the daemon's.
const IS_MAC = /Mac/i.test(navigator.platform || navigator.userAgent || "");
const RC_FILE = IS_MAC ? "~/.zshrc" : "~/.bashrc";
// Messages Orbyte itself sent (older versions signed them "ORBYTE").
function isOrbyte(from) { return /^orbyte$/i.test(from || ""); }
function desktopApp() { return !!(window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.orbyte); }

async function restartDaemon() {
  // The daemon restarts itself in place (same environment), then the page reloads.
  try { await api("POST", "/api/v1/restart", {}); }
  catch {
    // An older daemon without restart: stop it and let the Mac app start it again.
    try { await api("POST", "/api/v1/shutdown", {}); } catch { /* it is stopping */ }
    if (desktopApp()) { window.webkit.messageHandlers.orbyte.postMessage({ restart: true }); return; }
    $("settings").replaceChildren(h("div", { class: "set-wrap" }, h("h1", {}, "Orbyte stopped"),
      h("p", {}, "Start it again with ", h("code", { class: "code" }, "orbyte start"), ", then reload this page. Your agents kept running in their terminals.")));
    return;
  }
  $("settings").replaceChildren(h("div", { class: "set-wrap" }, h("h1", {}, "Restarting Orbyte…"),
    h("p", {}, "Your agents keep running in their terminals.")));
  await new Promise((r) => setTimeout(r, 800));
  for (let i = 0; i < 40; i++) {
    try { const res = await fetch("/api/v1/health", { cache: "no-store" }); if (res.ok) { location.reload(); return; } } catch { /* not up yet */ }
    await new Promise((r) => setTimeout(r, 500));
  }
  $("settings").replaceChildren(h("div", { class: "set-wrap" }, h("h1", {}, "Orbyte did not come back"),
    h("p", {}, "Start it with ", h("code", { class: "code" }, "orbyte start"), " and reload this page.")));
}

// Themes, remembered in this browser. Orbyte Light and Dark, and palettes
// that each sit on a light or dark base (their colours are in app.css): the
// base is what the rest of the page, and the desktop window, go by.
const THEMES = [
  { id: "dark", name: "Orbyte Dark", base: "dark", bg: "#131217", surf: "#26242D", tx: "#F1F0F4", acc: "#ECEAF1", brand: "#B5AAF7", ok: "#7CC79A" },
  { id: "light", name: "Orbyte Light", base: "light", bg: "#F5F5F3", surf: "#FFFFFF", tx: "#18181A", acc: "#1D1D20", brand: "#1D1D20", ok: "#1E7145" },
  ...[{"id": "graphite", "name": "Graphite", "base": "dark", "bg": "#0E0F11", "surf": "#16181B", "tx": "#E8E9EB", "acc": "#2563EB", "brand": "#8AB4F8", "ok": "#3DDC97"}, {"id": "midnight", "name": "Midnight", "base": "dark", "bg": "#0A1020", "surf": "#0F172E", "tx": "#E6EDF7", "acc": "#0F766E", "brand": "#5EEAD4", "ok": "#34D399"}, {"id": "nord", "name": "Nord", "base": "dark", "bg": "#2E3440", "surf": "#3B4252", "tx": "#ECEFF4", "acc": "#4C6A92", "brand": "#88C0D0", "ok": "#A3BE8C"}, {"id": "dracula", "name": "Dracula", "base": "dark", "bg": "#282A36", "surf": "#2F3241", "tx": "#F8F8F2", "acc": "#7A4FD0", "brand": "#BD93F9", "ok": "#50FA7B"}, {"id": "mocha", "name": "Catppuccin Mocha", "base": "dark", "bg": "#1E1E2E", "surf": "#24243A", "tx": "#CDD6F4", "acc": "#7646D6", "brand": "#CBA6F7", "ok": "#A6E3A1"}, {"id": "solarized-dark", "name": "Solarized Dark", "base": "dark", "bg": "#002B36", "surf": "#073642", "tx": "#EEE8D5", "acc": "#1F6FA8", "brand": "#8F93DC", "ok": "#A4BA1C"}, {"id": "paper", "name": "Paper", "base": "light", "bg": "#F7F4EE", "surf": "#FFFDF9", "tx": "#1F1B16", "acc": "#A94E17", "brand": "#A94E17", "ok": "#0B7A50"}, {"id": "solarized-light", "name": "Solarized Light", "base": "light", "bg": "#FDF6E3", "surf": "#FFFBEF", "tx": "#073642", "acc": "#1F6FA8", "brand": "#5458B0", "ok": "#5E6E00"}, {"id": "latte", "name": "Catppuccin Latte", "base": "light", "bg": "#EFF1F5", "surf": "#FFFFFF", "tx": "#4C4F69", "acc": "#7A2FE0", "brand": "#7A2FE0", "ok": "#2F7A1F"}],
];
function themeOf(id) { return THEMES.find((x) => x.id === id) || THEMES[0]; }
function currentTheme() { return document.documentElement.getAttribute("data-palette") || document.documentElement.getAttribute("data-theme"); }
function setTheme(id) {
  const t = themeOf(id), root = document.documentElement;
  root.setAttribute("data-theme", t.base);
  if (t.id === t.base) root.removeAttribute("data-palette"); else root.setAttribute("data-palette", t.id);
  store.set("orbyte.theme", t.id);
  const app = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.orbyte;
  if (app) { try { app.postMessage({ theme: t.base }); } catch { /* older app */ } }
  for (const b of document.querySelectorAll(".theme-tile")) b.setAttribute("aria-pressed", String(b.dataset.tid === t.id));
}
$("archived-btn").addEventListener("click", archivedDialog);
$("settings-btn").addEventListener("click", openSettings);
$("phone-btn").addEventListener("click", phoneDialog);
(async () => { try { phoneData = await api("GET", "/api/v1/phone"); phoneLabel(); } catch { /* daemon away */ } })();
$("nav-missions").addEventListener("click", () => { if (!$("settings").hidden) closeSettings(); else if (openId) closeDrawer(); else { showPage("board"); render(); } });
$("nav-prs").addEventListener("click", openPRs);
$("nav-usage").addEventListener("click", openUsage);
// switchTheme changes the theme with a circular reveal: the new theme grows
// from where you clicked over the old one. Instant where the browser has no
// view transitions, and when you ask your system for less motion.
function switchTheme(t, ev) {
  if (currentTheme() === t) return;
  const calm = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  if (!document.startViewTransition || calm) { setTheme(t); return; }
  const r = ev && ev.currentTarget && ev.currentTarget.getBoundingClientRect ? ev.currentTarget.getBoundingClientRect() : null;
  const x = ev && ev.clientX ? ev.clientX : r ? r.left + r.width / 2 : innerWidth / 2;
  const y = ev && ev.clientY ? ev.clientY : r ? r.top + r.height / 2 : innerHeight / 2;
  const end = Math.hypot(Math.max(x, innerWidth - x), Math.max(y, innerHeight - y));
  document.documentElement.classList.add("vt-theme");
  const tr = document.startViewTransition(() => setTheme(t));
  tr.finished.finally(() => document.documentElement.classList.remove("vt-theme"));
  tr.ready.then(() => {
    document.documentElement.animate(
      { clipPath: [`circle(0px at ${x}px ${y}px)`, `circle(${end}px at ${x}px ${y}px)`] },
      { duration: 560, easing: "cubic-bezier(.4, 0, .2, 1)", pseudoElement: "::view-transition-new(root)" });
  }).catch(() => { /* skipped: the theme is already set */ });
}
setTheme(currentTheme());
document.addEventListener("click", (e) => {
  for (const m of document.querySelectorAll("details.menu[open]")) if (!m.contains(e.target)) m.open = false;
});
$("v-term").addEventListener("click", () => setView("terminal"));
$("v-chat").addEventListener("click", () => setView("chat"));
// Wide view: Hand-offs hidden, the conversation gets the whole width.
function setWide(on) {
  store.set("orbyte.wide", on ? "1" : "");
  document.querySelector(".m-cols").classList.toggle("wide", on);
  $("d-wide").setAttribute("aria-pressed", String(on));
  $("d-wide").title = on ? "Show Hand-offs beside the conversation" : "Hide Hand-offs to give the conversation the whole width";
}
setWide(store.get("orbyte.wide", "") === "1");
$("d-newreply").addEventListener("click", () => { const b = $("d-chat"); b.scrollTo({ top: b.scrollHeight, behavior: "smooth" }); $("d-newreply").hidden = true; });
$("d-chat").addEventListener("scroll", () => { const b = $("d-chat"); if (b.scrollHeight - b.scrollTop - b.clientHeight < 80) $("d-newreply").hidden = true; }, { passive: true });
// When the bar above the composer comes or goes, the conversation and the
// terminal stay pinned to their newest line if that is where you were.
for (const box of [$("d-chat"), $("d-term")]) {
  let pinned = true;
  box.addEventListener("scroll", () => { pinned = box.scrollHeight - box.scrollTop - box.clientHeight < 80; }, { passive: true });
  if (window.ResizeObserver) new ResizeObserver(() => { if (pinned) box.scrollTop = box.scrollHeight; }).observe(box);
}
$("d-wide").addEventListener("click", () => setWide($("d-wide").getAttribute("aria-pressed") !== "true"));

// ----- The message box: Enter sends, Shift+Enter adds a line, pictures can
// be pasted, dropped or attached, and Tab / Shift+Tab reach the agent.
let images = []; // { id, url (preview), path (on the computer, once saved), up (uploading) }

function growMsg() {
  const t = $("d-msg");
  t.style.height = "auto";
  t.style.height = Math.min(t.scrollHeight, 240) + "px";
  // Send looks ready only when there is something to send.
  let pics = false;
  try { pics = images.some((im) => im.for === openId); } catch { /* not set up yet */ }
  $("d-send").classList.toggle("empty", !t.value.trim() && !pics);
}

// showPicture opens a picture over the app, fitted to the window. Opening it
// as a page would replace the app in the desktop window, which has no Back.
// Esc, the close button or a click outside the picture closes it.
function showPicture(url, alt) {
  closePicture();
  const box = h("div", { class: "lightbox", id: "lightbox", role: "dialog", "aria-modal": "true", "aria-label": "Picture",
    onclick: (e) => { if (e.target === box) closePicture(); } },
  h("div", { class: "lb-bar" },
    h("button", { type: "button", class: "lb-btn lb-close", "aria-label": "Close", title: "Close (Esc)", onclick: closePicture }, "✕")),
  h("img", { src: url, alt: alt || "Picture" }));
  document.body.append(box);
  box.querySelector(".lb-close").focus();
}

function closePicture() {
  const box = document.getElementById("lightbox");
  if (box) box.remove();
}

document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && document.getElementById("lightbox")) { e.preventDefault(); e.stopImmediatePropagation(); closePicture(); }
}, true);

// No link may take the whole app to a picture: any link to one opens in
// the viewer instead.
document.addEventListener("click", (e) => {
  const a = e.target.closest && e.target.closest("a[href]");
  if (!a || e.defaultPrevented) return;
  const href = a.getAttribute("href");
  if (/\/images\/[^/]+$|\.(png|jpe?g|gif|webp)(\?|$)/i.test(href)) { e.preventDefault(); showPicture(href); }
});

function drawImages() {
  setTimeout(growMsg, 0);
  const box = $("d-images");
  box.hidden = !images.length;
  box.replaceChildren(...images.map((im) => h("div", { class: "thumb" + (im.up ? " up" : ""), title: im.path || "Saving…" },
    im.url ? h("img", { src: im.url, alt: "", onclick: () => showPicture(im.url) }) : h("span", { class: "thumb-wait" }, "…"),
    h("button", { type: "button", "aria-label": "Remove picture", onclick: () => { images = images.filter((x) => x !== im); drawImages(); } }, "×"))));
}

function readAsDataURL(file) {
  return new Promise((ok, bad) => { const r = new FileReader(); r.onload = () => ok(r.result); r.onerror = () => bad(r.error); r.readAsDataURL(file); });
}

async function addImage(file) {
  if (!openId || !file || !/^image\/(png|jpeg|gif|webp)$/.test(file.type)) { flash("Attach a PNG, JPEG, GIF or WebP picture", true); return; }
  if (file.size > 10 * 1024 * 1024) { flash("That picture is over 10 MB", true); return; }
  const im = { id: Math.random(), url: "", up: true, for: openId };
  images.push(im); drawImages();
  try {
    // The preview is the picture itself as a data: URL; blob: URLs are
    // blocked by the page's content policy, which left the preview blank.
    const data = await readAsDataURL(file);
    im.url = data; drawImages();
    const res = await api("POST", `/api/v1/sessions/${im.for}/images`, { data });
    im.path = res.path; im.up = false;
  } catch (e) {
    images = images.filter((x) => x !== im);
    flash(e.message, true);
  }
  drawImages();
}

// A picture file copied in the file manager arrives as its path, not its
// pixels: the daemon reads it from disk.
async function addImagePath(p) {
  if (!openId) return;
  const im = { id: Math.random(), url: "", up: true, for: openId };
  images.push(im); drawImages();
  try {
    const res = await api("POST", `/api/v1/sessions/${im.for}/images/from-path`, { path: p });
    im.path = res.path; im.up = false;
    im.url = `/api/v1/sessions/${im.for}/images/${res.name}`;
  } catch (e) {
    images = images.filter((x) => x !== im);
    flash(e.message, true);
  }
  drawImages();
}

const IMAGE_FILE = /\.(png|jpe?g|gif|webp)$/i;
function imagePathsIn(text) {
  return String(text || "").split(/\r?\n/).map((l) => l.trim()).filter(Boolean)
    .map((l) => l.startsWith("file://") ? decodeURIComponent(l.slice(7)) : l)
    .filter((l) => l.startsWith("/") && IMAGE_FILE.test(l));
}

$("d-img").addEventListener("click", () => $("d-file").click());
$("d-file").addEventListener("change", (e) => { [...e.target.files].forEach(addImage); e.target.value = ""; });
// Pasting a picture: a screenshot or an image copied from a page comes as
// image data; a picture file copied in the file manager comes as its path.
async function onPastePicture(e) {
  const cd = e.clipboardData;
  if (!cd) return;
  const files = [...(cd.files || [])].filter((f) => f.type.startsWith("image/"));
  for (const i of cd.items || []) {
    if (i.kind === "file" && i.type.startsWith("image/")) {
      const f = i.getAsFile();
      if (f && !files.some((x) => x.size === f.size && x.type === f.type)) files.push(f);
    }
  }
  if (files.length) { e.preventDefault(); files.forEach(addImage); return; }
  const paths = imagePathsIn(cd.getData("text/uri-list") || cd.getData("text/plain"));
  if (paths.length && paths.length === String(cd.getData("text/plain") || cd.getData("text/uri-list")).split(/\r?\n/).filter((l) => l.trim()).length) {
    e.preventDefault(); paths.forEach(addImagePath); return;
  }
  // Some desktops give the page no image in the paste event: ask the
  // clipboard itself.
  if (!cd.getData("text/plain") && navigator.clipboard && navigator.clipboard.read) {
    try {
      for (const item of await navigator.clipboard.read()) {
        const t = item.types.find((x) => /^image\/(png|jpeg|gif|webp)$/.test(x));
        if (t) { const b = await item.getType(t); addImage(new File([b], "pasted." + t.split("/")[1], { type: t })); }
      }
    } catch { /* no clipboard access */ }
  }
}
$("d-msg").addEventListener("paste", onPastePicture);
// Ctrl+V with an agent open but the focus elsewhere (the chat, a button):
// a picture still goes to its message box.
document.addEventListener("paste", (e) => {
  if (!openId || e.target === $("d-msg") || ["INPUT", "TEXTAREA", "SELECT"].includes((e.target || {}).tagName) || !$("modal").hidden) return;
  onPastePicture(e);
});
$("d-send").addEventListener("dragover", (e) => { if ([...e.dataTransfer.types].includes("Files")) { e.preventDefault(); $("d-send").classList.add("drop"); } });
$("d-send").addEventListener("dragleave", () => $("d-send").classList.remove("drop"));
$("d-send").addEventListener("drop", (e) => {
  $("d-send").classList.remove("drop");
  const files = [...e.dataTransfer.files].filter((f) => f.type.startsWith("image/"));
  if (files.length) { e.preventDefault(); files.forEach(addImage); }
});
$("d-msg").addEventListener("input", growMsg);

$("d-send").addEventListener("submit", async (e) => {
  e.preventDefault();
  const input = $("d-msg");
  const text = input.value.trim();
  if (images.some((im) => im.up)) { flash("A picture is still being saved; send again in a moment.", true); return; }
  const pics = images.filter((im) => im.for === openId && im.path);
  if ((!text && !pics.length) || !openId) return;
  // The pictures' paths go with the words: Claude Code opens an image from
  // its path, as when you drag one into its terminal.
  const msg = [text, ...pics.map((im) => im.path)].filter(Boolean).join("\n");
  const asked = sessions.find((x) => x.id === openId);
  const q = asked && openQuestion(asked);
  if (q && q.write && !q.multi && text && !text.startsWith("/")) {
    input.value = ""; growMsg();
    remember(openId, text);
    reply(asked, { text }, text);
    return;
  }
  input.value = ""; growMsg();
  const sentImages = images; images = []; drawImages();
  const pending = showPending(msg);
  chatFastUntil = Date.now() + 30000;
  // You can keep typing and sending: each message goes out after the one
  // before it, in order, instead of Enter doing nothing meanwhile.
  const before = sendChain;
  let done;
  sendChain = new Promise((r) => { done = r; });
  const to = openId;
  if (text) remember(to, text); // ↑ brings it back right away
  await before;
  try {
    const x = await api("POST", `/api/v1/sessions/${to}/send`, { message: msg });
    upsertSession(x);
    fillDrawer();
    // A slash command runs in Claude Code itself: some open a menu (/model,
    // /resume…), shown here as a popup to click; the rest print in its
    // terminal.
    if (/^\/[a-z][\w:-]*/i.test(text)) {
      if (pending) pending.remove();
      watchMenu(to, text.split(/\s/)[0]);
    }
    pollScreen();
    if (view === "chat") pollChat();
  } catch (err) {
    if (pending) pending.remove();
    // Not taken: it is still in the agent's box (Send it, above, sends it),
    // so it is not put back here to be sent twice.
    const inTheirBox = /did not take your message/.test(err.message);
    if (!input.value && !inTheirBox) { input.value = text; growMsg(); }
    if (inTheirBox) pollScreen();
    images = sentImages; drawImages();
    if (err.data && err.data.session) { upsertSession(err.data.session); fillDrawer(); render(); }
    flash(err.message, true);
  }
  done();
  input.focus();
});
let sendChain = Promise.resolve();

async function pressKey(key) {
  if (!openId) return;
  try { const x = await api("POST", `/api/v1/sessions/${openId}/keys`, { key }); upsertSession(x); setTimeout(pollScreen, 200); }
  catch (err) { flash(err.message, true); }
}

// While Claude has a menu open (/model, /config, a choice), the arrow keys,
// Enter, Esc, Tab, digits and "s" in an empty box go straight to it, as they
// would in your own terminal. Tab and Shift+Tab in an empty box always do
// (Shift+Tab switches Claude Code's permission mode).
let menuOpen = false;
$("d-msg").addEventListener("keydown", async (e) => {
  if (!openId || e.isComposing || e.keyCode === 229) return;
  const empty = $("d-msg").value === "";
  if (e.key === "Tab" && empty && !e.metaKey && !e.ctrlKey && !e.altKey) {
    e.preventDefault();
    pressKey(e.shiftKey ? "BTab" : "Tab");
    return;
  }
  if (menuOpen && empty && !e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey) {
    const map = { ArrowUp: "Up", ArrowDown: "Down", ArrowLeft: "Left", ArrowRight: "Right", Enter: "Enter", Escape: "Escape", s: "s" };
    const key = map[e.key] || (/^[1-9]$/.test(e.key) ? e.key : null);
    if (key) { e.preventDefault(); e.stopPropagation(); pressKey(key); return; }
  }
  const plain = !e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey;
  if (e.key === "Escape" && plain) {
    const s = sessions.find((x) => x.id === openId);
    if (!empty) { e.stopPropagation(); return; } // never lose a draft to Esc
    if (s && s.activity === "active") { e.preventDefault(); e.stopPropagation(); interrupt(); return; }
    return; // idle: Esc closes the panel as before
  }
  if ((e.key === "ArrowUp" || e.key === "ArrowDown") && plain && recall(e.key === "ArrowUp" ? -1 : 1, e.target)) {
    e.preventDefault();
    return;
  }
  if (e.key === "Enter" && !e.shiftKey && !e.altKey) {
    e.preventDefault();
    $("d-send").requestSubmit();
  }
});

// ---- Claude Code's menus, in the message box as Claude Code draws them.
// A menu the agent opens (/model's "Select model", /resume, any choice)
// takes the place of the message box, as in Claude Code: ❯ marks the option,
// ↑ ↓ move, Enter confirms, a digit picks, Esc closes it. The choice is
// pressed in the agent. A menu that leads to another keeps going.
async function readMenu(id) {
  try { return (await api("GET", `/api/v1/sessions/${id}/menu`)).menu; } catch { return null; }
}
async function watchMenu(id, cmd, ms = 4000, after = "") {
  const until = Date.now() + ms;
  while (Date.now() < until) {
    await new Promise((r) => setTimeout(r, 300));
    if (id !== openId) return;
    const menu = await readMenu(id);
    if (menu && menu.options && menu.options.length) { showMenu(id, menu); return; }
  }
  if (after) { flash(after); return; }
  if (cmd) flash(cmd + " ran in Claude Code. What it printed is in the Terminal tab.");
}
let inlineMenu = null; // { id, menu, sel, sig }
function menuSig(m) { return m.question + "|" + m.options.join("|"); }
function showMenu(id, menu) {
  if (inlineMenu && inlineMenu.id === id && inlineMenu.sig === menuSig(menu)) return; // already shown
  inlineMenu = { id, menu, sel: Math.max(0, (menu.cursor || 1) - 1), sig: menuSig(menu), busy: false };
  drawMenu();
  $("d-menu").focus();
}
function hideMenu() {
  inlineMenu = null;
  $("d-menu").hidden = true;
  $("d-send").classList.remove("menu-on");
}
function drawMenu() {
  const m = inlineMenu, box = $("d-menu");
  if (!m) { hideMenu(); return; }
  $("d-send").classList.add("menu-on");
  box.hidden = false;
  const rows = m.menu.options.map((o, i) => {
    // Claude Code draws a description after the name, in its own column,
    // and ✔ beside the one in use.
    const [main, ...rest] = o.replace(/\s*✔\s*/g, "  ").trim().split(/\s{2,}/);
    return h("div", { class: "cm-row" + (i === m.sel ? " on" : ""), role: "option", "aria-selected": String(i === m.sel),
      onmousemove: () => { if (m.sel !== i) { m.sel = i; drawMenu(); } }, onclick: () => pickMenu(i + 1) },
      h("span", { class: "cm-cur" }, i === m.sel ? "❯" : " "),
      h("span", { class: "cm-n" }, (i + 1) + "."),
      h("span", { class: "cm-name" }, main),
      h("span", { class: "cm-desc" }, rest.join(" ")),
      /✔/.test(o) ? h("span", { class: "cm-tick" }, "✔") : h("span", {}));
  });
  // One column width for every name, so the descriptions line up.
  const longest = Math.max(...m.menu.options.map((o) => o.replace(/\s*✔\s*/g, "  ").trim().split(/\s{2,}/)[0].length));
  box.style.setProperty("--cm-name", Math.min(longest, 40) + "ch");
  box.replaceChildren(
    h("div", { class: "cm-title" }, m.menu.question),
    h("div", { class: "cm-list", role: "listbox", "aria-label": m.menu.question }, ...rows),
    h("div", { class: "cm-hint" }, m.busy ? "…" : "Enter to confirm · Esc to exit"));
}
async function pickMenu(n) {
  const m = inlineMenu;
  if (!m || m.busy) return;
  m.busy = true;
  drawMenu();
  try {
    await api("POST", `/api/v1/sessions/${m.id}/answer`, { choice: String(n) });
    hideMenu();
    $("d-msg").focus();
    pollScreen();
    watchMenu(m.id, "", 1500, ""); // a menu that leads to another
  } catch (e) {
    m.busy = false;
    hideMenu();
    flash(e.message, true);
  }
}
async function escMenu() {
  const m = inlineMenu;
  if (!m) return;
  hideMenu();
  $("d-msg").focus();
  try { await api("POST", `/api/v1/sessions/${m.id}/keys`, { key: "Escape" }); } catch { /* it closed already */ }
  pollScreen();
}
$("d-menu").addEventListener("keydown", (e) => {
  const m = inlineMenu;
  if (!m || e.metaKey || e.ctrlKey || e.altKey) return;
  const n = m.menu.options.length;
  if (e.key === "ArrowDown" || e.key === "ArrowUp") { m.sel = (m.sel + (e.key === "ArrowDown" ? 1 : n - 1)) % n; drawMenu(); }
  else if (e.key === "Enter") pickMenu(m.sel + 1);
  else if (e.key === "Escape") escMenu();
  else if (/^[1-9]$/.test(e.key) && +e.key <= n) pickMenu(+e.key);
  else return;
  e.preventDefault(); e.stopPropagation();
});

// ---- / command suggestions, as in Claude Code: typing / in the message box
// lists its commands; ↑ ↓ to move, Tab or Enter to take one, Esc to close.
const SLASH = [
  ["model", "Choose the model"], ["clear", "Start a fresh conversation"], ["compact", "Summarise the conversation to free up context"],
  ["context", "What fills the context window"], ["cost", "What this session has cost"], ["usage", "Plan usage limits"],
  ["config", "Claude Code settings"], ["permissions", "Allow and deny rules for tools"], ["resume", "Pick an earlier conversation"],
  ["review", "Review a pull request"], ["init", "Write a CLAUDE.md for this repository"], ["memory", "Edit CLAUDE.md memory files"],
  ["agents", "Manage subagents"], ["mcp", "MCP servers"], ["hooks", "Hooks"], ["status", "Version, model and account"],
  ["doctor", "Check the installation"], ["export", "Export the conversation"], ["rewind", "Go back to an earlier point"],
  ["add-dir", "Add a folder it can work in"], ["output-style", "How it writes replies"], ["help", "All commands"],
];
let slashSel = 0;
function slashMatches() {
  const v = $("d-msg").value;
  const m = /^\/([\w:-]*)$/.exec(v);
  if (!m) return [];
  const q = m[1].toLowerCase();
  const starts = SLASH.filter(([c]) => c.startsWith(q)), has = SLASH.filter(([c, d]) => !c.startsWith(q) && (c.includes(q) || d.toLowerCase().includes(q)));
  return [...starts, ...has].slice(0, 8);
}
function drawSlash() {
  const box = $("d-slash");
  const list = slashMatches();
  box.hidden = !list.length;
  if (!list.length) return;
  slashSel = Math.min(slashSel, list.length - 1);
  box.replaceChildren(...list.map(([c, d], i) => h("button", { class: "slash-it" + (i === slashSel ? " on" : ""), type: "button", role: "option", "aria-selected": String(i === slashSel),
    onmousedown: (e) => { e.preventDefault(); takeSlash(c); } }, h("span", { class: "mono" }, "/" + c), h("span", { class: "meta" }, d))));
}
function takeSlash(c) {
  $("d-msg").value = "/" + c;
  $("d-slash").hidden = true;
  $("d-msg").focus();
}
$("d-msg").addEventListener("input", () => { slashSel = 0; drawSlash(); });
$("d-msg").addEventListener("blur", () => setTimeout(() => { $("d-slash").hidden = true; }, 150));
// The / button starts a Claude Code command, as typing / does.
growMsg(); // Send starts greyed out: there is nothing to send yet
$("d-slash-btn").addEventListener("click", () => {
  const t = $("d-msg");
  if (!t.value.startsWith("/")) t.value = "/" + t.value.replace(/^\s+/, "");
  t.focus();
  t.setSelectionRange(1, 1);
  t.dispatchEvent(new Event("input"));
});
$("d-msg").addEventListener("keydown", (e) => {
  if ($("d-slash").hidden || e.isComposing) return;
  const list = slashMatches();
  if (!list.length) return;
  if (e.key === "ArrowDown" || e.key === "ArrowUp") {
    e.preventDefault(); e.stopImmediatePropagation();
    slashSel = (slashSel + (e.key === "ArrowDown" ? 1 : list.length - 1)) % list.length;
    drawSlash();
  } else if (e.key === "Tab") {
    e.preventDefault(); e.stopImmediatePropagation();
    takeSlash(list[slashSel][0] + " ");
  } else if (e.key === "Enter" && !e.shiftKey) {
    // As in Claude Code: Enter runs the highlighted command.
    e.preventDefault(); e.stopImmediatePropagation();
    takeSlash(list[slashSel][0]);
    $("d-send").requestSubmit();
  } else if (e.key === "Escape") {
    e.preventDefault(); e.stopImmediatePropagation();
    $("d-slash").hidden = true;
  }
}, true);

// Esc, as in Claude Code: stops what the agent is doing; it keeps the
// conversation and waits for you.
function interrupt() {
  pressKey("Escape");
  flash("Interrupted " + ((sessions.find((x) => x.id === openId) || {}).name || "the agent"));
}
$("d-stop").addEventListener("click", interrupt);

// ↑ / ↓ bring back what you sent to this agent before, like a shell or
// Claude Code: ↑ on the first line goes back, ↓ on the last line forward,
// past the newest to what you had typed.
const HIST_MAX = 50;
const histPos = {}; // agent id -> { i, draft }
function history(id) {
  try { return JSON.parse(localStorage.getItem("orbyte.hist." + id) || "[]"); } catch { return []; }
}
function remember(id, text) {
  if (!text.trim()) return;
  const h = history(id).filter((t) => t !== text);
  h.push(text);
  try { localStorage.setItem("orbyte.hist." + id, JSON.stringify(h.slice(-HIST_MAX))); } catch { /* private mode */ }
  delete histPos[id];
}
function recall(dir, box) {
  const h = history(openId);
  if (!h.length || box.selectionStart !== box.selectionEnd) return false;
  const before = box.value.slice(0, box.selectionStart);
  const after = box.value.slice(box.selectionEnd);
  if (dir < 0 && before.includes("\n")) return false; // not on the first line
  if (dir > 0 && after.includes("\n")) return false; // not on the last line
  const pos = histPos[openId] || { i: h.length, draft: box.value };
  if (dir > 0 && pos.i >= h.length) return false;
  if (dir < 0 && pos.i === 0) return true; // oldest: stay
  if (pos.i === h.length) pos.draft = box.value;
  pos.i += dir;
  histPos[openId] = pos;
  box.value = pos.i >= h.length ? pos.draft : h[pos.i];
  growMsg();
  const end = box.value.length;
  box.setSelectionRange(end, end);
  return true;
}

// Claude Code's permission mode, read from its status bar ("⏵⏵ auto mode
// on", "⏸ manual mode on"). A permission dialog hides the status bar, so the
// last mode seen is kept instead of guessing.
const modeSeen = {};
function modeOf(screen, id) {
  const tail = (screen || "").replace(/\s+$/, "").split("\n").slice(-8).join("\n");
  const found = /auto mode on/i.test(tail) ? ["Auto", "auto"]
    : /plan mode on/i.test(tail) ? ["Plan", "plan"]
    : /accept edits on/i.test(tail) ? ["Accept edits", "edits"]
    : /bypass(ing)? permissions on/i.test(tail) ? ["Bypass permissions", "edits"]
    : /don.t ask on/i.test(tail) ? ["Don't ask", "edits"]
    : /manual mode on/i.test(tail) ? ["Manual", ""]
    : null;
  if (found) { modeSeen[id] = found; return found; }
  if (modeSeen[id]) return modeSeen[id];
  // Older Claude Code shows nothing in its default mode.
  return /\? for shortcuts/.test(tail) ? ["Manual", ""] : null;
}
$("d-mode").addEventListener("click", () => pressKey("BTab"));

$("d-changes").addEventListener("click", () => { if (openId) changesDialog(openId); });
$("d-attach").addEventListener("click", async () => {
  const s = sessions.find((x) => x.id === openId);
  if (!s) return;
  const cmd = "orbyte attach " + s.name;
  try { await navigator.clipboard.writeText(cmd); flash("Copied \"" + cmd + "\". Paste it in a terminal to take over; detach with Ctrl-b then d."); }
  catch { flash("Run \"" + cmd + "\" in a terminal to take over; detach with Ctrl-b then d."); }
});

function openFromTray(id) {
  if (sessions.some((s) => s.id === id)) openDrawer(id);
}

function connect() {
  const es = new EventSource("/api/v1/events");
  es.addEventListener("sessions", (e) => {
    sessions = JSON.parse(e.data);
    $("foot").textContent = info.version ? "v" + String(info.version).replace(/^v/, "") : "Running";
    $("foot").parentElement.title = "Daemon running";
    $("daemon-dot").className = "dot up";
    render();
    drawStatusBar();
    // A new window the tray icon opened for one agent: /#agent=<id>.
    const want = /^#agent=([\w-]+)$/.exec(location.hash);
    if (want) { location.hash = ""; openFromTray(want[1]); }
  });
  // The menu bar or tray icon asked for an agent.
  es.addEventListener("show-agent", (e) => openFromTray(JSON.parse(e.data).id));
  es.addEventListener("plans", (e) => {
    plans = JSON.parse(e.data);
    render();
  });
  es.onerror = () => { $("foot").textContent = "Daemon not reachable, retrying…"; $("foot").parentElement.title = ""; $("daemon-dot").className = "dot down"; };
}

showPage("board");
(async () => {
  try {
    info = await api("GET", "/api/v1/info");
    $("jira-btn").hidden = !info.jira;
    setInterval(async () => { try { info = await api("GET", "/api/v1/info"); renderIssues(); } catch { /* shown elsewhere */ } }, 20000);
  } catch (e) { flash("Cannot reach the Orbyte daemon: " + e.message, true); }
  connect();
  prsCount();
  // At start, look on GitHub if the daemon's last look is old; after that
  // just read the daemon's answer (a local call) every two minutes.
  refreshUpdate("stale");
  setInterval(() => refreshUpdate(false), 2 * 60 * 1000);
  refreshClaudeCode(false);
  setInterval(() => refreshClaudeCode(false), 30 * 60 * 1000);
  refreshLimits();
  setInterval(refreshLimits, 60 * 1000); // also keeps the reset times counting down
  refreshStats();
  setInterval(refreshStats, 15 * 1000);
  $("lim-refresh").addEventListener("click", async (ev) => {
    const b = ev.currentTarget;
    b.classList.add("spin");
    await Promise.all([refreshLimits(), refreshStats(), new Promise((r) => setTimeout(r, 500))]);
    b.classList.remove("spin");
  });
})();

// The sidebar's "ready to merge" count, kept fresh while the PR page is shut.
async function prsCount() {
  if ($("prs").hidden) {
    try { prsData = (await api("GET", "/api/v1/prs")).prs || []; updatePRCount(); } catch { /* daemon away */ }
  }
  setTimeout(prsCount, 20000);
}

// Tell the daemon while this window is in front, so it does not also send
// desktop or phone notifications about what you are already looking at.
let focusBeat = null;
function sendFocus(on) {
  fetch("/api/v1/ui/focus", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ focused: on }), keepalive: true }).catch(() => {});
}
function focusChanged() {
  const on = document.hasFocus() && !document.hidden;
  clearInterval(focusBeat);
  sendFocus(on);
  if (on) focusBeat = setInterval(() => sendFocus(document.hasFocus() && !document.hidden), 5000);
}
window.addEventListener("focus", focusChanged);
window.addEventListener("blur", focusChanged);
document.addEventListener("visibilitychange", focusChanged);
focusChanged();
