// Reviewing an agent's changes: its summary, the diff itself, and your
// comments on lines. A finished Dev is approved or sent back from here; a
// working one can be looked at and commented on at any time.
// (Uses the helpers of app.js, which is loaded first.)
"use strict";

// ----- your comments, kept on this computer until they are sent -----

const rvKey = (id) => "orbyte-review-" + id;
function rvLoad(id) {
  try {
    const d = JSON.parse(store.get(rvKey(id), "null"));
    if (d && Array.isArray(d.comments)) return { comments: d.comments, seen: d.seen || {}, note: d.note || "" };
  } catch { /* unreadable: start clean */ }
  return { comments: [], seen: {}, note: "" };
}
function rvSave(R) { store.set(rvKey(R.id), JSON.stringify({ comments: R.comments, seen: R.seen, note: R.note })); }

const RV_ICONS = {
  comment: [["path", { d: "M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" }]],
  fold: [["path", { d: "m9 6 6 6-6 6" }]],
  plus: [["path", { d: "M12 5v14M5 12h14" }]],
};
const RV_LETTER = { added: "A", deleted: "D", renamed: "R", modified: "M" };
const RV_WORD = { added: "New file", deleted: "Deleted", renamed: "Renamed", modified: "Changed" };
// Files written by a tool: listed, but folded until you open them.
const RV_GENERATED = /(^|\/)(package-lock\.json|yarn\.lock|pnpm-lock\.yaml|go\.sum|cargo\.lock|poetry\.lock|composer\.lock|gemfile\.lock|uv\.lock)$|\.min\.(js|css)$|\.(map|snap)$|(^|\/)(dist|vendor|node_modules)\//i;
const RV_LONG = 500; // changed lines before a file starts folded

let review = null; // the review that is open

function signOffDialog(id) {
  const s = sessions.find((x) => x.id === id);
  if (!s) return;
  if (!s.signOff) { flash(s.name + " is working again. You'll be asked when it is done."); return; }
  openReview(s, s.signOff);
}
// What an agent changed so far, whatever it is doing.
function changesDialog(id) {
  const s = sessions.find((x) => x.id === id);
  if (s) openReview(s, s.signOff || null);
}

