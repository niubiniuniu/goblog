// GoBlog 全站脚本：主题切换、确认弹窗、提示条、验证码方框
(function () {
  'use strict';
  var $ = function (sel, root) { return (root || document).querySelector(sel); };
  var $$ = function (sel, root) { return Array.prototype.slice.call((root || document).querySelectorAll(sel)); };

  /* ---------- 主题 ---------- */
  var themeBtn = $('#themeToggle');
  if (themeBtn) {
    themeBtn.addEventListener('click', function () {
      var root = document.documentElement;
      var current = root.getAttribute('data-theme') ||
        (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
      var next = current === 'dark' ? 'light' : 'dark';
      root.setAttribute('data-theme', next);
      try { localStorage.setItem('goblog-theme', next); } catch (e) { /* 忽略 */ }
    });
  }

  /* ---------- 提示条 ---------- */
  function toast(message, type, duration) {
    var box = $('#toastContainer');
    if (!box) return;
    var el = document.createElement('div');
    el.className = 'toast ' + (type || 'info');
    el.textContent = message;
    box.appendChild(el);
    while (box.children.length > 3) box.firstElementChild.remove();
    setTimeout(function () {
      el.classList.add('fade-out');
      setTimeout(function () { el.remove(); }, 220);
    }, duration || 2400);
  }
  window.goblogToast = toast;

  // 服务端的“已保存”等成功提示：改用提示条显示
  $$('[data-toast]').forEach(function (el) {
    toast(el.getAttribute('data-toast'), 'success');
    el.remove();
  });
  // 去掉地址栏里的 ?saved=1 之类，刷新时不再重复提示
  if (/[?&]ok=/.test(location.search) && history.replaceState) {
    var u = new URL(location.href);
    u.searchParams.delete('ok');
    history.replaceState(null, '', u.pathname + (u.search || '') + u.hash);
  }

  /* ---------- 确认弹窗（替代浏览器自带的 confirm） ---------- */
  function confirmDialog(opts) {
    return new Promise(function (resolve) {
      var prevFocus = document.activeElement;
      var overlay = document.createElement('div');
      overlay.className = 'modal-overlay';
      overlay.innerHTML =
        '<div class="modal" role="dialog" aria-modal="true" aria-labelledby="modalTitle">' +
        '<h2 class="modal-title" id="modalTitle"></h2><p class="modal-body"></p>' +
        '<div class="modal-actions"><button type="button" class="btn btn-secondary" data-v="0">取消</button>' +
        '<button type="button" class="btn" data-v="1"></button></div></div>';
      $('.modal-title', overlay).textContent = opts.title || '请确认';
      $('.modal-body', overlay).textContent = opts.message || '';
      var ok = $('[data-v="1"]', overlay);
      ok.textContent = opts.okLabel || '确定';
      ok.classList.add(opts.danger ? 'btn-danger' : 'btn-primary');

      var done = false;
      function close(v) {
        if (done) return;
        done = true;
        document.removeEventListener('keydown', onKey, true);
        overlay.remove();
        if (prevFocus && prevFocus.focus) prevFocus.focus();
        resolve(v);
      }
      function onKey(e) {
        if (e.key === 'Escape') { e.preventDefault(); close(false); }
        if (e.key === 'Tab') { // 焦点留在弹窗里
          var f = $$('button', overlay);
          var i = f.indexOf(document.activeElement);
          e.preventDefault();
          f[(i + (e.shiftKey ? -1 : 1) + f.length) % f.length].focus();
        }
      }
      document.addEventListener('keydown', onKey, true);
      overlay.addEventListener('mousedown', function (e) { if (e.target === overlay) close(false); });
      $$('[data-v]', overlay).forEach(function (b) {
        b.addEventListener('click', function () { close(b.getAttribute('data-v') === '1'); });
      });
      ($('#modalRoot') || document.body).appendChild(overlay);
      ($('[data-v="' + (opts.danger ? '0' : '1') + '"]', overlay)).focus();
    });
  }
  window.goblogConfirm = confirmDialog;

  // 主动退出登录时，不把没保存的草稿留在这个浏览器里
  function clearDrafts() {
    ['localStorage', 'sessionStorage'].forEach(function (name) {
      try {
        Object.keys(window[name]).forEach(function (k) { if (k.indexOf('goblog.draft.') === 0) window[name].removeItem(k); });
      } catch (e) { /* 忽略 */ }
    });
  }

  // 用事件委托：之后动态插入页面的表单（例如实时刷新的附件列表）也能弹出确认
  document.addEventListener('submit', function (e) {
    var form = e.target;
    if (!form.matches || !form.matches('form[data-confirm]') || form.dataset.confirmed) return;
    e.preventDefault();
    confirmDialog({
      title: form.dataset.confirmTitle,
      message: form.dataset.confirm,
      okLabel: form.dataset.confirmOk,
      danger: form.hasAttribute('data-danger')
    }).then(function (yes) {
      if (!yes) return;
      form.dataset.confirmed = '1';
      if (form.getAttribute('action') === '/logout') clearDrafts();
      form.submit();
    });
  });

  /* ---------- 登录验证码：6 个方框，填满自动登录 ---------- */
  var codeInput = $('#loginCode');
  if (codeInput) {
    var wrap = codeInput.closest('.code-wrap');
    var boxes = $$('.code-boxes span', wrap);
    var form = codeInput.form;
    var paint = function () {
      var v = codeInput.value;
      boxes.forEach(function (box, i) {
        box.textContent = v[i] || '';
        box.classList.toggle('is-filled', i < v.length);
        box.classList.toggle('is-active', i === Math.min(v.length, 5));
      });
    };
    codeInput.addEventListener('focus', function () { wrap.classList.add('is-focus'); paint(); });
    codeInput.addEventListener('blur', function () { wrap.classList.remove('is-focus'); });
    codeInput.addEventListener('input', function () {
      var digits = codeInput.value.replace(/[０-９]/g, function (c) { return String.fromCharCode(c.charCodeAt(0) - 0xFEE0); })
        .replace(/\D/g, '').slice(0, 6);
      if (digits !== codeInput.value) codeInput.value = digits;
      wrap.classList.remove('is-error');
      paint();
      if (digits.length === 6 && !form.dataset.sent) {
        form.dataset.sent = '1';
        var btn = $('button[type=submit]', form);
        if (btn) { btn.disabled = true; btn.textContent = '正在登录…'; }
        form.submit();
      }
    });
    paint();
    if (document.activeElement === codeInput) wrap.classList.add('is-focus');
  }

  // 头像：选好图片后直接上传
  var avatarInput = $('#avatarInput');
  if (avatarInput) {
    avatarInput.addEventListener('change', function () {
      if (!avatarInput.files.length) return;
      if (avatarInput.files[0].size > 10 * 1024 * 1024) { toast('图片太大了，请选 10MB 以内的', 'error', 3200); return; }
      avatarInput.closest('label').classList.add('is-busy');
      avatarInput.closest('label').firstChild.textContent = '正在上传…';
      avatarInput.form.submit();
    });
  }

  // 分类改名：名称没变时“改名”按钮不可点
  $$('.cat-rename').forEach(function (f) {
    var input = $('input[name=name]', f);
    var btn = $('button', f);
    var sync = function () { btn.disabled = input.value.trim() === input.dataset.original; };
    input.addEventListener('input', sync);
    if (!input.hasAttribute('autofocus')) sync();
  });

  // 导出 PDF：用 fetch 下载，生成期间按钮显示进度，出错时给出提示
  var pdfBusy = false;
  function fileNameFrom(res, fallback) {
    var cd = res.headers.get('Content-Disposition') || '';
    var m = /filename\*=UTF-8''([^;]+)/i.exec(cd);
    if (m) {
      try { return decodeURIComponent(m[1]); } catch (e) { /* 忽略 */ }
    }
    return fallback;
  }
  function downloadPDF(url, btn) {
    if (pdfBusy) { toast('正在生成上一个 PDF，请稍候', 'info'); return; }
    pdfBusy = true;
    var label = btn ? btn.textContent : '';
    if (btn) { btn.textContent = '正在生成…'; btn.setAttribute('aria-busy', 'true'); btn.classList.add('is-busy'); }
    fetch(url, { credentials: 'same-origin' })
      .then(function (res) {
        var type = res.headers.get('Content-Type') || '';
        if (res.ok && type.indexOf('application/pdf') === 0) {
          var name = fileNameFrom(res, '文章.pdf');
          return res.blob().then(function (b) { return { blob: b, name: name }; });
        }
        if (res.redirected || res.status === 401) throw new Error('登录已过期，请刷新页面后重新登录');
        return res.text().then(function (t) {
          throw new Error((t || '').trim().slice(0, 200) || '导出失败（' + res.status + '）');
        });
      })
      .then(function (r) {
        var a = document.createElement('a');
        a.href = URL.createObjectURL(r.blob);
        a.download = r.name;
        document.body.appendChild(a);
        a.click();
        setTimeout(function () { URL.revokeObjectURL(a.href); a.remove(); }, 4000);
        toast('已导出“' + r.name + '”', 'success');
      })
      .catch(function (err) { toast(err.message || '导出失败，请重试', 'error', 6000); })
      .then(function () {
        pdfBusy = false;
        if (btn) { btn.textContent = label; btn.removeAttribute('aria-busy'); btn.classList.remove('is-busy'); }
      });
  }
  window.goblogDownloadPDF = downloadPDF;
  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('a[data-pdf]');
    if (!a || e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0) return;
    e.preventDefault();
    downloadPDF(a.href, a);
  });

  // ---------- 评论 ----------
  (function () {
    var form = document.getElementById('comment-form');
    if (!form) return;
    var home = document.createComment('comment-form-home'); // 记住表单原来的位置
    form.parentNode.insertBefore(home, form);
    var parent = document.getElementById('cParent'), replying = document.getElementById('cReplying');
    var replyName = document.getElementById('cReplyName'), cancel = document.getElementById('cCancel');
    var content = document.getElementById('cContent'), count = document.getElementById('cCount');
    var fields = ['cName', 'cEmail', 'cURL'];
    var KEY = 'goblog.commenter';
    // 记住访客的昵称、邮箱、网址（只存在这台设备的浏览器里）
    try {
      var saved = JSON.parse(localStorage.getItem(KEY) || 'null');
      if (saved) fields.forEach(function (id, i) {
        var el = document.getElementById(id);
        if (el && !el.value && saved[i]) el.value = saved[i];
      });
    } catch (e) { /* 浏览器不允许存储时忽略 */ }

    function moveTo(item, id, name) {
      item.parentNode.insertBefore(form, item.nextSibling);
      parent.value = id;
      replyName.textContent = name;
      replying.hidden = false;
      content.focus();
    }
    function reset() {
      home.parentNode.insertBefore(form, home.nextSibling);
      parent.value = '';
      replying.hidden = true;
    }
    document.addEventListener('click', function (e) {
      var a = e.target.closest && e.target.closest('[data-reply]');
      if (!a) return;
      e.preventDefault();
      moveTo(a.closest('.c-item'), a.getAttribute('data-reply'), a.getAttribute('data-name'));
    });
    if (cancel) cancel.addEventListener('click', function (e) { e.preventDefault(); reset(); content.focus(); });
    // 回复的是待审核评论或页面直接带了 ?reply=：把表单放到那条评论下面
    if (parent.value) {
      var target = document.getElementById('comment-' + parent.value);
      if (target) target.parentNode.insertBefore(form, target.nextSibling);
    }

    var max = parseInt(content.getAttribute('maxlength'), 10) || 2000;
    function upd() {
      var n = Array.from(content.value).length;
      count.textContent = n ? n + ' / ' + max : '';
      count.classList.toggle('is-over', n > max);
    }
    content.addEventListener('input', upd);
    upd();
    content.addEventListener('keydown', function (e) {
      if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') { e.preventDefault(); form.requestSubmit ? form.requestSubmit() : form.submit(); }
    });
    form.addEventListener('submit', function () {
      try {
        localStorage.setItem(KEY, JSON.stringify(fields.map(function (id) {
          var el = document.getElementById(id);
          return el ? el.value.trim() : '';
        })));
      } catch (e) { /* 忽略 */ }
    });
  })();

  /* ---------- 复制到剪贴板（非 HTTPS 下退回到 execCommand） ---------- */
  function copy(text) {
    if (navigator.clipboard && window.isSecureContext) {
      return navigator.clipboard.writeText(text).catch(function () { return legacyCopy(text); });
    }
    return legacyCopy(text);
  }
  function legacyCopy(text) {
    return new Promise(function (resolve, reject) {
      var t = document.createElement('textarea');
      t.value = text;
      t.setAttribute('readonly', '');
      t.className = 'clip-helper';
      document.body.appendChild(t);
      var prev = document.activeElement;
      t.select();
      var ok = false;
      try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
      t.remove();
      if (prev && prev.focus) prev.focus({ preventScroll: true });
      if (ok) resolve(); else reject(new Error('copy failed'));
    });
  }
  window.goblogCopy = copy;

  /* ---------- 图片全屏预览 ----------
     goblogLightbox([{src, name, size, date, link, md}], 起始序号)
     ← → 切换，Esc 关闭，点图片或按空格在“适合屏幕 / 原始大小”之间切换，放大后可以拖动；
     手机上左右滑动切换、双击放大。 */
  var LB_ICON = {
    zoom: '<path d="M10.5 4.5a6 6 0 1 0 0 12 6 6 0 0 0 0-12zM15 15l5 5M8 10.5h5M10.5 8v5" />',
    fit: '<path d="M10.5 4.5a6 6 0 1 0 0 12 6 6 0 0 0 0-12zM15 15l5 5M8 10.5h5" />',
    link: '<path d="M10 14a4.5 4.5 0 0 0 6.4 0l3-3a4.5 4.5 0 0 0-6.4-6.4l-1 1M14 10a4.5 4.5 0 0 0-6.4 0l-3 3a4.5 4.5 0 0 0 6.4 6.4l1-1" />',
    down: '<path d="M12 4v11M7.5 10.5 12 15l4.5-4.5M5 19.5h14" />',
    open: '<path d="M14 4.5h5.5V10M19.5 4.5 11 13M18 14v4a1.5 1.5 0 0 1-1.5 1.5H6A1.5 1.5 0 0 1 4.5 18V7.5A1.5 1.5 0 0 1 6 6h4" />',
    close: '<path d="M6 6l12 12M18 6 6 18" />',
    prev: '<path d="M14.5 5.5 8 12l6.5 6.5" />',
    next: '<path d="M9.5 5.5 16 12l-6.5 6.5" />'
  };
  function lbSvg(k) {
    return '<svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">' + LB_ICON[k] + '</svg>';
  }
  function lightbox(items, start) {
    if (!items || !items.length || $('.lb')) return;
    var idx = Math.min(Math.max(start || 0, 0), items.length - 1);
    var prevFocus = document.activeElement;
    var zoomed = false;
    var el = document.createElement('div');
    el.className = 'lb';
    el.setAttribute('role', 'dialog');
    el.setAttribute('aria-modal', 'true');
    el.setAttribute('aria-label', '图片预览');
    el.innerHTML =
      '<div class="lb-top">' +
        '<div class="lb-info"><div class="lb-name"></div><div class="lb-meta"><span class="lb-size"></span><span class="lb-date"></span><span class="lb-dim"></span></div></div>' +
        '<div class="lb-actions">' +
          '<button type="button" class="lb-btn" data-act="zoom" title="原始大小（空格）" aria-label="原始大小">' + lbSvg('zoom') + '</button>' +
          '<button type="button" class="lb-btn" data-act="link" title="复制链接" aria-label="复制链接">' + lbSvg('link') + '</button>' +
          '<a class="lb-btn" data-act="open" target="_blank" rel="noopener" title="在新标签页打开" aria-label="在新标签页打开">' + lbSvg('open') + '</a>' +
          '<a class="lb-btn" data-act="down" download title="下载" aria-label="下载">' + lbSvg('down') + '</a>' +
          '<button type="button" class="lb-btn" data-act="close" title="关闭（Esc）" aria-label="关闭">' + lbSvg('close') + '</button>' +
        '</div>' +
      '</div>' +
      '<div class="lb-stage"><img class="lb-img" alt="" draggable="false"><div class="lb-spin" aria-hidden="true"></div><p class="lb-err" hidden>图片加载失败</p></div>' +
      '<button type="button" class="lb-nav lb-prev" data-act="prev" title="上一张（←）" aria-label="上一张">' + lbSvg('prev') + '</button>' +
      '<button type="button" class="lb-nav lb-next" data-act="next" title="下一张（→）" aria-label="下一张">' + lbSvg('next') + '</button>' +
      '<div class="lb-count" aria-live="polite"></div>';
    var stage = $('.lb-stage', el), img = $('.lb-img', el), spin = $('.lb-spin', el), err = $('.lb-err', el);
    var zoomBtn = $('[data-act=zoom]', el);
    var multi = items.length > 1;
    $('.lb-prev', el).hidden = !multi;
    $('.lb-next', el).hidden = !multi;
    $('.lb-count', el).hidden = !multi;

    function setZoom(on, cx, cy) {
      var canZoom = img.naturalWidth > stage.clientWidth || img.naturalHeight > stage.clientHeight;
      if (on && !canZoom) on = false;
      var r = img.getBoundingClientRect(); // 放大前的位置，用来算点击点在图片上的比例
      zoomed = on;
      el.classList.toggle('is-zoomed', on);
      zoomBtn.innerHTML = lbSvg(on ? 'fit' : 'zoom');
      zoomBtn.title = on ? '适合屏幕（空格）' : '原始大小（空格）';
      zoomBtn.disabled = !canZoom && !on;
      if (on) {
        // 以点击的位置为中心放大
        var fx = cx === undefined ? 0.5 : (cx - r.left) / r.width, fy = cy === undefined ? 0.5 : (cy - r.top) / r.height;
        requestAnimationFrame(function () {
          stage.scrollLeft = img.offsetWidth * fx - stage.clientWidth / 2 + img.offsetLeft;
          stage.scrollTop = img.offsetHeight * fy - stage.clientHeight / 2 + img.offsetTop;
        });
      } else {
        stage.scrollLeft = 0; stage.scrollTop = 0;
      }
    }
    function show(i) {
      idx = (i + items.length) % items.length;
      var it = items[idx];
      zoomed = false;
      el.classList.remove('is-zoomed', 'is-ready');
      err.hidden = true;
      spin.hidden = false;
      img.removeAttribute('src');
      img.alt = it.name || '';
      $('.lb-name', el).textContent = it.name || '';
      $('.lb-size', el).textContent = it.size || '';
      $('.lb-date', el).textContent = it.date || '';
      $('.lb-dim', el).textContent = '';
      $('.lb-count', el).textContent = (idx + 1) + ' / ' + items.length;
      $('[data-act=down]', el).href = it.src;
      $('[data-act=open]', el).href = it.src;
      $('[data-act=link]', el).hidden = !it.link;
      img.onload = function () {
        spin.hidden = true;
        el.classList.add('is-ready');
        $('.lb-dim', el).textContent = img.naturalWidth + ' × ' + img.naturalHeight;
        setZoom(false);
      };
      img.onerror = function () { spin.hidden = true; err.hidden = false; };
      img.src = it.src;
      // 预加载前后两张
      [idx + 1, idx - 1].forEach(function (k) {
        var n = items[(k + items.length) % items.length];
        if (n && n !== it) { var pre = new Image(); pre.src = n.src; }
      });
    }
    function close() {
      document.removeEventListener('keydown', onKey, true);
      el.classList.add('is-closing');
      document.documentElement.classList.remove('lb-open');
      setTimeout(function () { el.remove(); }, 160);
      if (prevFocus && prevFocus.focus) prevFocus.focus({ preventScroll: true });
    }
    function onKey(e) {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); if (zoomed) setZoom(false); else close(); }
      else if (e.key === 'ArrowLeft' && multi && !zoomed) { e.preventDefault(); show(idx - 1); }
      else if (e.key === 'ArrowRight' && multi && !zoomed) { e.preventDefault(); show(idx + 1); }
      else if (e.key === ' ' || e.key === 'Spacebar') { if (document.activeElement && document.activeElement.nodeName === 'BUTTON' && document.activeElement !== zoomBtn) return; e.preventDefault(); setZoom(!zoomed); }
      else if (e.key === 'Tab') { // 焦点留在预览里
        var f = $$('.lb-btn:not([hidden]):not(:disabled), .lb-nav:not([hidden])', el);
        var k = f.indexOf(document.activeElement);
        e.preventDefault();
        f[(k + (e.shiftKey ? -1 : 1) + f.length) % f.length].focus();
      }
    }
    el.addEventListener('click', function (e) {
      var b = e.target.closest('[data-act]');
      if (b) {
        var act = b.getAttribute('data-act');
        if (act === 'close') close();
        else if (act === 'prev') show(idx - 1);
        else if (act === 'next') show(idx + 1);
        else if (act === 'zoom') setZoom(!zoomed);
        else if (act === 'link') {
          copy(items[idx].link).then(function () { toast('已复制链接', 'success'); }, function () { toast('复制失败', 'error'); });
        }
        return;
      }
      if (e.target === stage || e.target === el) close(); // 点空白处关闭
    });
    // 点图片放大 / 还原；放大后拖动查看
    var drag = null, moved = false;
    img.addEventListener('mousedown', function (e) {
      if (e.button !== 0) return;
      e.preventDefault();
      moved = false;
      drag = zoomed ? { x: e.clientX, y: e.clientY, l: stage.scrollLeft, t: stage.scrollTop } : null;
    });
    window.addEventListener('mousemove', function (e) {
      if (!drag) return;
      var dx = e.clientX - drag.x, dy = e.clientY - drag.y;
      if (Math.abs(dx) + Math.abs(dy) > 3) { moved = true; el.classList.add('is-dragging'); }
      stage.scrollLeft = drag.l - dx; stage.scrollTop = drag.t - dy;
    });
    window.addEventListener('mouseup', function () { drag = null; el.classList.remove('is-dragging'); });
    img.addEventListener('click', function (e) {
      if (moved) { moved = false; return; }
      setZoom(!zoomed, e.clientX, e.clientY);
    });
    // 触摸：左右滑动切换，双击放大
    var touch = null, lastTap = 0;
    stage.addEventListener('touchstart', function (e) {
      if (e.touches.length !== 1) { touch = null; return; }
      touch = { x: e.touches[0].clientX, y: e.touches[0].clientY, t: Date.now() };
    }, { passive: true });
    stage.addEventListener('touchend', function (e) {
      if (!touch) return;
      var t = e.changedTouches[0], dx = t.clientX - touch.x, dy = t.clientY - touch.y;
      if (!zoomed && multi && Math.abs(dx) > 50 && Math.abs(dx) > Math.abs(dy) * 1.5 && Date.now() - touch.t < 600) {
        show(idx + (dx < 0 ? 1 : -1));
      } else if (Math.abs(dx) < 10 && Math.abs(dy) < 10) {
        var now = Date.now();
        if (now - lastTap < 300 && e.target === img) { e.preventDefault(); setZoom(!zoomed, t.clientX, t.clientY); lastTap = 0; }
        else lastTap = now;
      }
      touch = null;
    });
    window.addEventListener('resize', function () { if (!zoomed && el.isConnected) setZoom(false); });

    document.body.appendChild(el);
    document.documentElement.classList.add('lb-open');
    document.addEventListener('keydown', onKey, true);
    show(idx);
    $('[data-act=close]', el).focus({ preventScroll: true });
  }
  window.goblogLightbox = lightbox;

  /* ---------- 文章里的代码块：语言标签 + 一键复制 ---------- */
  var LANG_NAMES = { go: 'Go', golang: 'Go', js: 'JavaScript', javascript: 'JavaScript', ts: 'TypeScript', typescript: 'TypeScript',
    python: 'Python', py: 'Python', bash: 'Shell', sh: 'Shell', shell: 'Shell', zsh: 'Shell', powershell: 'PowerShell', ps1: 'PowerShell',
    bat: 'CMD', cmd: 'CMD', json: 'JSON', yaml: 'YAML', yml: 'YAML', toml: 'TOML', ini: 'INI', html: 'HTML', css: 'CSS', sql: 'SQL',
    java: 'Java', c: 'C', cpp: 'C++', 'c++': 'C++', csharp: 'C#', cs: 'C#', rust: 'Rust', rs: 'Rust', php: 'PHP', kotlin: 'Kotlin',
    swift: 'Swift', dockerfile: 'Dockerfile', docker: 'Dockerfile', nginx: 'Nginx', xml: 'XML', markdown: 'Markdown', md: 'Markdown', diff: 'Diff' };
  var COPY_ICON = '<svg viewBox="0 0 24 24" width="15" height="15" aria-hidden="true"><rect x="8.5" y="8.5" width="11" height="11" rx="2.5" fill="none" stroke="currentColor" stroke-width="1.9"/><path d="M15.5 8.5V6.5a2 2 0 0 0-2-2h-7a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h2" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round"/></svg>';
  var DONE_ICON = '<svg viewBox="0 0 24 24" width="15" height="15" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>';
  $$('.prose pre').forEach(function (pre) {
    if (pre.closest('[contenteditable]') || pre.parentNode.classList.contains('code-box')) return;
    var code = pre.querySelector('code');
    var m = code && /(?:^|\s)language-(\S+)/.exec(code.className);
    var lang = m ? m[1] : '';
    var box = document.createElement('div');
    box.className = 'code-box';
    var head = document.createElement('div');
    head.className = 'code-head';
    var label = document.createElement('span');
    label.className = 'code-lang';
    label.textContent = lang ? (LANG_NAMES[lang.toLowerCase()] || lang) : '代码';
    var btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'copy-code';
    btn.innerHTML = COPY_ICON + '<span>复制代码</span>';
    btn.setAttribute('aria-label', '复制这段代码');
    head.appendChild(label);
    head.appendChild(btn);
    pre.parentNode.insertBefore(box, pre);
    box.appendChild(head);
    box.appendChild(pre);
    var timer = null;
    btn.addEventListener('click', function () {
      copy((code || pre).textContent).then(function () {
        btn.classList.add('is-done');
        btn.innerHTML = DONE_ICON + '<span>已复制</span>';
        clearTimeout(timer);
        timer = setTimeout(function () { btn.classList.remove('is-done'); btn.innerHTML = COPY_ICON + '<span>复制代码</span>'; }, 1800);
      }, function () { toast('复制失败，请手动选中复制', 'error'); });
    });
  });

  // 表单提交时按钮显示“处理中”，防止重复点击
  $$('form').forEach(function (f) {
    if (f.id === 'editor-form' || f.hasAttribute('data-confirm') || f.hasAttribute('data-nobusy') || f.id === 'restoreForm') return;
    f.addEventListener('submit', function (e) {
      var btn = (e.submitter && e.submitter.classList.contains('btn')) ? e.submitter : $('button[type=submit].btn', f);
      if (!btn || btn.hasAttribute('data-nobusy')) return; // 比如“直接下载”：页面不会跳转
      setTimeout(function () {
        btn.disabled = true;
        if (btn.dataset.busy) btn.textContent = btn.dataset.busy;
      }, 0);
    });
  });
})();
