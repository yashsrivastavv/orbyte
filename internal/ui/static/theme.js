// Sets the theme before the page paints: your last choice, otherwise the
// system's light or dark setting. In the Orbyte desktop app it also turns on
// the translucent look and tells the window which theme to match.
(function () {
  // Themes beyond Light and Dark, and the base each sits on (app.css).
  const BASE = {"graphite": "dark", "midnight": "dark", "nord": "dark", "dracula": "dark", "mocha": "dark", "solarized-dark": "dark", "paper": "light", "solarized-light": "light", "latte": "light"};
  let t = null, pal = null;
  try { t = localStorage.getItem("orbyte.theme"); } catch (e) { /* storage unavailable */ }
  if (BASE[t]) { pal = t; t = BASE[t]; }
  if (t !== "light" && t !== "dark") {
    t = window.matchMedia && window.matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark";
  }
  const root = document.documentElement;
  root.setAttribute("data-theme", t);
  if (pal) root.setAttribute("data-palette", pal);
  try { if (localStorage.getItem("orbyte.motion") === "off") root.classList.add("no-motion"); } catch (e) { /* storage unavailable */ }
  const app = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.orbyte;
  if (app) {
    let glass = "on";
    try { glass = localStorage.getItem("orbyte.translucent") || "on"; } catch (e) { /* storage unavailable */ }
    // The Windows app has an ordinary title bar: no room to leave for
    // window buttons, and nothing behind the page to see through to.
    if (window.orbyteTitleBar) glass = "off"; else root.classList.add("desktop");
    if (glass !== "off") root.classList.add("glass");
    try { app.postMessage({ theme: t }); } catch (e) { /* older app */ }
    // The web view's own menu (Reload, Back) does not belong in an app;
    // keep right-click for copy and paste in text.
    document.addEventListener("contextmenu", (e) => {
      const el = e.target instanceof Element ? e.target : null;
      const editable = el && el.closest("input, textarea, [contenteditable]");
      const selected = String(window.getSelection ? window.getSelection() : "").trim() !== "";
      if (!editable && !selected) e.preventDefault();
    });
  }
})();