function openReview(s, so) {
  const kept = rvLoad(s.id);
  const R = review = { id: s.id, s, so, comments: kept.comments, seen: kept.seen, note: kept.note, scope: "all", diff: null, open: new Map(), files: new Map(), edit: null };
  const checks = new Set(s.checks || ["qa", "review"]);

  // Left: the files. Right: summary, then every file's diff.
  R.list = h("ul", { class: "rv-files" });
  R.count = h("span", { class: "meta" });
  R.main = h("div", { class: "rv-main", tabindex: "-1" });
  R.diffs = h("div", { class: "rv-diffs" }, h("p", { class: "meta" }, "Reading the changes…"));
  R.moved = h("div", { class: "so-moved", role: "status", hidden: true });
  const asked = s.asked;
  R.scopes = asked ? h("div", { class: "seg-group rv-scope", role: "group", "aria-label": "Which changes" },
    ...[["all", "All changes"], ["asked", "Since you asked"]].map(([k, l]) => h("button", { class: "seg", type: "button", "data-scope": k, "aria-pressed": String(k === R.scope),
      onclick: () => { if (R.scope === k) return; R.scope = k; for (const b of R.scopes.children) b.setAttribute("aria-pressed", String(b.dataset.scope === k)); loadDiff(R); } }, l))) : null;

  const head = h("div", { class: "rv-meta meta" },
    [s.mission, so ? changeLine(so).replace(/ · \+\d.*$/, "") : ""].filter(Boolean).join(" · "),
    s.pr ? [s.mission || so ? " · " : "", h("a", { href: s.pr.url, target: "_blank", rel: "noopener" }, prLabel(s.pr) + " on " + (s.pr.provider === "gitlab" ? "GitLab" : "GitHub"))] : null,
    so && so.dirty ? h("span", { class: "bad-tx" }, " · some of it is not committed yet") : null);
  const commits = so ? h("details", { class: "so-fold" }, h("summary", {}, h("h3", { class: "so-h" }, "Commits · " + ((so.commits || []).length + (so.more || 0)))),
    h("ul", { class: "so-list" }, (so.commits || []).map((c) => h("li", { class: "mono" }, c)), so.more ? h("li", { class: "meta" }, "and " + so.more + " more") : null,
      ...(so.merges || []).map((c) => h("li", { class: "mono meta", title: "A merge: what it brought in is not counted as this agent's work" }, c + "  (merge, not counted)")))) : null;
  R.main.append(R.moved,
    ...(so ? [h("h3", { class: "so-h rv-first" }, s.name + "'s summary"),
      so.summary ? h("div", { class: "so-summary" }, md(so.summary)) : h("p", { class: "meta" }, s.name + " did not write a summary.")] : []),
    ...(asked ? [askedBlock(asked)] : []),
    ...(commits ? [commits] : []),
    h("div", { class: "rv-bar" }, h("h3", { class: "so-h" }, "Changes"), R.scopes, R.count), R.diffs);

  // The bottom: a note, where it goes next, and the two answers.
  const note = h("textarea", { id: "so-note", rows: "1", "aria-label": "Note", placeholder: so ? "Note for " + s.name + ", QA or Review (optional when you approve or commented on lines)" : "Note for " + s.name + " (optional)" });
  note.value = R.note;
  const grow = () => { note.style.height = "auto"; note.style.height = Math.min(note.scrollHeight + 2, 140) + "px"; };
  note.addEventListener("input", () => { R.note = note.value; rvSave(R); grow(); });
  const box = (role, label) => {
    const c = h("input", { type: "checkbox", id: "so-" + role });
    c.checked = checks.has(role);
    c.addEventListener("change", () => { c.checked ? checks.add(role) : checks.delete(role); ok(); });
    return h("label", { class: "check", for: "so-" + role }, c, " " + label);
  };
  R.ask = h("button", { class: "btn", type: "button", onclick: () => act(async () => {
    if (R.edit && R.edit.value().trim()) R.edit.save();
    if (!note.value.trim() && !R.comments.length) { note.focus(); throw new Error("Write what " + s.name + " should change, or comment on a line first."); }
    R.ask.disabled = true;
    try {
      const wire = R.comments.map(({ path, side, from, line, code, text }) => ({ path, side, from, line, code, text }));
      await api("POST", `/api/v1/sessions/${s.id}/signoff`, { action: "changes", head: so ? so.head : (R.diff || {}).head || "", note: note.value.trim(), comments: wire });
    } finally { R.ask.disabled = false; }
    R.comments = []; R.note = ""; rvSave(R);
    closeModal();
  }, "Sent back to " + s.name) });
  const foot = h("div", { class: "rv-foot" }, note,
    so ? (s.inPlan
      ? h("span", { class: "meta", title: "Its QA and Review tasks start next. Checkers already on this work are asked to look again." }, "Then plan " + s.inPlan + " carries on")
      : h("div", { class: "so-checks" }, h("span", { class: "meta" }, "Then to"), box("qa", "QA"), box("review", "Review"))) : null);

  const ok = () => {
    const both = checks.has("qa") && checks.has("review");
    $("m-ok").textContent = s.inPlan ? "Approve" : both ? "Approve, send to QA & Review" : checks.has("qa") ? "Approve, send to QA" : checks.has("review") ? "Approve, send to Review" : "Approve, no checks";
  };
  $("modal").classList.add("wide", "review");
  modal(so ? s.name + " is done: approve its changes?" : s.name + "'s changes so far",
    [head, h("div", { class: "rv" }, h("nav", { class: "rv-side", "aria-label": "Changed files" }, R.list), R.main), foot],
    "Approve", so ? async () => {
      if (R.comments.length && !confirm("You have " + plural(R.comments.length, "comment") + " not sent to " + s.name + ". Approve without sending " + (R.comments.length === 1 ? "it" : "them") + "?")) return;
      const res = await api("POST", `/api/v1/sessions/${s.id}/signoff`, { action: "approve", head: so.head, send: [...checks], note: note.value.trim() });
      R.comments = []; R.note = ""; R.seen = {}; rvSave(R);
      closeModal();
      flash(res.plan ? "Approved. Plan " + res.plan + " carries on." : res.started && res.started.length ? "Approved. " + res.started.join(", ") + "." : "Approved.");
    } : null);
  $("m-cancel").after(R.ask);
  modalOnClose = () => { R.ask.remove(); if (review === R) review = null; };
  if (so) { ok(); signOffShown = { id: s.id, head: so.head, el: R.moved }; }
  grow();
  rvTally(R);
  R.main.focus({ preventScroll: true });
  loadDiff(R);
}

