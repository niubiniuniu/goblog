// 在页面渲染前应用主题，避免闪烁（CSP 不允许内联脚本，所以单独放一个文件）
(function () {
  var root = document.documentElement;
  root.classList.add('js');
  try {
    var t = localStorage.getItem('goblog-theme');
    if (t === 'light' || t === 'dark') root.setAttribute('data-theme', t);
  } catch (e) { /* 隐私模式下可能不可用 */ }
})();
