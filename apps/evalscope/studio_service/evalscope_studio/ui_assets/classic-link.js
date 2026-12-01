// Eval Studio entry on the classic EvalScope UI (fallback copy; the front-end build ships
// public/classic-link.js which takes precedence). Injected by evalscope-studio into the classic
// index.html; it does not depend on the classic DOM: one fixed button in the bottom-right corner.
(function () {
  if (window.__evalscopeStudioLink) return;
  window.__evalscopeStudioLink = true;
  // Served below a path, this script is <base>/studio/classic-link.js.
  var base = '';
  try {
    var own = new URL((document.currentScript && document.currentScript.src) || '', window.location.href).pathname;
    var at = own.lastIndexOf('/studio/classic-link.js');
    if (at > 0) base = own.slice(0, at);
  } catch (e) {
    base = '';
  }
  function lang() {
    try {
      var v = window.localStorage.getItem('evalscope-locale') || '';
      return v.indexOf('zh') === 0 ? 'zh' : v.indexOf('en') === 0 ? 'en' : '';
    } catch (e) {
      return '';
    }
  }
  function add() {
    var l = lang();
    var a = document.createElement('a');
    a.href = base + '/studio/' + (l ? '?lang=' + l : '');
    a.textContent = l === 'en' ? 'Eval Studio' : '新版界面 / Eval Studio';
    a.setAttribute('data-evalscope-studio-link', '1');
    a.style.cssText = 'position:fixed;right:16px;bottom:16px;z-index:2147483000;padding:8px 14px;' +
      'border-radius:18px;background:#1677ff;color:#fff;font:14px/1.4 system-ui,sans-serif;' +
      'text-decoration:none;box-shadow:0 2px 8px rgba(0,0,0,.25)';
    document.body.appendChild(a);
  }
  if (document.body) add();
  else document.addEventListener('DOMContentLoaded', add);
})();