// What you asked for last time, to check it against.
function askedBlock(a) {
  return h("details", { class: "so-fold rv-asked", open: true }, h("summary", {}, h("h3", { class: "so-h" }, "What you asked for · " + ago(a.at) + " ago")),
    a.note ? h("p", { class: "rv-askednote" }, a.note) : null,
    (a.comments || []).length ? h("ol", { class: "rv-askedlist" }, a.comments.map((c) => h("li", {}, h("span", { class: "mono rv-where" }, rvWhere(c)), h("span", {}, c.text)))) : null);
}
function rvWhere(c) { return c.path.slice(c.path.lastIndexOf("/") + 1) + (c.line ? ":" + (c.from && c.from < c.line ? c.from + "-" : "") + c.line : ""); }

async function loadDiff(R) {
  const scope = R.scope;
  R.diffs.setAttribute("aria-busy", "true");
  try {
    const d = await api("GET", `/api/v1/sessions/${R.id}/diff` + (scope === "asked" ? "?since=asked" : ""));
    if (review !== R || R.scope !== scope) return;
    R.diff = d;
    drawDiff(R);
  } catch (e) {
    if (review === R) R.diffs.replaceChildren(h("p", { class: "bad-tx" }, e.message));
  }
  R.diffs.removeAttribute("aria-busy");
}

function drawDiff(R) {
  const files = R.diff.files;
  R.files.clear();
  for (const c of R.comments) c.lost = false;
  const names = new Set(files.map((f) => f.path));
  const orphans = R.scope === "all" ? R.comments.filter((c) => !names.has(c.path)) : [];
  R.list.replaceChildren(...files.map((f) => fileRow(R, f)));
  R.diffs.replaceChildren(...orphans.map((c) => { c.lost = true; return commentCard(R, c); }), ...files.map((f) => fileCard(R, f)));
  if (!files.length) R.diffs.append(h("p", { class: "meta" }, R.scope === "asked" ? "Nothing changed since you asked." : "No changes yet."));
  if (R.diff.cut) R.diffs.append(h("p", { class: "meta" }, "There are more files than can be shown here. See them all in your editor, or on the " + (R.s.pr && R.s.pr.provider === "gitlab" ? "MR" : "PR") + "."));
  const a = files.reduce((n, f) => n + f.added, 0), d = files.reduce((n, f) => n + f.deleted, 0);
  R.total = files.length ? [plural(files.length, "file"), " ", nums({ added: a, deleted: d })] : [];
  rvTally(R);
}

function nums(f) { return h("span", { class: "so-num" }, f.binary ? "binary" : [f.added ? h("span", { class: "add" }, "+" + f.added) : null, f.added && f.deleted ? " " : null, f.deleted ? h("span", { class: "del" }, "−" + f.deleted) : null]); }
function cutPath(p) { const i = p.lastIndexOf("/"); return [p.slice(i + 1), i > 0 ? p.slice(0, i) : ""]; }

