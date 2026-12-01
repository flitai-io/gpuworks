// Injected by the studio backend into the classic EvalScope index.html
// (`<script src=".../studio/classic-link.js" defer>`). Adds a
// floating "Eval Studio" button; no dependency on the classic UI's DOM.
(function () {
  if (window.__evalscopeStudioLink) return;
  window.__evalscopeStudioLink = true;

  // The app may be served below a path (/app/<name>/...): the studio is next to
  // this script, whose URL is <base>/studio/classic-link.js.
  var base = "";
  try {
    var own = new URL((document.currentScript && document.currentScript.src) || "", window.location.href).pathname;
    var at = own.lastIndexOf("/studio/classic-link.js");
    if (at > 0) base = own.slice(0, at);
  } catch {
    base = "";
  }

  function read(key) {
    try {
      return window.localStorage.getItem(key);
    } catch {
      return null;
    }
  }
  function lang() {
    var v = read("evalscope-locale") || read("evalscope-studio-locale") || navigator.language || "zh";
    return String(v).toLowerCase().indexOf("en") === 0 ? "en" : "zh";
  }

  function mount() {
    if (document.getElementById("evalscope-studio-link")) return;
    var l = lang();
    var a = document.createElement("a");
    a.id = "evalscope-studio-link";
    a.href = base + "/studio/?lang=" + l;
    a.textContent = l === "en" ? "New UI · Eval Studio" : "新版界面 · Eval Studio";
    a.title = l === "en" ? "Open Eval Studio" : "打开 Eval Studio";
    a.setAttribute(
      "style",
      [
        "position:fixed",
        "right:16px",
        "bottom:16px",
        "z-index:2147483000",
        "padding:8px 14px",
        "border-radius:4px",
        "background:#005bd4",
        "color:#fff",
        "font:14px/1.4 -apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC','Microsoft YaHei',sans-serif",
        "text-decoration:none",
        "box-shadow:0 4px 12px rgba(0,0,0,.18)",
      ].join(";"),
    );
    document.body.appendChild(a);
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", mount);
  else mount();
})();
