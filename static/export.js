// 导出页：改选项立即刷新；保存前确保图片全部加载完。
(function () {
  'use strict';
  var opts = document.getElementById('exportOpts');
  if (opts) {
    opts.addEventListener('change', function () { opts.submit(); });
  }

  // 正文图片默认懒加载，打印时屏幕外的图会是空白，这里改成立即加载
  var imgs = Array.prototype.slice.call(document.querySelectorAll('.x-doc img'));
  imgs.forEach(function (img) { img.loading = 'eager'; img.decoding = 'sync'; });

  function imagesReady(timeout) {
    var pending = imgs.filter(function (img) { return !img.complete; });
    if (!pending.length) return Promise.resolve();
    return new Promise(function (resolve) {
      var left = pending.length;
      var timer = setTimeout(resolve, timeout);
      pending.forEach(function (img) {
        var done = function () { if (--left === 0) { clearTimeout(timer); resolve(); } };
        img.addEventListener('load', done, { once: true });
        img.addEventListener('error', done, { once: true });
      });
    });
  }
  var fontsReady = function () { return document.fonts && document.fonts.ready ? document.fonts.ready : Promise.resolve(); };

  var dl = document.getElementById('downloadBtn');
  if (dl) dl.addEventListener('click', function () {
    var label = dl.textContent;
    dl.textContent = '正在生成…';
    dl.classList.add('is-busy');
    setTimeout(function () { dl.textContent = label; dl.classList.remove('is-busy'); }, 2500);
  });

  var btn = document.getElementById('printBtn');
  if (btn) btn.addEventListener('click', function () {
    var label = btn.textContent;
    btn.disabled = true;
    btn.textContent = '正在准备…';
    Promise.all([imagesReady(15000), fontsReady()]).then(function () {
      btn.disabled = false;
      btn.textContent = label;
      window.print();
    });
  });
  document.addEventListener('keydown', function (e) {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'p' && btn) {
      e.preventDefault();
      btn.click();
    }
  });
})();