function rvTally(R) {
  const n = R.comments.length;
  R.ask.textContent = R.so ? (n ? "Ask for changes · " + plural(n, "comment") : "Ask for changes") : n ? "Send " + plural(n, "comment") : "Send note";
  R.ask.classList.toggle("has", n > 0);
  const files = R.diff ? R.diff.files : [];
  const seen = files.filter((f) => R.seen[f.path] === f.sig).length;
  R.count.replaceChildren(...[...(R.total || []), files.length ? " · " + seen + " of " + files.length + " viewed" : null].filter((x) => x != null));
  for (const f of files) {
    const e = R.files.get(f.path);
    if (!e || !e.row) continue;
    const c = R.comments.filter((x) => x.path === f.path).length;
    e.row.classList.toggle("seen", R.seen[f.path] === f.sig);
    e.badge.hidden = !c;
    e.badge.textContent = String(c);
  }
}

function fileRow(R, f) {
  const [name, dir] = cutPath(f.path);
  const badge = h("span", { class: "rv-n", hidden: true });
  const row = h("li", {}, h("button", { type: "button", class: "rv-file", title: f.path, onclick: () => showFile(R, f.path) },
    h("span", { class: "rv-st " + f.status, title: RV_WORD[f.status] }, RV_LETTER[f.status] || "M"),
    h("span", { class: "rv-name" }, h("span", {}, name), dir ? h("small", {}, dir) : null), badge, nums(f)));
  R.files.set(f.path, { ...(R.files.get(f.path) || {}), f, row, badge });
  return row;
}

function showFile(R, path) {
  const e = R.files.get(path);
  if (!e) return;
  setFold(R, e, false);
  e.card.scrollIntoView({ block: "start" });
  const first = e.card.querySelector(".rv-ln[tabindex='0']") || e.card.querySelector(".rv-fold");
  if (first) first.focus({ preventScroll: true });
}

function setFold(R, e, folded) {
  e.card.classList.toggle("folded", folded);
  e.card.querySelector(".rv-fold").setAttribute("aria-expanded", String(!folded));
  R.open.set(e.f.path, !folded);
  if (!folded && !e.drawn) drawLines(R, e);
}

function fileCard(R, f) {
  const [name, dir] = cutPath(f.path);
  const e = R.files.get(f.path);
  e.f = f;
  e.body = h("div", { class: "rv-body" });
  const seen = h("input", { type: "checkbox" });
  seen.checked = R.seen[f.path] === f.sig;
  seen.addEventListener("change", () => {
    if (seen.checked) R.seen[f.path] = f.sig; else delete R.seen[f.path];
    rvSave(R); setFold(R, e, seen.checked); rvTally(R);
  });
  e.card = h("section", { class: "rv-card", "aria-label": f.path },
    h("header", { class: "rv-head" },
      h("button", { class: "rv-fold", type: "button", "aria-label": "Show or hide " + f.path, onclick: () => setFold(R, e, !e.card.classList.contains("folded")) }, strokeIcon(RV_ICONS.fold, 14)),
      h("span", { class: "rv-path mono", title: f.path }, dir ? h("span", { class: "rv-dir" }, dir + "/") : null, h("b", {}, name)),
      f.oldPath ? h("span", { class: "meta mono rv-old", title: f.oldPath }, "was " + f.oldPath) : f.status !== "modified" ? h("span", { class: "meta" }, RV_WORD[f.status]) : null,
      nums(f), h("span", { class: "grow" }),
      f.binary || !f.hunks ? null : h("button", { class: "btn-q btn small rv-more", type: "button", title: "Show more of the file around the changes", onclick: (ev) => moreContext(R, e, ev.currentTarget) }, "More context"),
      h("button", { class: "btn-q btn small", type: "button", title: "Comment on the file as a whole", "aria-label": "Comment on " + f.path, onclick: () => { setFold(R, e, false); editComment(R, e, { path: f.path, line: 0 }); } }, strokeIcon(RV_ICONS.comment, 13)),
      h("label", { class: "check rv-seen" }, seen, " Viewed")),
    e.body);
  const long = f.added + f.deleted > RV_LONG || RV_GENERATED.test(f.path);
  const has = R.comments.some((c) => c.path === f.path);
  const want = R.open.has(f.path) ? R.open.get(f.path) : has || (!seen.checked && !long);
  e.drawn = false;
  setFold(R, e, !want);
  return e.card;
}

