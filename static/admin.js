// GoBlog 后台脚本：文件上传（编辑器 / 附件页）、编辑器预览、Ctrl+S 保存、附件页实时更新
(function () {
  'use strict';
  var $ = function (sel, root) { return (root || document).querySelector(sel); };
  var $$ = function (sel, root) { return Array.prototype.slice.call((root || document).querySelectorAll(sel)); };
  var toast = function (m, t, d) { if (window.goblogToast) window.goblogToast(m, t, d); };
  var csrfInput = $('input[name=csrf]');
  var csrf = csrfInput ? csrfInput.value : '';

  /* ---------- 上传：用 XHR 以便显示进度 ---------- */
  function uploadFile(file, onProgress) {
    return new Promise(function (resolve, reject) {
      var maxMB = Number(($('#filesPage') || document.body).dataset.maxMb || 0);
      if (maxMB && file.size > maxMB * 1024 * 1024) {
        reject(new Error('“' + file.name + '”太大了，单个文件最大 ' + maxMB + ' MB'));
        return;
      }
      var body = new FormData();
      body.append('file', file, file.name || 'file');
      var xhr = new XMLHttpRequest();
      xhr.open('POST', '/admin/upload');
      xhr.setRequestHeader('X-CSRF-Token', csrf);
      xhr.upload.onprogress = function (e) { if (e.lengthComputable && onProgress) onProgress(e.loaded / e.total); };
      xhr.onload = function () {
        var res;
        try { res = JSON.parse(xhr.responseText); } catch (e) { res = { error: '上传失败（' + xhr.status + '）' }; }
        if (xhr.status >= 400 || res.error) reject(new Error(res.error || '上传失败（' + xhr.status + '）'));
        else resolve(res);
      };
      xhr.onerror = function () { reject(new Error('网络连接中断，上传失败')); };
      xhr.send(body);
    });
  }

  /* ---------- SHA-256：上传前比对，已有的文件直接秒传 ----------
     能用 crypto.subtle（HTTPS 或 localhost）就用浏览器自带的；否则用下面这个分块计算的实现，
     大文件也不会一次读进内存。 */
  var K256 = new Int32Array([
    0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
    0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
    0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
    0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
    0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
    0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
    0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
    0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2]);
  function Sha256() {
    this.h = new Int32Array([0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19]);
    this.w = new Int32Array(64);
    this.buf = new Uint8Array(64);
    this.n = 0;   // buf 里已有的字节
    this.len = 0; // 总长度
  }
  Sha256.prototype.block = function (p, o) {
    var w = this.w, h = this.h, i, x, y;
    for (i = 0; i < 16; i++) w[i] = (p[o + 4 * i] << 24) | (p[o + 4 * i + 1] << 16) | (p[o + 4 * i + 2] << 8) | p[o + 4 * i + 3];
    for (i = 16; i < 64; i++) {
      x = w[i - 15]; y = w[i - 2];
      w[i] = (w[i - 16] + (((x >>> 7) | (x << 25)) ^ ((x >>> 18) | (x << 14)) ^ (x >>> 3)) + w[i - 7] +
        (((y >>> 17) | (y << 15)) ^ ((y >>> 19) | (y << 13)) ^ (y >>> 10))) | 0;
    }
    var a = h[0], b = h[1], c = h[2], d = h[3], e = h[4], f = h[5], g = h[6], hh = h[7], t1, t2;
    for (i = 0; i < 64; i++) {
      t1 = (hh + (((e >>> 6) | (e << 26)) ^ ((e >>> 11) | (e << 21)) ^ ((e >>> 25) | (e << 7))) + ((e & f) ^ (~e & g)) + K256[i] + w[i]) | 0;
      t2 = ((((a >>> 2) | (a << 30)) ^ ((a >>> 13) | (a << 19)) ^ ((a >>> 22) | (a << 10))) + ((a & b) ^ (a & c) ^ (b & c))) | 0;
      hh = g; g = f; f = e; e = (d + t1) | 0; d = c; c = b; b = a; a = (t1 + t2) | 0;
    }
    h[0] += a; h[1] += b; h[2] += c; h[3] += d; h[4] += e; h[5] += f; h[6] += g; h[7] += hh;
  };
  Sha256.prototype.update = function (data) {
    var i = 0, len = data.length;
    this.len += len;
    if (this.n) {
      while (this.n < 64 && i < len) this.buf[this.n++] = data[i++];
      if (this.n < 64) return this;
      this.block(this.buf, 0); this.n = 0;
    }
    for (; i + 64 <= len; i += 64) this.block(data, i);
    while (i < len) this.buf[this.n++] = data[i++];
    return this;
  };
  Sha256.prototype.hex = function () {
    var bits = this.len * 8, tail = new Uint8Array(((this.n < 56) ? 64 : 128) - this.n);
    tail[0] = 0x80;
    var hi = Math.floor(bits / 0x100000000), lo = bits >>> 0, t = tail.length;
    tail[t - 8] = hi >>> 24; tail[t - 7] = hi >>> 16; tail[t - 6] = hi >>> 8; tail[t - 5] = hi;
    tail[t - 4] = lo >>> 24; tail[t - 3] = lo >>> 16; tail[t - 2] = lo >>> 8; tail[t - 1] = lo;
    this.update(tail);
    var out = '';
    for (var i = 0; i < 8; i++) out += ('0000000' + (this.h[i] >>> 0).toString(16)).slice(-8);
    return out;
  };
  function toHex(buf) {
    var b = new Uint8Array(buf), s = '';
    for (var i = 0; i < b.length; i++) s += (b[i] < 16 ? '0' : '') + b[i].toString(16);
    return s;
  }
  function readChunk(blob) {
    if (blob.arrayBuffer) return blob.arrayBuffer();
    return new Promise(function (resolve, reject) {
      var r = new FileReader();
      r.onload = function () { resolve(r.result); };
      r.onerror = function () { reject(r.error); };
      r.readAsArrayBuffer(blob);
    });
  }
  function hashFile(file, onProgress) {
    var subtle = window.crypto && window.crypto.subtle;
    if (subtle && window.isSecureContext && file.size <= 256 * 1024 * 1024) {
      return readChunk(file).then(function (buf) { return subtle.digest('SHA-256', buf); }).then(toHex);
    }
    var h = new Sha256(), pos = 0, CH = 4 * 1024 * 1024;
    function step() {
      if (pos >= file.size) return Promise.resolve(h.hex());
      var end = Math.min(file.size, pos + CH);
      return readChunk(file.slice(pos, end)).then(function (buf) {
        h.update(new Uint8Array(buf));
        pos = end;
        if (onProgress) onProgress(pos / file.size);
        return step();
      });
    }
    return step();
  }
  window.goblogSha256 = { hashFile: hashFile, text: function (s) { return new Sha256().update(new TextEncoder().encode(s)).hex(); } };

  function checkExisting(file, sum) {
    return fetch('/admin/upload/check', {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
      body: JSON.stringify({ files: [{ name: file.name, size: file.size, sha256: sum }] })
    }).then(function (r) {
      if (!r.ok) throw new Error('check ' + r.status);
      return r.json();
    }).then(function (d) { return (d.files || [])[0] || null; });
  }

  // 依次上传多个文件：先算哈希问服务器，已有的直接用（秒传），没有的再上传
  function uploadAll(files, status, onDone) {
    files = Array.prototype.slice.call(files || []).filter(function (f) { return f && f.size >= 0; });
    if (!files.length) return Promise.resolve([]);
    var results = [];
    var i = 0;
    var maxMB = Number(($('#filesPage') || document.body).dataset.maxMb || 0);
    function next() {
      if (i >= files.length) {
        if (status) status.textContent = '';
        return Promise.resolve(results);
      }
      var f = files[i++];
      var label = (files.length > 1 ? '(' + i + '/' + files.length + ') ' : '') + (f.name || '文件');
      var done = function (res) {
        res.localName = f.name || res.name;
        results.push(res);
        if (onDone) onDone(res);
        return next();
      };
      var upload = function () {
        if (status) status.textContent = '正在上传 ' + label + '…';
        return uploadFile(f, function (p) {
          if (status) status.textContent = '正在上传 ' + label + '　' + Math.round(p * 100) + '%';
        });
      };
      var work;
      if (!f.size || (maxMB && f.size > maxMB * 1024 * 1024)) {
        work = upload(); // 空文件、超大文件交给上传那一步报错
      } else {
        if (status) status.textContent = '正在校验 ' + label + '…';
        work = hashFile(f, function (p) {
          if (status) status.textContent = '正在校验 ' + label + '　' + Math.round(p * 100) + '%';
        }).then(function (sum) {
          return checkExisting(f, sum).catch(function () { return null; });
        }, function () { return null; }).then(function (hit) { return hit || upload(); });
      }
      return work.then(done, function (err) {
        toast(err.message, 'error', 4000);
        return next();
      });
    }
    return next();
  }

  // 上传完成后的提示文字（含秒传）
  function uploadSummary(res) {
    if (!res.length) return '';
    var hidden = res.filter(function (r) { return r.private; }).length;
    var text = uploadText(res);
    if (hidden) text += '。注意：' + (res.length > 1 ? '其中 ' + hidden + ' 个' : '它') + '是非公开附件，访客看不到；要公开请到附件页设置';
    return text;
  }
  function uploadText(res) {
    var dup = res.filter(function (r) { return r.dup; });
    if (res.length === 1) {
      var r = res[0], local = r.localName || r.name;
      if (!r.dup) return '已上传“' + r.name + '”';
      var same = r.name !== local ? '（和已有的“' + r.name + '”内容相同）' : '';
      return r.restored ? '“' + local + '”在回收站里，已恢复，秒传完成' + same : '“' + local + '”已经上传过，秒传完成' + same;
    }
    return '已上传 ' + res.length + ' 个文件' + (dup.length ? '，其中 ' + dup.length + ' 个已存在，秒传完成' : '');
  }
  window.goblogUploadSummary = uploadSummary;
  window.goblogUploadAll = uploadAll;

  /* 编辑器在 editor.js 里；这里提供上传和附件库选择器给它用 */
  window.goblogOpenPicker = function (cb) { openPicker(cb); };

  function mdFor(f) {
    var label = (f.name || '文件').replace(/[\[\]]/g, '');
    if (f.isImage) return '![' + label.replace(/\.[^.]+$/, '') + '](' + f.url + ')\n';
    return '[' + label + '](' + f.url + ')\n';
  }

  /* ---------- 附件库选择器 ---------- */
  var GROUPS = [['', '全部'], ['image', '图片'], ['doc', '文档'], ['media', '音视频'], ['archive', '压缩包'], ['other', '其他']];
  function openPicker(onPick) {
    var prevFocus = document.activeElement;
    var overlay = document.createElement('div');
    overlay.className = 'modal-overlay';
    overlay.innerHTML =
      '<div class="modal modal-wide picker" role="dialog" aria-modal="true" aria-labelledby="pickerTitle">' +
      '<div class="picker-head"><h2 class="modal-title" id="pickerTitle">从附件库插入</h2>' +
      '<button type="button" class="icon-btn picker-close" aria-label="关闭"><svg viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg></button></div>' +
      '<div class="picker-tools"><input type="search" class="picker-search" placeholder="搜索文件名" aria-label="搜索文件名">' +
      '<div class="chips picker-chips" role="group" aria-label="按类型筛选"></div></div>' +
      '<div class="picker-grid" role="listbox" aria-multiselectable="true" aria-label="附件"><p class="picker-empty">正在读取附件…</p></div>' +
      '<div class="picker-foot"><span class="picker-count">点选文件，可多选；双击直接插入</span><span class="spacer"></span>' +
      '<button type="button" class="btn btn-secondary" data-act="cancel">取消</button>' +
      '<button type="button" class="btn btn-primary" data-act="ok" disabled>插入</button></div></div>';
    var grid = $('.picker-grid', overlay), search = $('.picker-search', overlay);
    var chips = $('.picker-chips', overlay), okBtn = $('[data-act=ok]', overlay), count = $('.picker-count', overlay);
    var files = [], chosen = [], group = '';
    GROUPS.forEach(function (g, i) {
      var b = document.createElement('button');
      b.type = 'button';
      b.className = 'chip' + (i === 0 ? ' is-active' : '');
      b.dataset.group = g[0];
      b.textContent = g[1];
      chips.appendChild(b);
    });

    function close() {
      document.removeEventListener('keydown', onKey, true);
      overlay.remove();
      if (prevFocus && prevFocus.focus) prevFocus.focus();
    }
    function finish(list) {
      close();
      onPick(list);
    }
    function onKey(e) {
      if (e.key === 'Escape') { e.preventDefault(); close(); }
      if (e.key === 'Enter' && e.target === search) { e.preventDefault(); }
    }
    function updateCount() {
      okBtn.disabled = !chosen.length;
      okBtn.textContent = chosen.length ? '插入 ' + chosen.length + ' 个' : '插入';
      count.textContent = chosen.length ? '已选 ' + chosen.length + ' 个，按选择顺序插入' : '点选文件，可多选；双击直接插入';
    }
    function render() {
      var kw = search.value.trim().toLowerCase();
      var shown = files.filter(function (f) {
        return (!group || f.group === group) && (!kw || f.name.toLowerCase().indexOf(kw) >= 0);
      });
      grid.innerHTML = '';
      if (!files.length) {
        grid.innerHTML = '<p class="picker-empty">附件库还是空的。可以用“上传并插入”，或到<a href="/admin/files" target="_blank">附件管理</a>上传。</p>';
        return;
      }
      if (!shown.length) {
        grid.innerHTML = '<p class="picker-empty">没有符合条件的附件</p>';
        return;
      }
      shown.forEach(function (f) {
        var el = document.createElement('button');
        el.type = 'button';
        el.className = 'pick';
        el.setAttribute('role', 'option');
        el.dataset.id = f.id;
        var thumb = document.createElement('span');
        thumb.className = 'pick-thumb';
        if (f.isImage) {
          var img = document.createElement('img');
          img.src = f.url; img.alt = ''; img.loading = 'lazy'; img.decoding = 'async';
          thumb.appendChild(img);
        } else {
          thumb.innerHTML = f.icon; // 服务端按后缀生成的 SVG
        }
        var name = document.createElement('span');
        name.className = 'pick-name';
        name.textContent = f.name;
        name.title = f.name;
        var meta = document.createElement('span');
        meta.className = 'pick-meta';
        meta.textContent = (f.private ? '非公开 · ' : '') + f.size + '，' + (f.refs ? f.refs + ' 篇在用' : '未使用');
        if (f.private) { el.classList.add('is-private'); el.title = '非公开：访客看不到，登录后才能查看'; }
        var mark = document.createElement('span');
        mark.className = 'pick-mark';
        el.appendChild(thumb); el.appendChild(name); el.appendChild(meta); el.appendChild(mark);
        var idx = chosen.indexOf(f);
        if (idx >= 0) { el.classList.add('is-on'); mark.textContent = idx + 1; }
        el.setAttribute('aria-selected', idx >= 0 ? 'true' : 'false');
        el.addEventListener('click', function () {
          var i = chosen.indexOf(f);
          if (i >= 0) chosen.splice(i, 1); else chosen.push(f);
          updateCount();
          render();
          var again = $('.pick[data-id="' + f.id + '"]', grid);
          if (again) again.focus();
        });
        el.addEventListener('dblclick', function () {
          if (chosen.indexOf(f) < 0) chosen.push(f);
          finish(chosen.slice());
        });
        grid.appendChild(el);
      });
    }

    chips.addEventListener('click', function (e) {
      var b = e.target.closest('.chip');
      if (!b) return;
      group = b.dataset.group;
      $$('.chip', chips).forEach(function (c) { c.classList.toggle('is-active', c === b); });
      render();
    });
    search.addEventListener('input', render);
    overlay.addEventListener('mousedown', function (e) { if (e.target === overlay) close(); });
    $('.picker-close', overlay).addEventListener('click', close);
    $('[data-act=cancel]', overlay).addEventListener('click', close);
    okBtn.addEventListener('click', function () { finish(chosen.slice()); });
    document.addEventListener('keydown', onKey, true);
    ($('#modalRoot') || document.body).appendChild(overlay);
    search.focus();

    fetch('/admin/files.json', { credentials: 'same-origin', headers: { Accept: 'application/json' } })
      .then(function (r) {
        if (r.status === 401 || r.status === 403 || r.redirected) throw new Error('登录已过期，请刷新页面后重新登录');
        if (!r.ok) throw new Error('读取附件失败（' + r.status + '）');
        return r.json();
      })
      .then(function (data) { files = data.files || []; render(); })
      .catch(function (err) {
        grid.innerHTML = '';
        var p = document.createElement('p');
        p.className = 'picker-empty';
        p.textContent = err.message;
        grid.appendChild(p);
      });
  }

  /* ---------- 批量选择：后台列表、回收站、评论、附件 ----------
     勾选框随时可能被替换（附件页会实时刷新列表），所以每次都重新查找，用事件委托。
     被筛选隐藏的行不参与“全选”，隐藏时自动取消勾选。 */
  function bulkSelect(o) {
    var list = $(o.list), all = $(o.all), bar = $(o.bar), form = $(o.form);
    if (!list || !all || !bar || !form) return null;
    var label = $(o.label), idle = label ? label.textContent : '';
    var count = $('.bulk-count', bar), clear = $('.bulk-close', bar), apply = $('#bulkApply', bar);
    bar.classList.add('is-floating');
    if (apply) apply.hidden = true;
    if (clear) clear.hidden = false;
    function rowOf(b) { return b.closest(o.row); }
    function boxes() { return $$(o.boxes, list).filter(function (b) { var r = rowOf(b); return !r || !r.hidden; }); }
    function checked() { return boxes().filter(function (b) { return b.checked; }); }
    function sync() {
      $$(o.boxes, list).forEach(function (b) {
        var r = rowOf(b);
        if (r && r.hidden && b.checked) b.checked = false;
        if (r) r.classList.toggle('is-selected', b.checked);
      });
      var bx = boxes(), n = checked().length;
      all.checked = n > 0 && n === bx.length;
      all.indeterminate = n > 0 && n < bx.length;
      all.disabled = bx.length === 0;
      if (label) label.textContent = n ? '已选 ' + n + ' ' + o.unit : idle;
      if (count) count.textContent = '已选 ' + n + ' ' + o.unit;
      bar.classList.toggle('is-open', n > 0);
      document.body.classList.toggle('bulk-open', n > 0);
      bar.setAttribute('aria-hidden', n > 0 ? 'false' : 'true');
      $$('button, select', bar).forEach(function (el) { el.tabIndex = n > 0 ? 0 : -1; });
      if (o.onSync) o.onSync(n);
    }
    function setAll(v) { boxes().forEach(function (b) { b.checked = v; }); sync(); }
    all.addEventListener('change', function () { setAll(all.checked); });
    var last = null; // 按住 Shift 点选可以连选一段
    list.addEventListener('click', function (e) {
      var b = e.target.closest && e.target.closest(o.boxes);
      if (!b || !list.contains(b)) return;
      var bx = boxes(), i = bx.indexOf(b), j = last ? bx.indexOf(last) : -1;
      if (e.shiftKey && j >= 0 && i >= 0) {
        for (var k = Math.min(i, j); k <= Math.max(i, j); k++) bx[k].checked = b.checked;
      }
      last = b;
      sync();
    });
    if (clear) clear.addEventListener('click', function () { setAll(false); });
    document.addEventListener('keydown', function (e) {
      if (e.key === 'Escape' && checked().length && !$('.modal-overlay') && !$('.lb')) setAll(false);
      // Ctrl+A 全选（焦点不在输入框里时）
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'a' && o.ctrlA && !/^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.nodeName) && !document.activeElement.isContentEditable) {
        e.preventDefault();
        setAll(true);
      }
    });
    // 提交：确认后带上 action 提交
    function run(action, opts) {
      var n = checked().length;
      if (!n) { toast('先勾选要操作的内容', 'error'); return; }
      var ask = window.goblogConfirm ? window.goblogConfirm(opts) : Promise.resolve(window.confirm(opts.message));
      return ask.then(function (ok) {
        if (!ok) return false;
        var h = $('input[name=action][type=hidden]', form);
        if (!h) {
          h = document.createElement('input');
          h.type = 'hidden';
          h.name = 'action';
          form.appendChild(h);
        }
        h.value = action;
        form.submit();
        return true;
      });
    }
    sync();
    return { boxes: boxes, checked: checked, run: run, sync: sync, form: form };
  }

  (function () {
    var trashDays = document.body.dataset.trashDays;
    var b = bulkSelect({ list: '#postList', all: '#selectAll', bar: '#bulkBar', form: '#bulkForm',
      boxes: '.p-sel', row: '.p-item', label: '#selCount', unit: '篇',
      onSync: function (n) { var h = $('#selHint'); if (h) h.hidden = n > 0; } });
    if (!b) return;
    var move = $('#bulkMove'), set = $('#bulkSet');
    var setText = {
      publish: ['发布', '把选中的 N 篇设为已发布？草稿会公开显示（非公开的仍然只有登录后可见）。'],
      draft: ['转为草稿', '把选中的 N 篇转为草稿？转为草稿后访客就看不到了。'],
      public: ['设为公开', '把选中的 N 篇设为公开？访客将可以看到它们。'],
      private: ['设为非公开', '把选中的 N 篇设为非公开？之后只有登录后才能看到。']
    };
    move.addEventListener('change', function () {
      var v = move.value;
      if (v === '') return;
      set.value = '';
      var name = move.options[move.selectedIndex].text;
      var p = b.run('move', { title: '移动到分类', message: '把选中的 ' + b.checked().length + ' 篇移动到“' + name + '”？', okLabel: '移动' });
      if (p) p.then(function (ok) { if (!ok) move.value = ''; });
    });
    set.addEventListener('change', function () {
      var v = set.value;
      if (!setText[v]) return;
      move.value = '';
      var p = b.run(v, { title: setText[v][0], message: setText[v][1].replace('N', b.checked().length), okLabel: setText[v][0] });
      if (p) p.then(function (ok) { if (!ok) set.value = ''; });
    });
    b.form.addEventListener('submit', function (e) {
      var ids = b.checked().map(function (x) { return x.value; });
      var id = e.submitter && e.submitter.id;
      if (!ids.length) { e.preventDefault(); toast('先勾选要操作的内容', 'error'); return; }
      if (id === 'exportBtn' || id === 'previewBtn') {
        e.preventDefault();
        if (ids.length > 200) { toast('一次最多导出 200 篇', 'error'); return; }
        if (id === 'previewBtn') window.open('/admin/export?ids=' + ids.join(','), '_blank');
        else if (window.goblogDownloadPDF) window.goblogDownloadPDF('/admin/export.pdf?ids=' + ids.join(','), e.submitter);
        return;
      }
      if (id === 'bulkTrash') {
        e.preventDefault();
        b.run('trash', {
          title: '删除内容',
          message: '把选中的 ' + ids.length + ' 篇移到回收站？' + (trashDays && trashDays !== '0' ? trashDays + ' 天内' : '随时') + '可以在回收站恢复。',
          okLabel: '移到回收站'
        });
      }
    });
  })();

  (function () {
    var b = bulkSelect({ list: '#trashList', all: '#trashAll', bar: '#trashBar', form: '#trashBulk',
      boxes: '.t-sel', row: '.t-item', label: '#trashSelCount', unit: '项' });
    if (!b) return;
    b.form.addEventListener('submit', function (e) {
      var id = e.submitter && e.submitter.value;
      var n = b.checked().length;
      e.preventDefault();
      if (id === 'restore') b.run('restore', { title: '恢复', message: '恢复选中的 ' + n + ' 项？文章和附件会回到原来的位置。', okLabel: '恢复' });
      else if (id === 'purge') b.run('purge', { title: '彻底删除', message: '彻底删除选中的 ' + n + ' 项？彻底删除后无法恢复。', okLabel: '彻底删除', danger: true });
    });
  })();


  /* ---------- 评论管理：批量 ---------- */
  (function () {
    var b = bulkSelect({ list: '#commentList', all: '#commentAll', bar: '#commentBar', form: '#commentBulk',
      boxes: '.cm-sel', row: '.cm-item', label: '#commentSelCount', unit: '条' });
    if (!b) return;
    b.form.addEventListener('submit', function (e) {
      var n = b.checked().length;
      if (!n) { e.preventDefault(); toast('先勾选要操作的评论', 'error'); return; }
      if (e.submitter && e.submitter.value === 'delete') {
        e.preventDefault();
        b.run('delete', { title: '删除评论', message: '删除选中的 ' + n + ' 条评论？一楼的评论会连同下面的回复一起删除，删除后无法恢复。', okLabel: '删除', danger: true });
      }
    });
  })();

  /* ---------- 自定义代码：Tab 缩进、Ctrl+S 保存 ---------- */
  $$('textarea[data-code]').forEach(function (ta) {
    ta.addEventListener('keydown', function (e) {
      if (e.key === 'Tab' && !e.ctrlKey && !e.metaKey && !e.altKey) {
        e.preventDefault();
        var s = ta.selectionStart, end = ta.selectionEnd, v = ta.value;
        if (e.shiftKey) { // 减少缩进
          var ls = v.lastIndexOf('\n', s - 1) + 1;
          if (v.substr(ls, 2) === '  ') {
            ta.value = v.slice(0, ls) + v.slice(ls + 2);
            ta.selectionStart = ta.selectionEnd = Math.max(ls, s - 2);
          }
          return;
        }
        ta.value = v.slice(0, s) + '  ' + v.slice(end);
        ta.selectionStart = ta.selectionEnd = s + 2;
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        ta.form.submit();
      }
    });
  });

  /* ---------- 站点设置：从备份恢复 ---------- */
  (function () {
    var form = $('#restoreForm');
    if (!form) return;
    var input = $('#restoreFile'), nameEl = $('#restoreName'), btn = $('#restoreBtn');
    var box = $('#restoreProgress'), bar = $('.bar span', box), barWrap = $('.bar', box), status = $('#restoreStatus');
    var csrf = $('input[name=csrf]', form).value;
    function fmt(n) {
      if (n < 1024) return n + ' B';
      if (n < 1048576) return (n / 1024).toFixed(1) + ' KB';
      if (n < 1073741824) return (n / 1048576).toFixed(1) + ' MB';
      return (n / 1073741824).toFixed(2) + ' GB';
    }
    function pick() {
      var f = input.files[0];
      nameEl.textContent = f ? f.name + '（' + fmt(f.size) + '）' : '选择备份文件';
      form.classList.toggle('has-file', !!f);
    }
    input.addEventListener('change', pick);
    pick();
    function setProgress(pct, text, indeterminate) {
      box.hidden = false;
      barWrap.classList.toggle('is-indeterminate', !!indeterminate);
      bar.style.width = (indeterminate ? 100 : pct) + '%';
      barWrap.setAttribute('aria-valuenow', String(Math.round(pct)));
      status.textContent = text;
    }
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var f = input.files[0];
      if (!f) { toast('先选择备份文件', 'error'); input.click(); return; }
      if (!/\.(tar\.gz|tgz|gz|db|sqlite)$/i.test(f.name)) {
        toast('请选择 .tar.gz 备份包或 .db 数据库文件', 'error');
        return;
      }
      var ask = window.goblogConfirm ? window.goblogConfirm({
        title: '从备份恢复',
        message: '将用“' + f.name + '”里的内容替换现在的文章、分类、附件记录和站点设置。恢复前会自动备份当前数据库。确定继续？',
        okLabel: '恢复', danger: true
      }) : Promise.resolve(window.confirm('确定从备份恢复？'));
      ask.then(function (ok) {
        if (!ok) return;
        btn.disabled = true;
        input.disabled = true;
        var fd = new FormData();
        fd.append('csrf', csrf);
        fd.append('backup', f);
        var xhr = new XMLHttpRequest();
        xhr.open('POST', form.action);
        xhr.setRequestHeader('X-CSRF-Token', csrf);
        xhr.setRequestHeader('Accept', 'application/json');
        xhr.upload.onprogress = function (ev) {
          if (!ev.lengthComputable) return;
          var pct = ev.loaded / ev.total * 100;
          if (ev.loaded >= ev.total) setProgress(100, '上传完成，正在恢复数据，请不要关闭页面…', true);
          else setProgress(pct, '正在上传 ' + Math.floor(pct) + '%（' + fmt(ev.loaded) + ' / ' + fmt(ev.total) + '）');
        };
        xhr.upload.onload = function () { setProgress(100, '上传完成，正在恢复数据，请不要关闭页面…', true); };
        function finish() { btn.disabled = false; input.disabled = false; }
        xhr.onload = function () {
          var data = null;
          try { data = JSON.parse(xhr.responseText); } catch (err) { /* 忽略 */ }
          if (xhr.status === 200 && data && data.ok) {
            setProgress(100, data.message + '恢复前的数据库已另存为 ' + data.safety + '。页面即将刷新…');
            barWrap.classList.add('is-done');
            toast('恢复完成', 'success');
            setTimeout(function () { location.reload(); }, 2600);
            return;
          }
          finish();
          var msg = (data && data.error) || (xhr.status === 413 ? '备份文件太大，超过了服务器（或 Nginx）允许的上传大小' : '恢复失败（' + xhr.status + '）');
          setProgress(0, msg);
          barWrap.classList.add('is-error');
          toast(msg, 'error', 8000);
        };
        xhr.onerror = function () {
          finish();
          setProgress(0, '网络中断，上传没有完成。数据没有任何改动，可以重试。');
          barWrap.classList.add('is-error');
          toast('上传失败，请重试', 'error');
        };
        barWrap.classList.remove('is-error', 'is-done');
        setProgress(0, '正在上传…');
        xhr.send(fd);
      });
    });
  })();

  /* ============================================================
     附件页
     ============================================================ */
  var page = $('#filesPage');
  if (!page) return;
  var version = Number(page.dataset.version || 0);
  var group = '';

  function applyFilter() {
    var kw = ($('#fileSearch').value || '').trim().toLowerCase();
    var shown = 0;
    var items = $$('.f-item', page);
    items.forEach(function (el) {
      var ok = (!group || el.dataset.group === group) && (!kw || el.dataset.name.toLowerCase().indexOf(kw) >= 0);
      el.hidden = !ok;
      if (ok) shown++;
    });
    $('#fileNoMatch').hidden = !(items.length && shown === 0);
    if (typeof fb !== 'undefined' && fb) fb.sync();
  }
  $('#fileFilter').addEventListener('click', function (e) {
    var b = e.target.closest('.chip');
    if (!b) return;
    group = b.dataset.group;
    $$('.chip', $('#fileFilter')).forEach(function (c) { c.classList.toggle('is-active', c === b); });
    applyFilter();
  });
  $('#fileSearch').addEventListener('input', applyFilter);

  // 重新拉取本页，替换列表（不用整页刷新，也不会丢掉筛选条件）
  var refreshing = null;
  function refresh() {
    if (refreshing) return refreshing;
    refreshing = fetch(location.pathname, { credentials: 'same-origin', headers: { 'Accept': 'text/html' } })
      .then(function (r) {
        if (r.redirected || !r.ok) throw new Error('登录已过期，请刷新页面');
        return r.text();
      })
      .then(function (html) {
        var doc = new DOMParser().parseFromString(html, 'text/html');
        var newList = doc.getElementById('fileList');
        var newPage = doc.getElementById('filesPage');
        if (!newList || !newPage) throw new Error('刷新失败');
        var old = {}, sel = {};
        $$('.f-item', page).forEach(function (el) { old[el.id] = true; });
        $$('.f-sel', page).forEach(function (b) { if (b.checked) sel[b.value] = true; });
        $('#fileList').innerHTML = newList.innerHTML;
        $$('.f-sel', page).forEach(function (b) { if (sel[b.value]) b.checked = true; });
        $('#fileStats').textContent = doc.getElementById('fileStats').textContent;
        version = Math.max(version, Number(newPage.dataset.version || 0));
        // 新出现的行高亮一下
        $$('.f-item', page).forEach(function (el) { if (!old[el.id]) el.classList.add('is-new'); });
        bindRows();
        applyFilter();
      })
      .catch(function (err) { toast(err.message, 'error'); })
      .then(function () { refreshing = null; });
    return refreshing;
  }

  var copyText = function (text) {
    return window.goblogCopy ? window.goblogCopy(text) : navigator.clipboard.writeText(text);
  };

  function bindRows() {
    $$('[data-link]', page).forEach(function (b) {
      if (b.dataset.bound) return;
      b.dataset.bound = '1';
      b.addEventListener('click', function () {
        copyText(b.dataset.link).then(function () { toast('已复制链接：' + b.dataset.link, 'success', 4000); },
          function () { toast('复制失败，请手动复制：' + b.dataset.link, 'error', 6000); });
      });
    });
    $$('[data-md]', page).forEach(function (b) {
      if (b.dataset.bound) return;
      b.dataset.bound = '1';
      b.addEventListener('click', function () {
        copyText(b.dataset.md).then(function () { toast('已复制，粘贴到文章里即可', 'success'); },
          function () { toast('复制失败，请手动复制：' + b.dataset.md, 'error', 5000); });
      });
    });
  }
  bindRows();

  /* 批量：复制链接 / 复制 Markdown / 移到回收站 */
  var trashDaysF = document.body.dataset.trashDays;
  var fb = bulkSelect({ list: '#fileList', all: '#fileAll', bar: '#fileBar', form: '#fileBulk',
    boxes: '.f-sel', row: '.f-item', label: '#fileSelCount', unit: '个', ctrlA: true });
  function selectedRows() { return fb ? fb.checked().map(function (b) { return b.closest('.f-item'); }) : []; }
  function copyMany(attr, what) {
    var rows = selectedRows();
    var text = rows.map(function (r) { var el = $('[' + attr + ']', r); return el ? el.getAttribute(attr) : ''; }).filter(Boolean).join('\n');
    if (!text) return;
    copyText(text).then(function () { toast('已复制 ' + rows.length + ' 个' + what, 'success'); },
      function () { toast('复制失败，请手动复制', 'error'); });
  }
  if (fb) {
    $('#fileCopyLinks').addEventListener('click', function () { copyMany('data-link', '文件的链接，每行一个'); });
    $('#fileCopyMd').addEventListener('click', function () { copyMany('data-md', '文件的 Markdown'); });
    fb.form.addEventListener('submit', function (e) {
      e.preventDefault();
      var rows = selectedRows();
      if (!rows.length) { toast('先勾选要删除的附件', 'error'); return; }
      var used = rows.filter(function (r) { return $('.state-pub', r); }).length;
      fb.run('trash', {
        title: '删除附件',
        message: '把选中的 ' + rows.length + ' 个附件移到回收站？' +
          (used ? '其中 ' + used + ' 个正在被文章使用，放进回收站后文章里的图片或下载链接会暂时失效，恢复后重新可用。' : '') +
          (trashDaysF && trashDaysF !== '0' ? trashDaysF + ' 天内' : '随时') + '可以在回收站恢复。',
        okLabel: '移到回收站'
      });
    });
  }

  /* 公开 / 非公开：单个（每行的按钮）和批量（底部操作条），不刷新页面 */
  function setVisibility(ids, priv) {
    if (!ids.length) return Promise.resolve();
    var body = new URLSearchParams();
    body.set('csrf', csrf);
    body.set('action', priv ? 'private' : 'public');
    ids.forEach(function (id) { body.append('id', id); });
    return fetch('/admin/files/bulk', {
      method: 'POST', credentials: 'same-origin', body: body,
      headers: { 'X-Requested-With': 'fetch', 'X-CSRF-Token': csrf }
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (d) {
        if (!r.ok) throw new Error(d.error || ('保存失败（' + r.status + '）'));
        return d;
      });
    }).then(function () {
      var n = ids.length;
      toast(priv ? (n > 1 ? '已把 ' + n + ' 个附件设为非公开' : '已设为非公开') + '：访客打不开，登录后才能查看'
                 : (n > 1 ? '已把 ' + n + ' 个附件设为公开' : '已设为公开') + '：任何人都能通过链接打开', 'success', 3500);
      return refresh();
    }, function (err) { toast(err.message, 'error', 5000); });
  }
  page.addEventListener('submit', function (e) {
    var f = e.target.closest && e.target.closest('form.f-vis');
    if (!f) return;
    e.preventDefault();
    var btn = e.submitter || $('button', f);
    var priv = btn.value === 'private';
    var id = $('input[name=id]', f).value;
    var row = f.closest('.f-item');
    var go = function () { btn.disabled = true; setVisibility([id], priv).then(function () { btn.disabled = false; }); };
    if (priv && row && $('.state-pub', row)) {
      // 正在被文章使用：提醒一下公开文章里访客会看不到
      window.goblogConfirm({ title: '设为非公开', okLabel: '设为非公开',
        message: '“' + row.dataset.name + '”正在被文章使用。设为非公开后，访客在公开文章里看不到它（图片不显示、下载链接打不开），登录后照常可见。' })
        .then(function (ok) { if (ok) go(); });
    } else go();
  }, true);
  if (fb) {
    $$('[data-vis]', $('#fileBar')).forEach(function (b) {
      b.addEventListener('click', function () {
        var priv = b.getAttribute('data-vis') === 'private';
        var ids = fb.checked().map(function (x) { return x.value; });
        if (!ids.length) { toast('先勾选要设置的附件', 'error'); return; }
        setVisibility(ids, priv);
      });
    });
  }

  /* 图片全屏预览：只看当前筛选结果里的图片 */
  page.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('[data-preview]');
    if (!a || !window.goblogLightbox) return;
    if (e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0) return; // 想在新标签打开的照旧
    e.preventDefault();
    var rows = $$('.f-item', page).filter(function (r) { return !r.hidden && $('.f-name[data-preview]', r); });
    var items = rows.map(function (r) {
      var n = $('.f-name', r);
      return { src: n.getAttribute('data-preview'), name: n.textContent.trim(), size: n.dataset.size, date: n.dataset.date,
        link: ($('[data-link]', r) || {}).dataset ? $('[data-link]', r).dataset.link : '', md: ($('[data-md]', r) || { dataset: {} }).dataset.md };
    });
    var row = a.closest('.f-item');
    window.goblogLightbox(items, Math.max(0, rows.indexOf(row)));
  });

  // 上传：按钮或拖拽
  var uploadStatus = $('#uploadStatus');
  function uploadAndRefresh(files) {
    uploadAll(files, uploadStatus).then(function (res) {
      if (!res.length) return;
      var dup = res.some(function (r) { return r.dup; });
      toast(uploadSummary(res), 'success', res.some(function (r) { return r.private; }) ? 9000 : dup ? 4500 : 2500);
      refresh().then(function () {
        // 秒传的文件是列表里已有的那一行：高亮并滚动过去
        var first = null;
        res.forEach(function (r) {
          var el = r.id && document.getElementById('file-' + r.id);
          if (el && r.dup) { el.classList.remove('is-new'); void el.offsetWidth; el.classList.add('is-new'); if (!first) first = el; }
        });
        if (first && res.length === 1) first.scrollIntoView({ block: 'center', behavior: 'smooth' });
      });
    });
  }
  $('#fileUploadInput').addEventListener('change', function (e) {
    uploadAndRefresh(e.target.files);
    e.target.value = '';
  });
  var dz = $('#dropzone');
  ['dragenter', 'dragover'].forEach(function (t) {
    document.addEventListener(t, function (e) { e.preventDefault(); dz.classList.add('is-over'); });
  });
  ['dragleave', 'drop'].forEach(function (t) {
    document.addEventListener(t, function (e) {
      if (t === 'dragleave' && e.relatedTarget) return;
      dz.classList.remove('is-over');
    });
  });
  document.addEventListener('drop', function (e) {
    e.preventDefault();
    var files = (e.dataTransfer || {}).files;
    if (files && files.length) uploadAndRefresh(files);
  });

  // 实时更新：命令行或其他标签页改动了附件时，自动刷新列表
  if (window.EventSource) {
    var fails = 0;
    var es = new EventSource('/admin/files/events');
    es.addEventListener('files', function (e) {
      fails = 0;
      var ev;
      try { ev = JSON.parse(e.data); } catch (err) { return; }
      if (ev.version <= version) return;
      version = ev.version;
      refresh().then(function () {
        if (ev.source === 'cli' && ev.message) toast(ev.message, 'info', 4000);
      });
    });
    es.onerror = function () {
      if (++fails >= 5) es.close(); // 多半是登录过期了，不再重试
    };
  }
})();

