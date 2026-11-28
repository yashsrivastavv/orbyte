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
    root.classList.add("desktop");
    try { app.postMessage({ theme: t }); } catch (e) { /* older app */ }
  }
})();
