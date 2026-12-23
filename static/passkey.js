// 通行密钥（WebAuthn）：登录页的“用通行密钥登录”，和“登录设备”页的添加、改名。
(function () {
  'use strict';
  var supported = !!(window.isSecureContext && window.PublicKeyCredential && navigator.credentials && navigator.credentials.create);
  var $ = function (id) { return document.getElementById(id); };
  var toast = function (m, t, d) { if (window.goblogToast) window.goblogToast(m, t, d); };

  function toBuf(s) {
    s = s.replace(/-/g, '+').replace(/_/g, '/');
    var bin = atob(s + '==='.slice((s.length + 3) % 4)), out = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out.buffer;
  }
  function toStr(buf) {
    if (!buf) return '';
    var b = new Uint8Array(buf), s = '';
    for (var i = 0; i < b.length; i++) s += String.fromCharCode(b[i]);
    return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }
  function post(url, body, csrf) {
    var h = { 'Content-Type': 'application/json' };
    if (csrf) h['X-CSRF-Token'] = csrf;
    return fetch(url, { method: 'POST', credentials: 'same-origin', headers: h, body: JSON.stringify(body || {}) }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (d) {
        if (r.ok) return d;
        var e = new Error(d.error || (r.status === 401 || r.status === 403 ? '登录已过期，请刷新页面后重新登录' : '请求失败（' + r.status + '）'));
        e.unknown = d.unknown;
        throw e;
      });
    });
  }

  /* ---------- 登录 ---------- */
  var box = $('passkeyLogin');
  if (box && supported) {
    box.hidden = false;
    var btn = $('passkeyBtn'), err = $('passkeyErr');
    btn.addEventListener('click', function () {
      var rpId = '', credId = '';
      btn.disabled = true;
      err.hidden = true;
      post('/login/passkey/options').then(function (o) {
        rpId = o.rpId;
        o.challenge = toBuf(o.challenge);
        return navigator.credentials.get({ publicKey: o });
      }).then(function (c) {
        var temp = document.querySelector('.login-card input[name=temp]');
        credId = c.id;
        return post('/login/passkey', {
          id: c.id, clientDataJSON: toStr(c.response.clientDataJSON), authenticatorData: toStr(c.response.authenticatorData),
          signature: toStr(c.response.signature), userHandle: toStr(c.response.userHandle),
          temp: !!(temp && temp.checked), next: box.dataset.next
        });
      }).then(function (d) {
        location.href = d.next || '/admin';
      }).catch(function (e) {
        btn.disabled = false;
        if (e.unknown && PublicKeyCredential.signalUnknownCredential) { // 告诉密码管理器这一条已经没用了
          PublicKeyCredential.signalUnknownCredential({ rpId: rpId, credentialId: credId }).catch(function () { /* 忽略 */ });
        }
        err.textContent = e.name === 'NotAllowedError' ? '没有完成验证。可以重试，或者用邮箱验证码登录。' : e.name === 'SecurityError' ? '当前网址不能使用通行密钥，请用邮箱验证码登录。' : e.message;
        err.hidden = false;
      });
    });
  }

  /* ---------- 管理 ---------- */
  var script = $('passkeyScript');
  if (!script) return;
  var csrf = script.dataset.csrf, add = $('passkeyAdd');
  if (!supported) {
    $('passkeyUnsupported').hidden = false;
  } else if (add) {
    add.hidden = false;
    add.addEventListener('click', function () {
      add.disabled = true;
      post('/admin/passkeys/options', {}, csrf).then(function (o) {
        o.challenge = toBuf(o.challenge);
        o.user.id = toBuf(o.user.id);
        o.excludeCredentials.forEach(function (c) { c.id = toBuf(c.id); });
        return navigator.credentials.create({ publicKey: o });
      }).then(function (c) {
        return post('/admin/passkeys', {
          id: c.id, clientDataJSON: toStr(c.response.clientDataJSON), attestationObject: toStr(c.response.attestationObject),
          transports: c.response.getTransports ? c.response.getTransports() : []
        }, csrf);
      }).then(function () {
        location.href = '/admin/devices?ok=passkey_added';
      }).catch(function (e) {
        add.disabled = false;
        if (e.name === 'NotAllowedError') toast('没有添加：操作被取消或者超时了', 'info', 4000);
        else if (e.name === 'InvalidStateError') toast('这台设备（或密码管理器）里已经有这个网站的通行密钥了', 'info', 5000);
        else toast(e.message || '添加失败，请重试', 'error', 6000);
      });
    });
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-pk-rename],[data-pk-cancel]');
    if (!b) return;
    var form = b.dataset.pkRename ? $(b.dataset.pkRename) : b.closest('form');
    form.hidden = !b.dataset.pkRename || !form.hidden;
    if (!form.hidden) { form.elements.name.focus(); form.elements.name.select(); } else form.reset();
  });
})();
