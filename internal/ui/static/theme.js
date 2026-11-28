// Sets the theme before the page paints: your last choice, otherwise the
// system's light or dark setting. In the ORBYTE desktop app it also turns on
// the translucent look and tells the window which theme to match.
(function () {
  let t = null;
  try { t = localStorage.getItem("orbyte.theme"); } catch (e) { /* storage unavailable */ }
  if (t !== "light" && t !== "dark") {
    t = window.matchMedia && window.matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark";
  }
  const root = document.documentElement;
  root.setAttribute("data-theme", t);
  const app = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.orbyte;
  if (app) {
    let glass = "on";
    try { glass = localStorage.getItem("orbyte.translucent") || "on"; } catch (e) { /* storage unavailable */ }
    root.classList.add("desktop");
    if (glass !== "off") root.classList.add("glass");
    try { app.postMessage({ theme: t }); } catch (e) { /* older app */ }
  }
})();