async function moreContext(R, e, btn) {
  const next = !e.ctx ? 25 : e.ctx < 2000 ? 2000 : 0;
  btn.disabled = true;
  try {
    const q = new URLSearchParams({ path: e.f.path, context: String(next || 3) });
    if (R.scope === "asked") q.set("since", "asked");
    const d = await api("GET", `/api/v1/sessions/${R.id}/diff?` + q);
    const f = d.files.find((x) => x.path === e.f.path);
    if (f && review === R) { e.ctx = next; e.f.hunks = f.hunks; e.f.cut = f.cut; setFold(R, e, false); drawLines(R, e); }
    btn.textContent = !next ? "More context" : next === 25 ? "Whole file" : "Only changes";
  } catch (x) { flash(x.message, true); }
  btn.disabled = false;
}

// wordDiff finds the part of a changed line that differs, when most of it
// is the same.
function wordDiff(a, b) {
  const n = Math.min(a.length, b.length);
  let i = 0, j = 0;
  while (i < n && a[i] === b[i]) i++;
  while (j < n - i && a[a.length - 1 - j] === b[b.length - 1 - j]) j++;
  const word = /[\p{L}\p{N}_]/u;
  while (i > 0 && word.test(a[i - 1]) && (word.test(a[i] || "") || word.test(b[i] || ""))) i--;
  while (j > 0 && word.test(a[a.length - j]) && (word.test(a[a.length - j - 1] || "") || word.test(b[b.length - j - 1] || ""))) j--;
  const same = a.slice(0, i).trim().length + a.slice(a.length - j).trim().length;
  if (same * 2 < Math.max(a.trim().length, b.trim().length) * 0.6) return null;
  return [i, j];
}

function drawLines(R, e) {
  const f = e.f;
  e.drawn = true;
  e.rows = new Map(); // "n12" or "o12" → the line's row
  const out = [];
  if (f.binary) out.push(h("p", { class: "meta rv-none" }, "A binary file: nothing to show here."));
  else if (!f.hunks || !f.hunks.length) out.push(h("p", { class: "meta rv-none" }, f.status === "renamed" ? "Renamed, nothing in it changed." : f.cut ? "Too much to show here. Open it in your editor." : f.status === "added" ? "An empty file." : "Only its permissions changed."));
  const code = h("div", { class: "rv-code" });
  let firstBtn = true, last = 0;
  (f.hunks || []).forEach((hk, hi) => {
    const start = (hk.lines[0] || {}).n || (hk.lines[0] || {}).o || 1;
    if (hi > 0 || start > 1) code.append(h("div", { class: "rv-gap" }, h("span", {}, hi ? (start - last - 1 > 0 ? plural(start - last - 1, "line") + " not shown" : "…") : plural(start - 1, "line") + " above"), hk.section ? h("span", { class: "mono" }, hk.section) : null));
    const ls = hk.lines;
    // Pair each run of removed lines with the added run after it.
    const marks = new Map();
    for (let i = 0; i < ls.length; i++) {
      if (ls[i].k !== "-") continue;
      let d = i; while (d < ls.length && ls[d].k === "-") d++;
      let a = d; while (a < ls.length && ls[a].k === "+") a++;
      if (a - d === d - i) for (let k = 0; k < d - i; k++) { const w = wordDiff(ls[i + k].t, ls[d + k].t); if (w) { marks.set(ls[i + k], w); marks.set(ls[d + k], w); } }
      i = a - 1;
    }
    for (const l of ls) {
      const side = l.k === "-" ? "old" : "new", no = l.k === "-" ? l.o : l.n;
      const btn = h("button", { class: "rv-ln", type: "button", tabindex: firstBtn ? "0" : "-1", "data-side": side, "data-no": String(no), "aria-label": "Comment on " + (side === "old" ? "removed " : "") + "line " + no }, String(no));
      firstBtn = false;
      const w = marks.get(l);
      const text = w ? [l.t.slice(0, w[0]), h("mark", {}, l.t.slice(w[0], l.t.length - w[1])), l.t.slice(l.t.length - w[1])] : l.t || " ";
      const row = h("div", { class: "rv-l" + (l.k === "+" ? " add" : l.k === "-" ? " del" : "") }, btn, h("span", { class: "rv-sg", "aria-hidden": "true" }, l.k === "-" ? "−" : l.k), h("span", { class: "rv-tx" }, text));
      row.line = l;
      e.rows.set((side === "old" ? "o" : "n") + no, row);
      code.append(row);
      if (l.n) last = l.n;
    }
  });
  if (f.cut) code.append(h("div", { class: "rv-gap" }, h("span", {}, "The rest of this file is not shown: it is too long.")));
  out.push(code);
  e.code = code;
  e.body.replaceChildren(...out);
  placeComments(R, e);
}

