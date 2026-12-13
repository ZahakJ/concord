// The splash's colours, before the first paint: see index.html. Read from the
// device's page storage, which anyone at this computer can write, so each
// value is taken only in the one shape it may have (lib/pagestore.js).
(function () {
  try {
    var boot = document.getElementById("boot");
    var hex = /^#[0-9a-f]{6}$/;
    var bg = localStorage.getItem("concord.bootBg") || "";
    var fg = localStorage.getItem("concord.bootFg") || "";
    if (!hex.test(bg)) {
      bg = "";
      var t = localStorage.getItem("concord.look.theme") || "dark";
      var light = t === "light" || (t === "system" && matchMedia("(prefers-color-scheme: light)").matches);
      if (light) {
        bg = "#f5f3ee";
        fg = "#0c7368";
      }
    }
    if (bg) boot.style.background = bg;
    if (hex.test(fg)) boot.querySelector("svg").style.color = fg;
  } catch (e) {
    /* storage blocked: the dark splash it always was */
  }
})();
