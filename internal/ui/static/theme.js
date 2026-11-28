// Sets the theme before the page paints: your last choice, otherwise the
// system's light or dark setting.
(function () {
  let t = null;
  try { t = localStorage.getItem("orbyte.theme"); } catch (e) { /* storage unavailable */ }
  if (t !== "light" && t !== "dark") {
    t = window.matchMedia && window.matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark";
  }
  document.documentElement.setAttribute("data-theme", t);
})();
