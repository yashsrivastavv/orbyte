// Sets the theme before the page paints: your last choice, else the system's.
(function () {
  var t = null;
  try { t = localStorage.getItem("orbyte.theme"); } catch (e) { /* private mode */ }
  if (t !== "light" && t !== "dark") t = window.matchMedia && matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark";
  document.documentElement.setAttribute("data-theme", t);
})();