// ----- comments -----

// placeComments puts your comments under their lines. After the agent
// changed the file, a comment follows its line to where it is now; one whose
// line is gone stays at the top of the file and says so.
function placeComments(R, e) {
  for (const c of R.comments.filter((x) => x.path === e.f.path)) {
    c.lost = false;
    if (!c.line) { e.body.prepend(commentCard(R, c)); continue; }
    const k = c.side === "old" ? "o" : "n";
    const lastCode = (c.code || "").split("\n").pop();
    const same = (row) => row && (!c.code || row.line.t.trim() === lastCode.trim());
    let row = e.rows.get(k + c.line);
    if (!same(row)) {
      const near = [...e.rows.entries()].filter(([x, r]) => x[0] === k && lastCode.trim() && same(r)).map(([x]) => Number(x.slice(1))).sort((a, b) => Math.abs(a - c.line) - Math.abs(b - c.line))[0];
      if (near) { const by = near - c.line; c.line = near; if (c.from) c.from = Math.max(1, c.from + by); row = e.rows.get(k + near); rvSave(R); } else row = null;
    }
    const card = commentCard(R, c);
    if (row) after(row, card);
    else { c.lost = true; card.classList.add("lost"); e.body.prepend(card); }
  }
}
// Under the line, and under comments already there.
function after(row, el) { let at = row; while (at.nextElementSibling && at.nextElementSibling.classList.contains("rv-c")) at = at.nextElementSibling; at.after(el); }

function commentCard(R, c) {
  const card = h("div", { class: "rv-c" + (c.lost ? " lost" : "") },
    h("div", { class: "rv-ctop" }, h("b", {}, "You"), h("span", { class: "meta" }, c.line ? (c.side === "old" ? "on removed line " : c.from && c.from < c.line ? "on lines " + c.from + " to " : "on line ") + c.line : "on the file"),
      c.lost ? h("span", { class: "meta" }, "· this line is not in the changes shown") : null, h("span", { class: "grow" }),
      h("button", { class: "linkish", type: "button", onclick: () => { const e = R.files.get(c.path); if (e) editComment(R, e, c, card); } }, "Edit"),
      h("button", { class: "linkish", type: "button", onclick: () => { R.comments = R.comments.filter((x) => x !== c); rvSave(R); card.remove(); rvTally(R); } }, "Delete")),
    h("div", { class: "rv-ctext" }, c.text));
  return card;
}