/* =========================================================
   登录验证码：在别的设备上登录时，这里实时显示验证码，不用打开邮箱。
   用掉或过期后自动消失。标签页切到后台时断开，回来时重连。
   ========================================================= */
(function () {
  'use strict';
  if (!window.EventSource) return;
  var es = null, over = false, items = [], closed = {}, timer = null, box = null;

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text) e.textContent = text;
    return e;
  }
  function left(it) { return Math.max(0, Math.ceil((it.end - Date.now()) / 1000)); }
  function clock(s) { return Math.floor(s / 60) + ':' + ('0' + s % 60).slice(-2); }

  function render() {
    var live = items.filter(function (it) { return left(it) > 0 && !closed[it.code]; });
    clearInterval(timer);
    if (box) { box.remove(); box = null; }
    if (!live.length) return;
    box = el('section', 'login-codes');
    box.setAttribute('role', 'status');
    box.setAttribute('aria-label', '登录验证码');
    live.forEach(function (it) {
      var card = el('div', 'login-code');
      var head = el('div', 'lc-head');
      head.appendChild(el('b', '', '登录验证码'));
      var x = el('button', 'lc-close', '×');
      x.type = 'button';
      x.setAttribute('aria-label', '关闭');
      x.addEventListener('click', function () { closed[it.code] = true; render(); });
      head.appendChild(x);
      card.appendChild(head);
      var row = el('div', 'lc-row');
      row.appendChild(el('span', 'lc-num', it.code.slice(0, 3) + ' ' + it.code.slice(3)));
      if (window.goblogCopy) {
        var c = el('button', 'btn btn-secondary btn-sm', '复制');
        c.type = 'button';
        c.addEventListener('click', function () {
          window.goblogCopy(it.code).then(function () { c.textContent = '已复制'; });
        });
        row.appendChild(c);
      }
      card.appendChild(row);
      card.appendChild(el('p', 'lc-from', it.device + ' 正在登录，IP ' + it.ip));
      if (it.mailFailed) card.appendChild(el('p', 'lc-from', '邮件没有发出去，这个验证码仍然可以用'));
      var foot = el('p', 'lc-warn', '不是你本人在登录就不要理会，也不要告诉别人。');
      it.clock = el('span', 'lc-left', clock(left(it)));
      it.clock.setAttribute('aria-hidden', 'true'); // 每秒变化，不让读屏软件反复念
      row.appendChild(it.clock);
      card.appendChild(foot);
      box.appendChild(card);
    });
    document.body.appendChild(box);
    timer = setInterval(function () {
      if (live.some(function (it) { return left(it) <= 0; })) { render(); return; }
      live.forEach(function (it) { it.clock.textContent = clock(left(it)); });
    }, 1000);
  }

  function open() {
    if (es || over || document.hidden) return;
    es = new EventSource('/admin/codes/events');
    es.addEventListener('codes', function (e) {
      try { items = JSON.parse(e.data); } catch (err) { return; }
      items.forEach(function (it) { it.end = Date.now() + it.left * 1000; });
      render();
    });
    es.onerror = function () {
      if (es && es.readyState === 2) { over = true; es = null; items = []; render(); } // 登录已失效，或者是临时登录
    };
  }
  function close() { if (es) { es.close(); es = null; } }
  document.addEventListener('visibilitychange', function () { if (document.hidden) close(); else open(); });
  window.addEventListener('pagehide', close);
  window.addEventListener('pageshow', open);
  open();
})();