// editComment opens the box for a new comment (c not in R.comments yet) or
// for one you wrote.
function editComment(R, e, c, card) {
  if (R.edit) { if (R.edit.value().trim()) R.edit.save(); else R.edit.close(); }
  const isNew = !R.comments.includes(c);
  const ta = h("textarea", { rows: "2", "aria-label": "Comment", placeholder: c.line ? "What should change here? " : "What should change in this file?" });
  ta.value = c.text || "";
  const marked = [];
  if (c.line && e.rows) for (let n = c.from || c.line; n <= c.line; n++) { const r = e.rows.get((c.side === "old" ? "o" : "n") + n); if (r) { r.classList.add("on"); marked.push(r); } }
  const done = () => { for (const r of marked) r.classList.remove("on"); box.remove(); R.edit = null; };
  const close = () => { done(); if (!isNew && card) card.hidden = false; const b = marked.length && marked[marked.length - 1].querySelector(".rv-ln"); if (b) b.focus({ preventScroll: true }); };
  const save = () => {
    const text = ta.value.trim();
    if (!text) { ta.focus(); return; }
    c.text = text;
    if (isNew) R.comments.push(c);
    const at = box.previousElementSibling;
    const made = commentCard(R, c);
    box.after(made);
    if (card) card.remove();
    done(); rvSave(R); rvTally(R);
    if (at) { const b = at.querySelector && at.querySelector(".rv-ln"); if (b) b.focus({ preventScroll: true }); }
  };
  const box = h("div", { class: "rv-c rv-edit" }, ta, h("div", { class: "rv-cacts" },
    h("span", { class: "meta" }, c.line ? (c.from && c.from < c.line ? "Lines " + c.from + " to " + c.line : (c.side === "old" ? "Removed line " : "Line ") + c.line + " · Shift-click another line for a range") : "The whole file"), h("span", { class: "grow" }),
    h("button", { class: "btn small", type: "button", onclick: close }, "Cancel"), h("button", { class: "btn small btn-p", type: "button", onclick: save }, isNew ? "Add comment" : "Save")));
  ta.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape") { ev.preventDefault(); ev.stopPropagation(); close(); }
    if (ev.key === "Enter" && (ev.metaKey || ev.ctrlKey)) { ev.preventDefault(); save(); }
  });
  R.edit = { value: () => ta.value, save, close, e, c, isNew };
  const row = c.line && e.rows && e.rows.get((c.side === "old" ? "o" : "n") + c.line);
  if (card) { card.hidden = true; card.after(box); } else if (row) after(row, box); else e.body.prepend(box);
  ta.focus();
  const r = box.getBoundingClientRect(), m = R.main.getBoundingClientRect();
  if (r.bottom > m.bottom || r.top < m.top) box.scrollIntoView({ block: "center" });
}

// Clicking a line (its number, or the + beside it) comments on it. Shift
// and click takes the lines in between too.
$("modal").addEventListener("click", (ev) => {
  const btn = ev.target.closest && ev.target.closest(".rv-l .rv-ln");
  const R = review;
  if (!btn || !R) return;
  const card = btn.closest(".rv-card"), e = [...R.files.values()].find((x) => x.card === card);
  if (!e) return;
  const side = btn.dataset.side, no = Number(btn.dataset.no);
  let from = no, to = no, text = "";
  const ed = R.edit;
  if (ev.shiftKey && ed && ed.isNew && ed.e === e && (ed.c.side || "new") === side && ed.c.line) {
    from = Math.min(ed.c.from || ed.c.line, no); to = Math.max(ed.c.line, no); text = ed.value(); ed.close();
  }
  const code = [];
  for (let n = from; n <= to; n++) { const r = e.rows.get((side === "old" ? "o" : "n") + n); if (r) code.push(r.line.t); }
  editComment(R, e, { path: e.f.path, side, from: from < to ? from : 0, line: to, code: code.join("\n"), text });
});
// Up and down move along a file's lines; Tab leaves them.
$("modal").addEventListener("keydown", (ev) => {
  const btn = ev.target.closest && ev.target.closest(".rv-l .rv-ln");
  if (!btn || (ev.key !== "ArrowDown" && ev.key !== "ArrowUp")) return;
  let row = btn.closest(".rv-l");
  do { row = ev.key === "ArrowDown" ? row.nextElementSibling : row.previousElementSibling; } while (row && !row.classList.contains("rv-l"));
  if (!row) return;
  ev.preventDefault();
  const to = row.querySelector(".rv-ln");
  btn.tabIndex = -1; to.tabIndex = 0; to.focus();
});
