// GoBlog 编辑器：所见即所得 + Markdown 源码双模式。
// 正文始终以 Markdown 保存：可视化模式下提交前把编辑区的内容转换回 Markdown。
(function () {
  'use strict';
  var form = document.getElementById('editor-form');
  if (!form) return;

  var $ = function (sel, root) { return (root || document).querySelector(sel); };
  var $$ = function (sel, root) { return Array.prototype.slice.call((root || document).querySelectorAll(sel)); };
  var toast = function (m, t, d) { if (window.goblogToast) window.goblogToast(m, t, d); };
  var csrf = (form.querySelector('input[name=csrf]') || {}).value || '';

  var ed = $('#wysiwyg', form);
  var ta = $('#content', form);
  var toolbar = $('.ed-toolbar', form);
  var statusEl = $('#upload-status', form);
  var countEl = $('#edCount', form);
  var modeBtn = $('#edMode', form);
  var langSel = $('#edLang', form);
  var MODE_KEY = 'goblog.editorMode';

  var BLOCK = /^(P|DIV|H[1-6]|UL|OL|LI|BLOCKQUOTE|PRE|HR|TABLE|THEAD|TBODY|TFOOT|TR|TH|TD|FIGURE|SECTION|ARTICLE|HEADER|FOOTER|ASIDE|NAV|MAIN|DL|DT|DD|ADDRESS|DETAILS|SUMMARY)$/;
  var isBlock = function (n) { return n && n.nodeType === 1 && BLOCK.test(n.nodeName); };
  var LANGS = {};
  $$('option', langSel).forEach(function (o) { if (o.value) LANGS[o.value] = o.textContent; });
  var LANG_ALIAS = { javascript: 'js', typescript: 'ts', py: 'python', sh: 'bash', shell: 'bash', zsh: 'bash', yml: 'yaml', golang: 'go', 'c++': 'cpp', cs: 'csharp', 'c#': 'csharp', rs: 'rust', md: 'markdown', docker: 'dockerfile', htm: 'html', ps1: 'powershell', cmd: 'bat', kt: 'kotlin', patch: 'diff' };
  function langLabel(l) {
    if (!l) return '纯文本';
    var k = l.toLowerCase();
    return LANGS[k] || LANGS[LANG_ALIAS[k]] || l;
  }

  /* =========================================================
     HTML → Markdown
     ========================================================= */
  var isW = function (c) { return !!c && /[A-Za-z0-9_]/.test(c); };

  function escText(s, prev) {
    var out = '';
    for (var i = 0; i < s.length; i++) {
      var c = s[i], p = i ? s[i - 1] : prev, n = s[i + 1];
      switch (c) {
        case '\\': case '*': case '`': case '[': case ']':
          out += '\\' + c; break;
        case '_':
          out += (isW(p) && isW(n)) ? c : '\\_'; break;
        case '~':
          out += (p === '~' || n === '~' || n === undefined) ? '\\~' : c; break;
        case '<':
          out += /^<(https?:|mailto:)/i.test(s.slice(i)) ? '\\<' : c; break;
        default:
          out += c;
      }
    }
    return out;
  }
  function escLineStart(t) {
    if (/^[#>+=-]/.test(t)) return '\\' + t;
    return t.replace(/^(\d{1,9})([.)])(?=\s|$)/, '$1\\$2');
  }

  // 读 style 属性字符串（CSP 下粘贴文档里的内联样式不一定会被解析成 CSSOM）
  function styleFlags(el) {
    var st = (el.getAttribute && el.getAttribute('style')) || '';
    return {
      bold: /font-weight\s*:\s*(bold|bolder|[6-9]00)\b/i.test(st),
      italic: /font-style\s*:\s*(italic|oblique)/i.test(st),
      strike: /text-decoration[^;]*line-through/i.test(st)
    };
  }

  function codeText(el) {
    var s = '';
    (function walk(n) {
      for (var c = n.firstChild; c; c = c.nextSibling) {
        if (c.nodeType === 3) s += c.nodeValue;
        else if (c.nodeName === 'BR') s += '\n';
        else if (c.nodeType === 1) {
          if (isBlock(c) && s && s[s.length - 1] !== '\n') s += '\n';
          walk(c);
        }
      }
    })(el);
    return s.replace(/​/g, '').replace(/ /g, ' ');
  }

  function inlineCode(text) {
    text = text.replace(/\n/g, ' ');
    if (!text) return '';
    var max = 0, m, re = /`+/g;
    while ((m = re.exec(text))) max = Math.max(max, m[0].length);
    var tick = new Array(max + 2).join('`');
    var pad = (/^`|`$/.test(text) || (/^ .* $/.test(text) && text.trim())) ? ' ' : '';
    return tick + pad + text + pad + tick;
  }

  function linkDest(href) {
    href = (href || '').trim().replace(/ /g, '%20');
    if (/[()]/.test(href) && !/^[^()]*(\([^()]*\)[^()]*)*$/.test(href)) href = href.replace(/\(/g, '%28').replace(/\)/g, '%29');
    return href;
  }
  function linkTitle(t) { return t ? ' "' + t.replace(/"/g, '\'') + '"' : ''; }

  // 行内内容 → Markdown。ctx: {strong, em, del, link, table, heading}
  function inline(el, ctx) {
    var out = '';
    var append = function (s) { out += s; };
    var atLineStart = function () { return out === '' || /\n$/.test(out); };

    function wrap(node, mark, flag) {
      var c = Object.assign({}, ctx); c[flag] = true;
      var inner = inline(node, c);
      if (!inner.trim()) return inner;
      return inner.split('\n').map(function (line) {
        var m = /^(\s*)([\s\S]*?)(\s*)$/.exec(line);
        if (!m[2]) return line;
        var mk = mark;
        if (flag === 'em' && (ctx.strong || /^\*|\*$/.test(m[2]))) mk = '_';
        return m[1] + mk + m[2] + mk + m[3];
      }).join('\n');
    }

    for (var n = el.firstChild; n; n = n.nextSibling) {
      if (n.nodeType === 3) {
        var t = n.nodeValue.replace(/​/g, '').replace(/[\t\n\r ]+/g, ' ').replace(/ /g, ' ');
        if (atLineStart()) t = t.replace(/^ +/, '');
        if (!t) continue;
        var e = escText(t, out.slice(-1));
        if (atLineStart() && !ctx.table && !ctx.heading) e = escLineStart(e);
        append(e);
        continue;
      }
      if (n.nodeType !== 1) continue;
      var tag = n.nodeName;
      if (n.getAttribute && n.getAttribute('data-ed') === 'ui') continue;
      switch (tag) {
        case 'BR':
          append(ctx.table || ctx.heading ? ' ' : '\n'); break;
        case 'STRONG': case 'B':
          append(ctx.strong ? inline(n, ctx) : wrap(n, '**', 'strong')); break;
        case 'EM': case 'I': case 'CITE': case 'VAR':
          append(ctx.em ? inline(n, ctx) : wrap(n, '*', 'em')); break;
        case 'S': case 'DEL': case 'STRIKE':
          append(ctx.del ? inline(n, ctx) : wrap(n, '~~', 'del')); break;
        case 'CODE': case 'KBD': case 'SAMP': case 'TT':
          append(inlineCode(codeText(n))); break;
        case 'IMG':
          var src = n.getAttribute('src') || '';
          if (src) {
            var alt = (n.getAttribute('alt') || '').replace(/[\[\]\\]/g, '');
            append('![' + alt + '](' + linkDest(src) + linkTitle(n.getAttribute('title')) + ')');
          }
          break;
        case 'A':
          var href = n.getAttribute('href') || '';
          if (n.classList.contains('file-link')) {
            var nameEl = $('.file-link-name', n);
            var name = (nameEl ? nameEl.textContent : n.textContent).trim();
            append('[' + escText(name, '') + '](' + linkDest(href) + linkTitle(n.getAttribute('title')) + ')');
            break;
          }
          var txt = ctx.link ? inline(n, ctx) : inline(n, Object.assign({}, ctx, { link: true }));
          if (!href || ctx.link) { append(txt); break; }
          if (!txt.trim()) {
            if (!$('img', n)) break;
          }
          if (n.textContent === href && /^(https?:\/\/|mailto:)[^\s<>]+$/i.test(href) && !n.getAttribute('title')) {
            append('<' + href + '>');
          } else {
            append('[' + txt + '](' + linkDest(href) + linkTitle(n.getAttribute('title')) + ')');
          }
          break;
        case 'INPUT': case 'SCRIPT': case 'STYLE': case 'TEMPLATE': case 'SVG': case 'svg': case 'BUTTON':
          break;
        default:
          if (isBlock(n)) { // 行内上下文里混进来的块（比如 li 里的 p）当作换行
            var s = inline(n, ctx);
            if (s.trim()) {
              if (!atLineStart()) append(ctx.table || ctx.heading ? ' ' : '\n');
              append(s);
              if (!ctx.table && !ctx.heading) append('\n');
            }
            break;
          }
          var f = styleFlags(n), body;
          var c2 = Object.assign({}, ctx);
          if (f.bold && !ctx.strong) { body = wrap(n, '**', 'strong'); }
          else if (f.italic && !ctx.em) { body = wrap(n, '*', 'em'); }
          else if (f.strike && !ctx.del) { body = wrap(n, '~~', 'del'); }
          else body = inline(n, c2);
          append(body);
      }
    }
    return out;
  }

  // 段落文字：逐行去掉首尾空白、丢掉空行
  function paraText(s) {
    return s.split('\n').map(function (l) { return l.trim(); }).filter(Boolean).join('\n');
  }

  function fenceFor(code) {
    var max = 2;
    code.split('\n').forEach(function (l) {
      var t = l.trim();
      if (/^`{3,}$/.test(t)) max = Math.max(max, t.length);
    });
    return new Array(max + 2).join('`');
  }

  function preMarkdown(pre) {
    var code = codeText(pre).replace(/\n$/, '');
    var lang = pre.getAttribute('data-lang') || '';
    if (!lang) {
      var c = $('code', pre);
      var m = c && /(?:^|\s)language-(\S+)/.exec(c.className);
      if (m) lang = m[1];
    }
    lang = lang.replace(/[^A-Za-z0-9_+#-]/g, '');
    var fence = fenceFor(code);
    return fence + lang + '\n' + code + '\n' + fence;
  }

  function cellAlign(c) {
    var m = /(?:^|\s)align-(left|center|right)/.exec(c.className || '');
    if (m) return m[1];
    var a = (c.style && c.style.textAlign) || c.getAttribute('align') || '';
    return /^(left|center|right)$/.test(a) ? a : '';
  }

  function tableMarkdown(table) {
    var rows = $$('tr', table).filter(function (tr) { return tr.closest('table') === table; });
    if (!rows.length) return '';
    var grid = rows.map(function (tr) {
      return Array.prototype.filter.call(tr.children, function (c) { return c.nodeName === 'TD' || c.nodeName === 'TH'; });
    });
    var cols = Math.max.apply(null, grid.map(function (r) { return r.length; }));
    if (!cols) return '';
    var cell = function (c) {
      if (!c) return '';
      return paraText(inline(c, { table: true })).replace(/\n/g, ' ').replace(/\|/g, '\\|');
    };
    var line = function (cells) { return '| ' + cells.join(' | ') + ' |'; };
    var head = [], aligns = [], out = [];
    for (var i = 0; i < cols; i++) {
      head.push(cell(grid[0][i]));
      var a = grid[0][i] ? cellAlign(grid[0][i]) : '';
      if (!a && grid[1] && grid[1][i]) a = cellAlign(grid[1][i]);
      aligns.push(a === 'center' ? ':---:' : a === 'right' ? '---:' : a === 'left' ? ':---' : '---');
    }
    out.push(line(head), line(aligns));
    grid.slice(1).forEach(function (r) {
      var cells = [];
      for (var i = 0; i < cols; i++) cells.push(cell(r[i]));
      out.push(line(cells));
    });
    return out.join('\n');
  }

  function indentLines(s, pad) {
    return s.split('\n').map(function (l, i) { return i === 0 || l === '' ? l : pad + l; }).join('\n');
  }

  // li 的内容：行内文字 + 嵌套块
  function liMarkdown(li, extra) {
    var parts = [], buf = null;
    var flush = function () {
      if (buf) {
        var t = paraText(inline(buf, {}));
        if (t) parts.push({ kind: 'p', text: t });
        buf = null;
      }
    };
    var kids = li ? Array.prototype.slice.call(li.childNodes) : [];
    kids.concat(extra || []).forEach(function (n) {
      if (n.nodeType === 1 && (n.getAttribute('data-ed') === 'ui' || n.nodeName === 'INPUT')) return;
      if (isBlock(n)) {
        flush();
        if (n.nodeName === 'P' || (n.nodeName === 'DIV' && !$$(':scope > *', n).some(isBlock))) {
          var t = paraText(inline(n, {}));
          if (t) parts.push({ kind: 'p', text: t });
        } else {
          blocks(n.nodeName === 'DIV' ? n.childNodes : [n]).forEach(function (b) { parts.push({ kind: 'b', text: b }); });
        }
      } else {
        if (!buf) buf = document.createElement('span');
        buf.appendChild(n.cloneNode(true));
      }
    });
    flush();
    var s = '';
    parts.forEach(function (p, i) {
      if (i) s += (p.kind === 'p' && parts[i - 1].kind === 'p') ? '\n\n' : '\n';
      s += p.text;
    });
    return s;
  }

  // alt：紧挨着的两个同类列表，第二个换一种符号（* 或 1)），否则会被合并成一个
  function listMarkdown(list, alt) {
    var ordered = list.nodeName === 'OL';
    var n = ordered ? parseInt(list.getAttribute('start') || '1', 10) : 1;
    if (isNaN(n)) n = 1;
    var items = [];
    Array.prototype.forEach.call(list.childNodes, function (c) {
      if (c.nodeName === 'LI') items.push({ li: c, extra: [] });
      else if (c.nodeName === 'UL' || c.nodeName === 'OL') {
        if (items.length) items[items.length - 1].extra.push(c); else items.push({ li: null, extra: [c] });
      } else if (c.nodeType === 1 || (c.nodeType === 3 && c.nodeValue.trim())) {
        if (items.length) items[items.length - 1].extra.push(c); else items.push({ li: null, extra: [c] });
      }
    });
    // 原来就是“宽松列表”（项里有段落）的，保持项与项之间空一行
    var loose = items.some(function (it) { return it.li && $$(':scope > p', it.li).length > 0; });
    return items.map(function (it) {
      var marker = ordered ? (n++) + (alt ? ') ' : '. ') : (alt ? '* ' : '- ');
      var body = liMarkdown(it.li, it.extra);
      if (!ordered && it.li && it.li.classList.contains('task')) {
        body = (it.li.hasAttribute('data-checked') ? '[x] ' : '[ ] ') + body;
      }
      var pad = new Array(marker.length + 1).join(' ');
      if (!body) return marker.trim();
      return marker + indentLines(body, pad);
    }).join(loose ? '\n\n' : '\n');
  }

  function blockMarkdown(n) {
    switch (n.nodeName) {
      case 'H1': case 'H2': case 'H3': case 'H4': case 'H5': case 'H6':
        var t = paraText(inline(n, { heading: true })).replace(/\n/g, ' ').replace(/(\s)(#+)$/, '$1\\$2');
        return t ? new Array(+n.nodeName[1] + 1).join('#') + ' ' + t : '';
      case 'UL': case 'OL':
        return listMarkdown(n);
      case 'BLOCKQUOTE':
        var inner = blocks(n.childNodes).join('\n\n');
        return inner ? inner.split('\n').map(function (l) { return l ? '> ' + l : '>'; }).join('\n') : '';
      case 'PRE':
        return preMarkdown(n);
      case 'HR':
        return '---';
      case 'TABLE':
        return tableMarkdown(n);
      case 'LI':
        return listMarkdown({ nodeName: 'UL', getAttribute: function () { return null; }, childNodes: [n] });
      default:
        return null;
    }
  }

  // 一串节点 → 块的数组
  function blocks(nodes) {
    var out = [], buf = null, prevList = null, prevAlt = false;
    var flush = function () {
      if (buf) {
        var t = paraText(inline(buf, {}));
        if (t) { out.push(t); prevList = null; prevAlt = false; }
        buf = null;
      }
    };
    Array.prototype.forEach.call(nodes, function (n) {
      if (n.nodeType === 1 && n.getAttribute('data-ed') === 'ui') return;
      if (!isBlock(n)) {
        if (n.nodeType === 3 && !n.nodeValue.trim() && !buf) return;
        if (n.nodeType !== 1 && n.nodeType !== 3) return;
        if (!buf) buf = document.createElement('p');
        buf.appendChild(n.cloneNode(true));
        return;
      }
      flush();
      if (n.nodeName === 'UL' || n.nodeName === 'OL') {
        var alt = !!prevList && prevList.nodeName === n.nodeName && !prevAlt;
        var lm = listMarkdown(n, alt);
        if (lm) { out.push(lm); prevList = n; prevAlt = alt; }
        return;
      }
      prevList = null; prevAlt = false;
      var b = blockMarkdown(n);
      if (b !== null) { if (b) out.push(b); return; }
      if ($$(':scope > *', n).some(isBlock)) {
        out.push.apply(out, blocks(n.childNodes));
      } else {
        var t = paraText(inline(n, {}));
        if (t) out.push(t);
      }
    });
    flush();
    return out;
  }

  function toMarkdown(root) {
    var md = blocks((root || ed).childNodes).join('\n\n');
    return md ? md + '\n' : '';
  }

  /* =========================================================
     规范化编辑区里的 HTML
     ========================================================= */
  function setPreLang(pre, lang) {
    lang = (lang || '').replace(/[^A-Za-z0-9_+#-]/g, '');
    if (lang) pre.setAttribute('data-lang', lang); else pre.removeAttribute('data-lang');
    pre.setAttribute('data-label', langLabel(lang));
  }

  function clean(root) {
    $$('[id]', root).forEach(function (el) { if (/^H[1-6]$/.test(el.nodeName)) el.removeAttribute('id'); });
    $$('a', root).forEach(function (a) {
      a.removeAttribute('target'); a.removeAttribute('rel');
      if (a.classList.contains('file-link')) { a.setAttribute('contenteditable', 'false'); a.removeAttribute('download'); a.setAttribute('download', ''); }
    });
    $$('img', root).forEach(function (img) { img.removeAttribute('loading'); });
    $$('pre', root).forEach(function (pre) {
      if (pre.closest('[contenteditable=false]')) return;
      var lang = pre.getAttribute('data-lang') || '';
      var code = $('code', pre);
      if (!lang && code) { var m = /(?:^|\s)language-(\S+)/.exec(code.className); if (m) lang = m[1]; }
      var text = codeText(pre);
      pre.textContent = text;
      setPreLang(pre, lang);
    });
    $$('.table-wrap', root).forEach(function (w) {
      while (w.firstChild) w.parentNode.insertBefore(w.firstChild, w);
      w.remove();
    });
    $$('li', root).forEach(function (li) {
      var box = li.firstChild;
      while (box && box.nodeType === 3 && !box.nodeValue.trim()) box = box.nextSibling;
      if (box && box.nodeName === 'INPUT' && box.type === 'checkbox') {
        li.classList.add('task');
        if (box.checked || box.hasAttribute('checked')) li.setAttribute('data-checked', ''); else li.removeAttribute('data-checked');
        var next = box.nextSibling;
        box.remove();
        if (next && next.nodeType === 3) next.nodeValue = next.nodeValue.replace(/^\s+/, '');
      }
    });
    // 块之间的空白文字节点没有意义，删掉免得光标落进去
    $$('*', root).concat([root]).forEach(function (el) {
      if (!/^(DIV|UL|OL|BLOCKQUOTE|TABLE|THEAD|TBODY|TR)$/.test(el.nodeName) && el !== root) return;
      Array.prototype.slice.call(el.childNodes).forEach(function (c) {
        if (c.nodeType === 3 && !c.nodeValue.trim()) c.remove();
      });
    });
    ensureTail(root);
  }

  function ensureTail(root) {
    var last = root.lastElementChild;
    if (!last || /^(PRE|TABLE|HR|BLOCKQUOTE|UL|OL)$/.test(last.nodeName) || (last.nodeName === 'P' && $('.file-link', last) && last.textContent.trim() === $('.file-link', last).textContent.trim())) {
      var p = document.createElement('p');
      p.appendChild(document.createElement('br'));
      root.appendChild(p);
    }
  }

  // 粘贴进来的 HTML 只保留能写成 Markdown 的部分
  var KEEP = { P: 1, H1: 1, H2: 1, H3: 1, H4: 1, H5: 1, H6: 1, UL: 1, OL: 1, LI: 1, BLOCKQUOTE: 1, PRE: 1, CODE: 1, STRONG: 1, B: 1, EM: 1, I: 1, S: 1, DEL: 1, STRIKE: 1, A: 1, IMG: 1, BR: 1, HR: 1, TABLE: 1, THEAD: 1, TBODY: 1, TR: 1, TH: 1, TD: 1 };
  function sanitize(html) {
    var doc = new DOMParser().parseFromString(html, 'text/html');
    var out = document.createElement('div');
    (function walk(src, dst) {
      for (var n = src.firstChild; n; n = n.nextSibling) {
        if (n.nodeType === 3) { dst.appendChild(document.createTextNode(n.nodeValue)); continue; }
        if (n.nodeType !== 1) continue;
        var tag = n.nodeName;
        if (/^(SCRIPT|STYLE|TEMPLATE|IFRAME|OBJECT|EMBED|META|LINK|TITLE|HEAD|SVG|svg|NOSCRIPT|BUTTON|SELECT|TEXTAREA)$/.test(tag)) continue;
        if (tag === 'INPUT') {
          if (n.type === 'checkbox' && dst.nodeName === 'LI') {
            dst.classList.add('task');
            if (n.checked || n.hasAttribute('checked')) dst.setAttribute('data-checked', '');
          }
          continue;
        }
        if (tag === 'PRE') {
          var pre = document.createElement('pre');
          var lang = '';
          var cls = (n.className || '') + ' ' + (($('code', n) || {}).className || '');
          var m = /(?:language|lang|highlight-source)-([A-Za-z0-9_+#-]+)/.exec(cls);
          if (m) lang = m[1];
          pre.textContent = codeText(n);
          setPreLang(pre, lang);
          dst.appendChild(pre);
          continue;
        }
        var el = null;
        if (KEEP[tag]) {
          el = document.createElement(tag === 'B' ? 'strong' : tag === 'I' ? 'em' : (tag === 'STRIKE' || tag === 'S') ? 'del' : tag.toLowerCase());
          if (tag === 'A') {
            var href = n.getAttribute('href') || '';
            if (/^\s*(javascript|data|vbscript):/i.test(href)) href = '';
            if (href) el.setAttribute('href', href); else el = null;
          } else if (tag === 'IMG') {
            var src = n.getAttribute('src') || '';
            if (!/^(https?:|\/)/i.test(src)) continue;
            el.setAttribute('src', src);
            if (n.getAttribute('alt')) el.setAttribute('alt', n.getAttribute('alt'));
          } else if (tag === 'TH' || tag === 'TD') {
            var a = cellAlign(n);
            if (a && a !== 'left') el.className = 'align-' + a;
          } else if (tag === 'OL' && n.getAttribute('start')) {
            el.setAttribute('start', n.getAttribute('start'));
          }
        } else if (/^(DIV|SECTION|ARTICLE|HEADER|FOOTER|MAIN|ASIDE|FIGURE|FIGCAPTION|DL|DD|DT|ADDRESS)$/.test(tag)) {
          var hasBlock = Array.prototype.some.call(n.children, function (c) { return isBlock(c) || c.nodeName === 'BR'; });
          el = hasBlock ? null : document.createElement('p');
        } else if (tag === 'SPAN' || tag === 'FONT') {
          var f = styleFlags(n);
          if (f.bold) el = document.createElement('strong');
          else if (f.italic) el = document.createElement('em');
          else if (f.strike) el = document.createElement('del');
        }
        if (el) { dst.appendChild(el); walk(n, el); } else walk(n, dst);
      }
    })(doc.body, out);
    clean(out);
    // 去掉 clean 加的尾部空段落，插入时再决定
    var last = out.lastElementChild;
    if (last && last.nodeName === 'P' && !last.textContent.trim() && !$('img', last)) last.remove();
    return out;
  }

  /* =========================================================
     选区工具
     ========================================================= */
  var sel = window.getSelection();
  var savedRange = null;

  function inEditor(node) { return node && (node === ed || ed.contains(node)); }
  function range() {
    if (!sel.rangeCount) return null;
    var r = sel.getRangeAt(0);
    return inEditor(r.commonAncestorContainer) ? r : null;
  }
  function saveRange() { var r = range(); if (r) savedRange = r.cloneRange(); }
  function restoreRange() {
    if (document.activeElement === ed && range()) return;
    ed.focus({ preventScroll: true });
    if (savedRange && inEditor(savedRange.startContainer)) {
      sel.removeAllRanges(); sel.addRange(savedRange);
    } else if (!range()) {
      placeCaret(ed.lastElementChild || ed, false);
    }
  }
  function placeCaret(node, atStart) {
    var r = document.createRange();
    r.selectNodeContents(node);
    r.collapse(!!atStart);
    sel.removeAllRanges(); sel.addRange(r);
  }
  function closest(node, selector) {
    var el = node && (node.nodeType === 1 ? node : node.parentNode);
    el = el && el.closest ? el.closest(selector) : null;
    return el && inEditor(el) && el !== ed ? el : null;
  }
  function current(selector) { var r = range(); return r ? closest(r.startContainer, selector) : null; }
  // 选区所在的顶层块（编辑区的直接子元素）
  function topBlock(node) {
    while (node && node.parentNode !== ed) node = node.parentNode;
    return node && node.parentNode === ed ? node : null;
  }
  // 光标所在的最近一层“文字块”
  function textBlock(node) { return closest(node, 'p,h1,h2,h3,h4,h5,h6,li,pre,td,th,div'); }

  function textBefore(block, r) {
    var pre = document.createRange();
    pre.selectNodeContents(block);
    pre.setEnd(r.startContainer, r.startOffset);
    return pre.toString();
  }
  function textAfter(block, r) {
    var post = document.createRange();
    post.selectNodeContents(block);
    post.setStart(r.endContainer, r.endOffset);
    return post.toString();
  }
  function emptyP() { var p = document.createElement('p'); p.appendChild(document.createElement('br')); return p; }
  function isEmptyBlock(b) { return !b.textContent.replace(/​/g, '').length && !$('img,hr,.file-link', b); }

  /* =========================================================
     撤销 / 重做（自己维护：结构性修改不经过浏览器的撤销栈）
     ========================================================= */
  var hist = [], hi = -1, histTimer = null, composing = false;

  function nodePath(node, off) {
    var path = [];
    while (node && node !== ed) {
      var i = 0, s = node;
      while ((s = s.previousSibling)) i++;
      path.unshift(i);
      node = node.parentNode;
    }
    return node === ed ? { p: path, o: off } : null;
  }
  function fromPath(pt) {
    if (!pt) return null;
    var n = ed;
    for (var i = 0; i < pt.p.length; i++) {
      n = n.childNodes[pt.p[i]];
      if (!n) return null;
    }
    var max = n.nodeType === 3 ? n.nodeValue.length : n.childNodes.length;
    return { n: n, o: Math.min(pt.o, max) };
  }
  function snapshot() {
    if (!composing) ed.normalize();
    var r = range();
    return {
      html: ed.innerHTML,
      s: r ? nodePath(r.startContainer, r.startOffset) : null,
      e: r ? nodePath(r.endContainer, r.endOffset) : null
    };
  }
  function record() {
    clearTimeout(histTimer); histTimer = null;
    var snap = snapshot();
    if (hi >= 0 && hist[hi].html === snap.html) { hist[hi].s = snap.s; hist[hi].e = snap.e; return; }
    hist = hist.slice(0, hi + 1);
    hist.push(snap);
    if (hist.length > 200) hist.shift();
    hi = hist.length - 1;
    updateHistBtns();
  }
  function recordSoon() {
    clearTimeout(histTimer);
    histTimer = setTimeout(function () { if (composing) recordSoon(); else record(); }, 450);
  }
  function resetHistory() { hist = []; hi = -1; record(); }
  function applySnap(snap) {
    ed.innerHTML = snap.html;
    ed.focus({ preventScroll: true });
    var s = fromPath(snap.s), e = fromPath(snap.e);
    if (s) {
      var r = document.createRange();
      r.setStart(s.n, s.o);
      if (e) r.setEnd(e.n, e.o); else r.collapse(true);
      sel.removeAllRanges(); sel.addRange(r);
    } else placeCaret(ed.lastElementChild || ed, false);
    changed();
  }
  function undo() {
    if (histTimer) record();
    if (hi <= 0) return;
    hi--; applySnap(hist[hi]); updateHistBtns();
  }
  function redo() {
    if (histTimer) record();
    if (hi >= hist.length - 1) return;
    hi++; applySnap(hist[hi]); updateHistBtns();
  }
  function updateHistBtns() {
    if (source()) return;
    var u = $('[data-cmd=undo]', toolbar), r = $('[data-cmd=redo]', toolbar);
    if (u) u.disabled = hi <= 0;
    if (r) r.disabled = hi >= hist.length - 1;
  }
  // 结构性修改：先记录当前状态（含未保存的输入），改完再记录一次
  function mutate(fn) {
    if (histTimer) record();
    fn();
    normalizeRoot();
    record();
    changed();
  }

  /* 每次输入后把根节点下零散的文字收进段落 */
  function normalizeRoot() {
    var stray = [];
    Array.prototype.forEach.call(ed.childNodes, function (n) {
      if (!isBlock(n) && !(n.nodeType === 3 && !n.nodeValue.trim() && n.nodeValue.indexOf(' ') < 0)) stray.push(n);
      else if (n.nodeType === 3) n.remove();
    });
    if (stray.length) {
      var r = range();
      var a = r && { n: r.startContainer, o: r.startOffset };
      var p = null;
      stray.forEach(function (n) {
        if (!p || p.nextSibling !== n) { p = document.createElement('p'); ed.insertBefore(p, n); }
        p.appendChild(n);
      });
      if (a && inEditor(a.n)) { try { sel.collapse(a.n, a.o); } catch (e) { /* 忽略 */ } }
    }
    $$(':scope > div', ed).forEach(function (d) {
      if ($$(':scope > *', d).some(isBlock)) return;
      var p = document.createElement('p');
      var r = range(), a = r && { n: r.startContainer, o: r.startOffset };
      while (d.firstChild) p.appendChild(d.firstChild);
      d.replaceWith(p);
      if (a && inEditor(a.n)) { try { sel.collapse(a.n, a.o); } catch (e) { /* 忽略 */ } }
    });
    // 浏览器有时会把列表等块塞进 <p> 里，拆开
    $$('p', ed).forEach(function (p) {
      if (!Array.prototype.some.call(p.childNodes, isBlock)) return;
      var r = range(), a = r && { n: r.startContainer, o: r.startOffset };
      var cur = null;
      Array.prototype.slice.call(p.childNodes).forEach(function (n) {
        if (isBlock(n)) { cur = null; p.parentNode.insertBefore(n, p); return; }
        if (!cur) {
          if (n.nodeType === 3 && !n.nodeValue.trim()) return;
          cur = document.createElement('p'); p.parentNode.insertBefore(cur, p);
        }
        cur.appendChild(n);
      });
      p.remove();
      if (a && inEditor(a.n)) { try { sel.collapse(a.n, a.o); } catch (e) { /* 忽略 */ } }
    });
    if (!ed.firstChild) { ed.appendChild(emptyP()); placeCaret(ed.firstChild, true); }
    // 回车拆分出来的待办项没有勾选状态：保持未勾选
    $$('li.task', ed).forEach(function (li) { if (li.parentNode.nodeName !== 'UL') li.classList.remove('task'); });
    $$('pre', ed).forEach(function (pre) { if (!pre.hasAttribute('data-label')) setPreLang(pre, pre.getAttribute('data-lang')); });
    ed.classList.toggle('is-empty', ed.children.length === 1 && isEmptyBlock(ed.firstElementChild) && ed.firstElementChild.nodeName === 'P');
  }

  /* =========================================================
     模式切换、字数、未保存提醒
     ========================================================= */
  var mode = 'wysiwyg';
  var source = function () { return mode === 'source'; };
  var initialMD = '';
  var dirty = false, submitting = false;

  // 可视化转换不是逐字节无损的（比如 * 列表会写成 -）。没改过内容时原样保留用户写的 Markdown。
  var base = { md: '', ser: '' };
  function remember(md) { base = { md: md, ser: toMarkdown(ed) }; }
  var loadingMD = null; // 正在排版、还没显示出来的内容：这时编辑区里是旧的，不能拿去保存
  function serialize() { if (loadingMD !== null) return loadingMD; var m = toMarkdown(ed); return m === base.ser ? base.md : m; }
  function currentMarkdown() { return source() ? ta.value : serialize(); }

  function countWords(s) {
    var n = 0, inWord = false;
    for (var i = 0; i < s.length; i++) {
      var c = s[i];
      if (/[A-Za-z0-9_']/.test(c)) { if (!inWord) { n++; inWord = true; } }
      else if (/[\p{L}\p{N}]/u.test(c)) { n++; inWord = false; }
      else inWord = false;
    }
    return n;
  }
  var countTimer = null;
  function updateCount() {
    clearTimeout(countTimer);
    countTimer = setTimeout(function () {
      var text = source() ? ta.value : (ed.innerText || ed.textContent);
      if (source()) text = text.replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/```[^\n]*/g, ' ').replace(/[#>*~`|\\-]/g, ' ');
      countEl.textContent = countWords(text) + ' 字';
    }, 120);
  }
  function changed() {
    updateCount();
    dirty = true;
    draft.touch();
  }

  function setMode(m, focus) {
    if (m === mode) return;
    if (m === 'source') {
      ta.value = serialize();
      mode = 'source';
      ed.hidden = true; ta.hidden = false;
      if (focus) ta.focus();
    } else {
      mode = 'wysiwyg';
      loadMarkdown(ta.value).then(function () { if (focus) { ed.focus(); placeCaret(ed.firstElementChild || ed, true); } });
      ta.hidden = true; ed.hidden = false;
    }
    form.classList.toggle('is-source', mode === 'source');
    syncModeBtns();
    try { localStorage.setItem(MODE_KEY, mode); } catch (e) { /* 忽略 */ }
    $$('[data-cmd=undo],[data-cmd=redo]', toolbar).forEach(function (b) { b.disabled = false; });
    langSel.disabled = false;
    updateHistBtns();
    updateCount();
    updateActive();
  }

  function render(md) {
    var body = new URLSearchParams();
    body.set('content', md);
    body.set('csrf', csrf);
    return fetch('/admin/preview', {
      method: 'POST', credentials: 'same-origin', body: body,
      headers: { 'X-CSRF-Token': csrf, 'Content-Type': 'application/x-www-form-urlencoded' }
    }).then(function (r) {
      if (r.status === 401 || r.status === 403 || r.redirected) throw new Error('登录已过期，请刷新页面后重新登录');
      if (!r.ok) throw new Error('排版失败（' + r.status + '）');
      return r.text();
    });
  }
  function loadMarkdown(md) {
    loadingMD = md;
    return render(md).then(function (html) {
      if (loadingMD !== md) return;
      loadingMD = null;
      ed.innerHTML = html;
      clean(ed);
      normalizeRoot();
      remember(md);
      resetHistory();
      updateCount();
    }, function (err) {
      if (loadingMD !== md) return;
      toast(err.message, 'error', 5000);
      setMode('source'); // 会用 loadingMD 填回源码框，内容不会丢
      loadingMD = null;
    });
  }

  function syncModeBtns() {
    $$('[data-mode]', modeBtn).forEach(function (b) {
      var on = b.getAttribute('data-mode') === mode;
      b.setAttribute('aria-checked', on ? 'true' : 'false');
      b.tabIndex = on ? 0 : -1;
    });
  }
  modeBtn.addEventListener('click', function (e) {
    var b = e.target.closest('[data-mode]');
    if (b) setMode(b.getAttribute('data-mode'), true);
  });
  modeBtn.addEventListener('keydown', function (e) {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
    e.preventDefault();
    setMode(source() ? 'wysiwyg' : 'source', false);
    $('[data-mode="' + mode + '"]', modeBtn).focus();
  });
  // Ctrl+/ 在可视化和 Markdown 源码之间切换
  document.addEventListener('keydown', function (e) {
    if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key === '/') {
      e.preventDefault();
      setMode(source() ? 'wysiwyg' : 'source', true);
    }
  });

  form.addEventListener('submit', function () {
    if (!source()) ta.value = serialize();
    submitting = true;
    draft.submitting();
  });
  window.addEventListener('beforeunload', function (e) {
    if (submitting || !dirty) return;
    if (currentMarkdown() === initialMD) return;
    e.preventDefault();
    e.returnValue = '';
  });
  $$('input,select', form).forEach(function (el) { el.addEventListener('input', function () { dirty = true; draft.touch(); }); });

  /* =========================================================
     草稿自动保存：写的内容随时存一份在浏览器里。登录过期、断网、误关页面后，
     再打开编辑页会自动恢复；保存成功后删除。
     “临时登录”（多半是别人的电脑）只存在当前标签页里，关掉就没了。
     ========================================================= */
  var draft = (function () {
    var box = null;
    try { box = form.dataset.temp ? window.sessionStorage : window.localStorage; box.getItem('x'); } catch (e) { box = null; }
    var PRE = 'goblog.draft.', LIVE = 'goblog.live.', PENDING = 'goblog.saving';
    var prefix = PRE + (Number(form.dataset.id) || 'new') + ':';
    var ver = form.dataset.base || ''; // 这份内容是基于文章的哪个版本写的
    var hint = $('#edAutosave', form), bar = $('#draftBar');
    var key = '', timer = null, initial = null, paused = false, opened = form.elements.date.value;
    var fields = ['title', 'tags', 'date', 'category'], boxes = ['private', 'draft', 'is_page', 'comments_on'];

    function get(k) { try { return box.getItem(k); } catch (e) { return null; } }
    function del(k) { try { box.removeItem(k); } catch (e) { /* 忽略 */ } }
    function parse(k) { try { return JSON.parse(get(k)); } catch (e) { return null; } }
    function keys(p) {
      var out = [];
      try { for (var i = 0; i < box.length; i++) if (box.key(i).indexOf(p) === 0) out.push(box.key(i)); } catch (e) { /* 忽略 */ }
      return out;
    }
    function snapshot() {
      var s = { content: currentMarkdown().replace(/\s+$/, '') };
      fields.forEach(function (n) { s[n] = form.elements[n].value; });
      boxes.forEach(function (n) { s[n] = form.elements[n].checked; });
      return s;
    }
    function same(a, b) {
      return a.content === b.content && fields.concat(boxes).every(function (n) { return a[n] === b[n]; });
    }
    function beat() { try { box.setItem(LIVE + key, String(Date.now())); } catch (e) { /* 忽略 */ } }
    function write() {
      clearTimeout(timer); timer = null;
      if (!box || paused || !initial) return;
      var s = snapshot();
      if (same(s, initial)) { del(key); hint.textContent = ''; return; }
      s.t = Date.now(); s.base = ver; s.date0 = opened;
      try {
        box.setItem(key, JSON.stringify(s));
        var d = new Date();
        hint.textContent = '草稿已自动保存 ' + ('0' + d.getHours()).slice(-2) + ':' + ('0' + d.getMinutes()).slice(-2);
      } catch (e) {
        hint.textContent = '内容太大，浏览器存不下草稿，请及时保存';
      }
    }
    function apply(s) {
      fields.forEach(function (n) { if (s[n] !== undefined) form.elements[n].value = s[n]; });
      if (form.elements.category.selectedIndex < 0) form.elements.category.value = '0'; // 分类已经删掉了
      boxes.forEach(function (n) { if (s[n] !== undefined) form.elements[n].checked = !!s[n]; });
      syncLock();
      ta.value = s.content || '';
      dirty = true;
      updateCount();
      return source() ? Promise.resolve() : loadMarkdown(ta.value);
    }
    function when(t) {
      var d = new Date(t), p = function (n) { return ('0' + n).slice(-2); };
      return (d.getMonth() + 1) + '月' + d.getDate() + '日 ' + p(d.getHours()) + ':' + p(d.getMinutes());
    }
    function start() {
      if (!box) return;
      // 上一次提交已经保存成功：它的草稿没用了
      try {
        var done = sessionStorage.getItem(PENDING);
        if (done && form.dataset.justSaved) { del(done); sessionStorage.removeItem(PENDING); }
      } catch (e) { /* 忽略 */ }
      var now = Date.now();
      keys(PRE).forEach(function (k) {
        var s = parse(k);
        if (!s || !s.t || now - s.t > 30 * 864e5) del(k); // 超过 30 天的清理掉
      });
      keys(LIVE).forEach(function (k) { if (now - Number(get(k)) > 90000) del(k); });
      initial = snapshot();
      // 另一个标签页正在写的不动，免得两边互相覆盖
      var found = keys(prefix).filter(function (k) { return !get(LIVE + k); })
        .map(function (k) { return { k: k, s: parse(k) }; })
        .sort(function (a, b) { return b.s.t - a.s.t; })[0];
      key = found ? found.k : prefix + now.toString(36) + Math.random().toString(36).slice(2, 8);
      beat();
      setInterval(beat, 20000);
      window.addEventListener('pagehide', function () { if (timer) write(); del(LIVE + key); });
      window.addEventListener('pageshow', function (e) { if (e.persisted) beat(); });
      var giveUp = $('#conflictDrop');
      if (giveUp) giveUp.addEventListener('click', function () { clearTimeout(timer); timer = null; paused = true; submitting = true; del(key); });
      if (form.dataset.unsaved) { initial = {}; write(); return; } // 提交没通过，页面上就是刚才的内容
      if (!found) return;
      // 新文章的发布时间没手动改过的话，用现在的时间，不用当时打开页面的时间
      if (!ver && found.s.date === found.s.date0) found.s.date = initial.date;
      if (same(found.s, initial)) { del(found.k); return; }

      var use = $('#draftUse'), drop = $('#draftDrop'), text = $('#draftText'), stale = found.s.base !== ver;
      var before = initial;
      if (stale) {
        paused = true; // 还没决定用哪一份之前，不要覆盖这份草稿
        text.textContent = '这个浏览器里有一份 ' + when(found.s.t) + ' 没保存的草稿，但文章后来又保存过。下面显示的是已保存的版本。';
        use.hidden = false;
      } else {
        text.textContent = '已恢复 ' + when(found.s.t) + ' 没保存的内容，还没有提交到服务器，记得点“保存”。';
        apply(found.s);
      }
      bar.hidden = false;
      use.addEventListener('click', function () {
        paused = false; bar.hidden = true;
        apply(found.s).then(write);
      });
      drop.addEventListener('click', function () {
        bar.hidden = true;
        if (paused) { paused = false; del(key); if (dirty) write(); return; }
        apply(before).then(function () { clearTimeout(timer); timer = null; del(key); hint.textContent = ''; dirty = false; });
      });
    }
    return {
      start: start,
      touch: function () { if (box && !timer) timer = setTimeout(write, 1000); },
      submitting: function () {
        if (!box) return;
        write();
        try { sessionStorage.setItem(PENDING, key); } catch (e) { /* 忽略 */ }
      }
    };
  })();

  /* 全屏 / 更多设置 */
  var fullBtn = $('#edFull', form);
  function setFull(on) {
    form.classList.toggle('is-full', on);
    document.documentElement.classList.toggle('ed-noscroll', on);
    fullBtn.setAttribute('aria-pressed', on ? 'true' : 'false');
  }
  fullBtn.addEventListener('click', function () { setFull(!form.classList.contains('is-full')); (source() ? ta : ed).focus(); });
  var moreBtn = $('#edMore', form), settings = $('#edSettings', form);
  moreBtn.addEventListener('click', function () {
    settings.hidden = !settings.hidden;
    moreBtn.setAttribute('aria-expanded', settings.hidden ? 'false' : 'true');
    if (!settings.hidden) $('input:not([type=hidden]):not(:disabled)', settings).focus();
  });
  var linkBox = $('#postLink', form);
  if (linkBox) linkBox.addEventListener('focus', function () { linkBox.select(); });
  var lock = $('.ed-lock input', form);
  var syncLock = function () {
    var l = lock.closest('label');
    l.classList.toggle('is-on', lock.checked);
    l.title = lock.checked ? '非公开：只有登录后才能看到（点击改为公开）' : '公开（点击改为非公开，只有登录后才能看到）';
  };
  lock.addEventListener('change', syncLock);
  syncLock();

  /* =========================================================
     可视化模式的命令
     ========================================================= */
  function exec(cmd, val) { return document.execCommand(cmd, false, val === undefined ? null : val); }
  try { exec('defaultParagraphSeparator', 'p'); exec('styleWithCSS', false); } catch (e) { /* 忽略 */ }

  function selectedBlocks() {
    var r = range();
    if (!r) return [];
    var a = topBlock(r.startContainer), b = topBlock(r.endContainer);
    if (!a) return [];
    var out = [a];
    while (a !== b && a.nextElementSibling) { a = a.nextElementSibling; out.push(a); }
    return out;
  }

  function setHeading(tag) {
    mutate(function () {
      if (current('pre')) toggleCodeBlock();
      exec('formatBlock', '<' + tag + '>');
    });
  }

  function toggleInlineCode() {
    var code = current('code');
    var r0 = range();
    if (code && !current('pre') && r0 && r0.collapsed && !textAfter(code, r0).replace(/\u200b/g, '').length) {
      // 光标在行内代码末尾：跳出代码，继续输入普通文字
      mutate(function () {
        var zw = document.createTextNode('\u200b');
        code.after(zw);
        sel.collapse(zw, 1);
      });
      return;
    }
    if (code && !current('pre')) {
      mutate(function () {
        var t = document.createTextNode(code.textContent);
        code.replaceWith(t);
        var r = document.createRange(); r.selectNodeContents(t); sel.removeAllRanges(); sel.addRange(r);
      });
      return;
    }
    var r = range();
    if (!r || current('pre')) return;
    mutate(function () {
      var text = r.toString().replace(/\n/g, ' ');
      var c = document.createElement('code');
      c.textContent = text || '​';
      r.deleteContents();
      r.insertNode(c);
      var nr = document.createRange();
      if (text) { nr.setStartAfter(c); nr.collapse(true); var zw = document.createTextNode('​'); nr.insertNode(zw); nr.setStartAfter(zw); nr.collapse(true); }
      else { nr.selectNodeContents(c); nr.collapse(false); }
      sel.removeAllRanges(); sel.addRange(nr);
    });
  }

  function keepCaret(fn) {
    var r = range(), a = r && { sn: r.startContainer, so: r.startOffset, en: r.endContainer, eo: r.endOffset };
    fn();
    if (a && inEditor(a.sn) && inEditor(a.en)) {
      try { var nr = document.createRange(); nr.setStart(a.sn, a.so); nr.setEnd(a.en, a.eo); sel.removeAllRanges(); sel.addRange(nr); } catch (e) { /* 忽略 */ }
    }
  }

  // 把列表里选中的几项还原成段落（列表从中间断开）
  function unlistItems(list, items) {
    var kids = Array.prototype.slice.call(list.children);
    var last = kids.indexOf(items[items.length - 1]);
    var rest = document.createElement(list.nodeName.toLowerCase());
    kids.slice(last + 1).forEach(function (k) { rest.appendChild(k); });
    var out = [];
    items.forEach(function (li) {
      var p = document.createElement('p'), tail = [];
      Array.prototype.slice.call(li.childNodes).forEach(function (n) {
        if (isBlock(n)) tail.push(n); else p.appendChild(n);
      });
      if (!p.textContent && !$('img,br,.file-link', p)) p.appendChild(document.createElement('br'));
      out.push(p);
      out.push.apply(out, tail);
      li.remove();
    });
    var anchor = list;
    out.forEach(function (n) { anchor.after(n); anchor = n; });
    if (rest.children.length) anchor.after(rest);
    if (!list.children.length) list.remove();
  }

  function toggleList(kind) {
    mutate(function () {
      if (current('pre')) toggleCodeBlock();
      var wantTag = kind === 'ol' ? 'OL' : 'UL', wantTask = kind === 'task';
      var li = current('li'), list = li && li.parentNode;
      if (list) {
        var r = range();
        var items = $$(':scope > li', list).filter(function (x) { return x === li || (r && r.intersectsNode(x)); });
        var isTask = li.classList.contains('task');
        if (list.nodeName === wantTag && isTask === wantTask) {
          keepCaret(function () { unlistItems(list, items); });
          return;
        }
        keepCaret(function () {
          if (list.nodeName !== wantTag) {
            var nl = document.createElement(wantTag.toLowerCase());
            while (list.firstChild) nl.appendChild(list.firstChild);
            list.replaceWith(nl);
            list = nl;
          }
          $$(':scope > li', list).forEach(function (x) {
            x.classList.toggle('task', wantTask);
            if (!wantTask) x.removeAttribute('data-checked');
          });
        });
        return;
      }
      var bs = selectedBlocks().filter(function (x) { return /^(P|DIV|H[1-6])$/.test(x.nodeName); });
      if (!bs.length) return;
      keepCaret(function () {
        makeList(bs[0], wantTag === 'OL', 1, wantTask, false);
        var first = bs[0];
        var lst = null;
        bs.slice(1).forEach(function (blk) {
          if (!lst) {
            var cur = current('li');
            lst = cur && cur.parentNode;
          }
          if (!lst) return;
          var nli = document.createElement('li');
          while (blk.firstChild) nli.appendChild(blk.firstChild);
          if (wantTask) nli.classList.add('task');
          lst.appendChild(nli);
          blk.remove();
        });
        void first;
      });
    });
  }

  function toggleQuote() {
    mutate(function () {
      var q = current('blockquote');
      if (q) {
        var first = q.firstChild;
        while (q.firstChild) q.parentNode.insertBefore(q.firstChild, q);
        q.remove();
        if (first && !range()) placeCaret(first, false);
        return;
      }
      var bs = selectedBlocks();
      if (!bs.length) return;
      var r = range(), a = r && { n: r.startContainer, o: r.startOffset, en: r.endContainer, eo: r.endOffset };
      var bq = document.createElement('blockquote');
      bs[0].parentNode.insertBefore(bq, bs[0]);
      bs.forEach(function (b) {
        if (b.nodeName === 'DIV') { var p = document.createElement('p'); while (b.firstChild) p.appendChild(b.firstChild); b.replaceWith(p); b = p; }
        bq.appendChild(b);
      });
      if (a) { var nr = document.createRange(); nr.setStart(a.n, a.o); nr.setEnd(a.en, a.eo); sel.removeAllRanges(); sel.addRange(nr); }
    });
  }

  function toggleCodeBlock(lang) {
    var pre = current('pre');
    if (pre) {
      // 代码块 → 普通段落，每行一段
      var lines = codeText(pre).replace(/\n$/, '').split('\n');
      var frag = document.createDocumentFragment(), first = null;
      lines.forEach(function (l) {
        var p = document.createElement('p');
        if (l) p.textContent = l; else p.appendChild(document.createElement('br'));
        if (!first) first = p;
        frag.appendChild(p);
      });
      pre.replaceWith(frag);
      placeCaret(first, false);
      return;
    }
    var bs = selectedBlocks();
    var r = range();
    if (!r) return;
    var np = document.createElement('pre');
    setPreLang(np, lang || '');
    if (!bs.length || (bs.length === 1 && isEmptyBlock(bs[0]))) {
      np.textContent = '\n';
      if (bs[0]) bs[0].replaceWith(np); else ed.appendChild(np);
    } else if (bs.length === 1 && !/^(UL|OL|TABLE|BLOCKQUOTE)$/.test(bs[0].nodeName) && !r.collapsed && textBefore(bs[0], r).trim()) {
      // 选中了一段话中间的一部分：拆开，选中部分单独成代码块
      var text = r.toString();
      r.deleteContents();
      var after = document.createRange();
      after.selectNodeContents(bs[0]); after.setStart(r.endContainer, r.endOffset);
      var tail = after.extractContents();
      var p2 = document.createElement(bs[0].nodeName === 'DIV' ? 'p' : bs[0].nodeName.toLowerCase());
      p2.appendChild(tail);
      np.textContent = text + '\n';
      bs[0].after(np);
      if (p2.textContent.trim() || $('img', p2)) np.after(p2);
    } else {
      var text2 = bs.map(function (b) { return b.nodeName === 'PRE' ? codeText(b).replace(/\n$/, '') : (b.innerText || b.textContent).replace(/\n$/, ''); }).join('\n');
      np.textContent = text2 + '\n';
      bs[0].before(np);
      bs.forEach(function (b) { b.remove(); });
    }
    var cr = document.createRange();
    cr.setStart(np.firstChild, Math.max(0, np.firstChild.nodeValue.length - 1));
    cr.collapse(true);
    sel.removeAllRanges(); sel.addRange(cr);
    ensureTail(ed);
  }

  function insertAfterBlock(nodes, caretTarget) {
    var r = range();
    var b = r ? topBlock(r.startContainer) : ed.lastElementChild;
    var frag = document.createDocumentFragment();
    nodes.forEach(function (n) { frag.appendChild(n); });
    if (b && b.nodeName === 'P' && isEmptyBlock(b)) b.replaceWith(frag);
    else if (b) b.after(frag);
    else ed.appendChild(frag);
    ensureTail(ed);
    if (caretTarget) placeCaret(caretTarget, true);
  }

  function insertHR() {
    mutate(function () {
      var p = emptyP();
      insertAfterBlock([document.createElement('hr'), p], p);
    });
  }

  function insertTable() {
    mutate(function () {
      var t = document.createElement('table');
      t.innerHTML = '<thead><tr><th>列 1</th><th>列 2</th><th>列 3</th></tr></thead><tbody><tr><td><br></td><td><br></td><td><br></td></tr><tr><td><br></td><td><br></td><td><br></td></tr></tbody>';
      insertAfterBlock([t], null);
      var th = $('th', t);
      var r = document.createRange(); r.selectNodeContents(th);
      sel.removeAllRanges(); sel.addRange(r);
    });
  }

  function cmd(name) {
    if (source()) return srcCmd(name);
    restoreRange();
    switch (name) {
      case 'undo': return undo();
      case 'redo': return redo();
      case 'bold': case 'italic':
        if (current('pre')) return;
        return mutate(function () { exec(name); });
      case 'strike':
        if (current('pre')) return;
        return mutate(function () { exec('strikeThrough'); });
      case 'code': return toggleInlineCode();
      case 'ul': case 'ol': case 'task': return toggleList(name);
      case 'quote': return toggleQuote();
      case 'codeblock': return mutate(function () { toggleCodeBlock(langSel.value); });
      case 'hr': return insertHR();
      case 'table': return insertTable();
      case 'link': return editLink();
      case 'library': return pickFiles();
    }
  }

  /* ---------- 链接弹窗 ---------- */
  function linkDialog(text, url, cb) {
    var prev = document.activeElement;
    var ov = document.createElement('div');
    ov.className = 'modal-overlay';
    ov.innerHTML = '<form class="modal" role="dialog" aria-modal="true" aria-labelledby="lnkTitle" novalidate>' +
      '<h2 class="modal-title" id="lnkTitle"></h2>' +
      '<div class="field"><label for="lnkText">显示文字</label><input id="lnkText" autocomplete="off"></div>' +
      '<div class="field"><label for="lnkUrl">链接地址</label><input id="lnkUrl" placeholder="https://" autocomplete="off" inputmode="url"></div>' +
      '<div class="modal-actions"><button type="button" class="btn btn-secondary btn-unlink" hidden>移除链接</button><span class="spacer"></span>' +
      '<button type="button" class="btn btn-secondary" data-v="0">取消</button><button type="submit" class="btn btn-primary">确定</button></div></form>';
    $('.modal-title', ov).textContent = url ? '编辑链接' : '插入链接';
    var ti = $('#lnkText', ov), ui = $('#lnkUrl', ov), unlink = $('.btn-unlink', ov);
    ti.value = text || ''; ui.value = url || '';
    if (url) unlink.hidden = false;
    function close(v) {
      document.removeEventListener('keydown', onKey, true);
      ov.remove();
      if (prev && prev.focus) prev.focus();
      if (v) cb(v);
    }
    function onKey(e) { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close(null); } }
    document.addEventListener('keydown', onKey, true);
    ov.addEventListener('mousedown', function (e) { if (e.target === ov) close(null); });
    $('[data-v="0"]', ov).addEventListener('click', function () { close(null); });
    unlink.addEventListener('click', function () { close({ unlink: true }); });
    $('form', ov).addEventListener('submit', function (e) {
      e.preventDefault();
      var u = ui.value.trim();
      if (!u) { ui.focus(); return; }
      if (!/^(https?:|mailto:|\/|#|\.)/i.test(u)) u = (/^[^\s@]+@[^\s@]+$/.test(u) ? 'mailto:' : 'https://') + u;
      close({ text: ti.value.trim(), url: u });
    });
    ($('#modalRoot') || document.body).appendChild(ov);
    (text ? ui : ti).focus();
  }

  function editLink() {
    var a = current('a');
    if (a && a.classList.contains('file-link')) return;
    var r = range();
    if (!r) return;
    var saved = r.cloneRange();
    linkDialog(a ? a.textContent : r.toString(), a ? a.getAttribute('href') : '', function (v) {
      ed.focus({ preventScroll: true });
      sel.removeAllRanges(); sel.addRange(saved);
      mutate(function () {
        if (v.unlink) {
          if (a) { while (a.firstChild) a.parentNode.insertBefore(a.firstChild, a); a.remove(); }
          return;
        }
        if (a) {
          a.setAttribute('href', v.url);
          if (v.text && v.text !== a.textContent) a.textContent = v.text;
          return;
        }
        var na = document.createElement('a');
        na.setAttribute('href', v.url);
        var cur = range();
        if (cur && !cur.collapsed && (!v.text || v.text === cur.toString())) {
          na.appendChild(cur.extractContents());
        } else {
          if (cur) cur.deleteContents();
          na.textContent = v.text || v.url;
        }
        (cur || saved).insertNode(na);
        var nr = document.createRange(); nr.setStartAfter(na); nr.collapse(true);
        sel.removeAllRanges(); sel.addRange(nr);
      });
    });
  }

  /* ---------- 插入上传 / 附件库里的文件 ---------- */
  function mdFor(f) {
    var label = (f.name || '文件').replace(/[\[\]\\]/g, '');
    if (f.isImage) return '![' + label.replace(/\.[^.]+$/, '') + '](' + f.url + ')';
    return '[' + label + '](' + f.url + ')';
  }

  function insertRendered(html, asBlocks) {
    var box = sanitizeRendered(html);
    var nodes = Array.prototype.slice.call(box.childNodes);
    if (!nodes.length) return;
    mutate(function () {
      restoreRange();
      var r = range();
      var block = r && textBlock(r.startContainer);
      var singleInline = !asBlocks && nodes.length === 1 && nodes[0].nodeName === 'P';
      if (singleInline && r && block && block.nodeName !== 'PRE') {
        var frag = document.createDocumentFragment(), last = null;
        while (nodes[0].firstChild) { last = nodes[0].firstChild; frag.appendChild(last); }
        r.deleteContents();
        r.insertNode(frag);
        if (last) { var nr = document.createRange(); nr.setStartAfter(last); nr.collapse(true); sel.removeAllRanges(); sel.addRange(nr); }
        return;
      }
      if (r && !r.collapsed) r.deleteContents();
      var lastNode = nodes[nodes.length - 1];
      var top = r ? topBlock(r.startContainer) : null;
      if (top && top.nodeName === 'P' && !isEmptyBlock(top) && r && r.collapsed && textAfter(top, r).trim()) {
        // 光标在段落中间：把段落拆开，插在中间
        var after = document.createRange();
        after.selectNodeContents(top); after.setStart(r.startContainer, r.startOffset);
        var tail = document.createElement('p');
        tail.appendChild(after.extractContents());
        top.after(tail);
      }
      insertAfterBlock(nodes, null);
      var p = lastNode.nodeName === 'P' && !$('.file-link', lastNode) ? lastNode : lastNode.nextElementSibling;
      if (p) placeCaret(p, false);
    });
  }
  function sanitizeRendered(html) {
    var box = document.createElement('div');
    box.innerHTML = html;
    clean(box);
    var last = box.lastElementChild;
    if (last && last.nodeName === 'P' && isEmptyBlock(last)) last.remove();
    return box;
  }

  function insertFiles(list) {
    if (!list.length) return;
    var md = list.map(mdFor).join('\n\n');
    if (source()) return srcInsert(list.map(mdFor).join('\n') + '\n');
    render(md).then(function (html) { insertRendered(html, true); }, function (err) { toast(err.message, 'error', 5000); });
  }

  function pickFiles() {
    if (!window.goblogOpenPicker) return;
    saveRange();
    var srcPos = source() ? [ta.selectionStart, ta.selectionEnd] : null;
    window.goblogOpenPicker(function (files) {
      if (srcPos) { ta.focus(); ta.setSelectionRange(srcPos[0], srcPos[1]); }
      insertFiles(files);
    });
  }

  function uploadAndInsert(files) {
    if (!window.goblogUploadAll || !files || !files.length) return;
    saveRange();
    var srcPos = source() ? [ta.selectionStart, ta.selectionEnd] : null;
    window.goblogUploadAll(files, statusEl).then(function (res) {
      res = res.filter(function (x) { return x && x.url; });
      if (!res.length) return;
      if (srcPos) { ta.focus(); ta.setSelectionRange(srcPos[0], srcPos[1]); }
      insertFiles(res);
      toast(window.goblogUploadSummary ? window.goblogUploadSummary(res) : '上传成功', 'success', res.some(function (x) { return x.private; }) ? 9000 : res.some(function (x) { return x.dup; }) ? 4500 : 2500);
    });
  }
  var fileInput = $('#upload-input', form);
  fileInput.addEventListener('change', function () { uploadAndInsert(fileInput.files); fileInput.value = ''; });

  /* ---------- 工具栏 ---------- */
  toolbar.addEventListener('mousedown', function (e) {
    var b = e.target.closest('button');
    if (b && !source()) { saveRange(); e.preventDefault(); } // 不让按钮抢走编辑区的焦点和选区
  });
  toolbar.addEventListener('click', function (e) {
    var b = e.target.closest('[data-cmd]');
    if (!b || b.disabled) return;
    cmd(b.getAttribute('data-cmd'));
    updateActive();
  });
  ed.addEventListener('blur', saveRange);

  var hBtn = $('#edHeading', form), hMenu = $('#edHeadingMenu', form);
  function closeMenu() { hMenu.hidden = true; hBtn.setAttribute('aria-expanded', 'false'); }
  hBtn.addEventListener('click', function () {
    var open = hMenu.hidden;
    hMenu.hidden = !open;
    hBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
    if (open) {
      var h = source() ? null : current('h1,h2,h3,h4');
      $$('button', hMenu).forEach(function (x) { x.classList.toggle('is-on', h ? x.dataset.block === h.nodeName.toLowerCase() : x.dataset.block === 'p'); });
      var on = $('.is-on', hMenu) || $('button', hMenu);
      on.focus();
    }
  });
  hMenu.addEventListener('click', function (e) {
    var b = e.target.closest('[data-block]');
    if (!b) return;
    closeMenu();
    if (source()) { srcHeading(b.dataset.block); return; }
    restoreRange();
    setHeading(b.dataset.block);
    updateActive();
  });
  hMenu.addEventListener('keydown', function (e) {
    var items = $$('button', hMenu), i = items.indexOf(document.activeElement);
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      items[(i + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length].focus();
    } else if (e.key === 'Escape') { e.preventDefault(); closeMenu(); hBtn.focus(); }
  });
  document.addEventListener('mousedown', function (e) {
    if (!hMenu.hidden && !e.target.closest('.ed-menu-wrap')) closeMenu();
  });

  langSel.addEventListener('mousedown', saveRange);
  langSel.addEventListener('focus', function () { if (!source() && range()) saveRange(); });
  langSel.addEventListener('change', function () {
    var lang = langSel.value;
    if (source()) { srcCodeBlock(lang); return; }
    restoreRange();
    var pre = current('pre');
    if (pre) {
      mutate(function () { setPreLang(pre, lang); });
      restoreRange();
    } else {
      mutate(function () { toggleCodeBlock(lang); });
    }
    updateActive();
  });

  function updateActive() {
    var st = {};
    if (!source() && range()) {
      var r = range();
      var anc = r.startContainer;
      var has = function (s) { return !!closest(anc, s); };
      var li = closest(anc, 'li');
      st = {
        bold: has('strong,b'),
        italic: has('em,i'),
        strike: has('s,del,strike'),
        code: has('code') && !has('pre'),
        link: has('a'),
        ul: !!li && li.parentNode.nodeName === 'UL' && !li.classList.contains('task'),
        task: !!li && li.classList.contains('task'),
        ol: !!li && li.parentNode.nodeName === 'OL',
        quote: has('blockquote'),
        codeblock: has('pre')
      };
      var pre = closest(anc, 'pre');
      var v = pre ? (pre.getAttribute('data-lang') || '') : '';
      if (pre && !LANGS[v]) v = LANG_ALIAS[v.toLowerCase()] || v.toLowerCase();
      if (pre && v && !$('option[value="' + CSS.escape(v) + '"]', langSel)) {
        var o = document.createElement('option'); o.value = v; o.textContent = v; langSel.appendChild(o);
      }
      langSel.value = pre ? v : '';
      hBtn.classList.toggle('is-active', has('h1,h2,h3,h4,h5,h6'));
    }
    $$('[data-cmd]', toolbar).forEach(function (b) {
      var on = !!st[b.getAttribute('data-cmd')];
      b.classList.toggle('is-active', on);
      if (b.getAttribute('data-cmd') !== 'undo' && b.getAttribute('data-cmd') !== 'redo' && b.getAttribute('data-cmd') !== 'library') b.setAttribute('aria-pressed', on ? 'true' : 'false');
    });
  }
  document.addEventListener('selectionchange', function () {
    if (source() || !range()) return;
    updateActive();
  });

  /* =========================================================
     可视化模式的键盘、粘贴、拖放
     ========================================================= */
  // 代码块里手动插入纯文本，避免浏览器把换行变成 <br> 或新段落
  function preInsert(text) {
    var r = range();
    if (!r) return;
    var pre = closest(r.startContainer, 'pre');
    r.deleteContents();
    var t = document.createTextNode(text);
    r.insertNode(t);
    if (!pre) {
      var nr = document.createRange(); nr.setStartAfter(t); nr.collapse(true);
      sel.removeAllRanges(); sel.addRange(nr);
      changed();
      return;
    }
    var cr = document.createRange();
    cr.selectNodeContents(pre); cr.setEndAfter(t);
    var n = cr.toString().length;
    pre.normalize();
    // 光标落在代码块最末尾的换行之后时，要再补一个换行，浏览器才会显示出新的一行
    if (codeText(pre).length === n && /\n$/.test(text)) pre.appendChild(document.createTextNode('\n'));
    pre.normalize();
    var pos = locate(pre, n);
    if (pos) sel.collapse(pos.n, pos.o);
    changed();
  }

  function exitBlockAfter(block) {
    var p = emptyP();
    block.after(p);
    placeCaret(p, true);
  }

  function markdownShortcut(block, r) {
    // 只在段落开头输入：# 、- 、1. 、> 、[ ] 、```
    if (!block || block.nodeName !== 'P' || block.parentNode !== ed && block.parentNode.nodeName !== 'BLOCKQUOTE') return false;
    var before = textBefore(block, r);
    if (/[\s\S]*\n/.test(before)) return false;
    var m;
    var strip = function (n) {
      var rr = document.createRange();
      rr.selectNodeContents(block);
      var pos = locate(block, n);
      if (pos) rr.setEnd(pos.n, pos.o);
      rr.deleteContents();
      if (!block.textContent && !$('img,br,.file-link', block)) { block.textContent = ''; block.appendChild(document.createElement('br')); }
      placeCaret(block, true);
    };
    if ((m = /^(#{1,6})$/.exec(before))) {
      mutate(function () { strip(m[1].length); exec('formatBlock', '<h' + m[1].length + '>'); });
      return true;
    }
    if (/^[-*+]$/.test(before)) { mutate(function () { strip(1); makeList(block, false); }); return true; }
    if ((m = /^(\d{1,9})[.)]$/.exec(before))) {
      var start = parseInt(m[1], 10);
      mutate(function () { strip(m[0].length); makeList(block, true, start); });
      return true;
    }
    if (/^\[[ xX]?\]$/.test(before) || /^[-*+] \[[ xX]?\]$/.test(before)) {
      var checked = /x/i.test(before);
      mutate(function () { strip(before.length); makeList(block, false, 1, true, checked); });
      return true;
    }
    if (before === '>' && block.parentNode === ed) {
      mutate(function () {
        strip(1);
        var bq = document.createElement('blockquote');
        block.before(bq); bq.appendChild(block);
        placeCaret(block, true);
      });
      return true;
    }
    return false;
  }
  // 把一个段落变成列表项；紧挨着同类列表时接在后面
  function makeList(block, ordered, start, task, checked) {
    var tag = ordered ? 'OL' : 'UL';
    var li = document.createElement('li');
    while (block.firstChild) li.appendChild(block.firstChild);
    if (!li.textContent && !$('br,img', li)) li.appendChild(document.createElement('br'));
    if (task) { li.classList.add('task'); if (checked) li.setAttribute('data-checked', ''); }
    var prev = block.previousElementSibling;
    var list;
    if (prev && prev.nodeName === tag && (!ordered || start === 1 || !start) && !!(prev.lastElementChild && prev.lastElementChild.classList.contains('task')) === !!task) {
      list = prev;
      list.appendChild(li);
      block.remove();
    } else {
      list = document.createElement(tag.toLowerCase());
      if (ordered && start && start !== 1) list.setAttribute('start', String(start));
      list.appendChild(li);
      block.replaceWith(list);
    }
    placeCaret(li, true);
  }

  // 在 block 里找到第 n 个字符的位置
  function locate(block, n) {
    var w = document.createTreeWalker(block, NodeFilter.SHOW_TEXT), t;
    while ((t = w.nextNode())) {
      if (n <= t.nodeValue.length) return { n: t, o: n };
      n -= t.nodeValue.length;
    }
    return null;
  }

  function enterShortcut(block, r) {
    if (!block || block.nodeName !== 'P' || textAfter(block, r).trim()) return false;
    var t = block.textContent.trim();
    var m = /^(`{3,}|~{3,})\s*([A-Za-z0-9_+#-]*)$/.exec(t);
    if (m) {
      mutate(function () {
        var pre = document.createElement('pre');
        setPreLang(pre, m[2]);
        pre.textContent = '\n';
        block.replaceWith(pre);
        var cr = document.createRange(); cr.setStart(pre.firstChild, 0); cr.collapse(true);
        sel.removeAllRanges(); sel.addRange(cr);
        ensureTail(ed);
      });
      return true;
    }
    if (/^(-{3,}|\*{3,}|_{3,})$/.test(t.replace(/ /g, '')) && block.parentNode === ed) {
      mutate(function () {
        var p = emptyP(), hr = document.createElement('hr');
        block.replaceWith(hr);
        hr.after(p);
        placeCaret(p, true);
      });
      return true;
    }
    if ((m = /^\|(.+)\|$/.exec(t)) && block.parentNode === ed) {
      var heads = m[1].split('|').map(function (s) { return s.trim(); });
      if (heads.length >= 2) {
        mutate(function () {
          var tb = document.createElement('table');
          var th = heads.map(function (h) { var c = document.createElement('th'); c.textContent = h; return c.outerHTML; }).join('');
          var td = heads.map(function () { return '<td><br></td>'; }).join('');
          tb.innerHTML = '<thead><tr>' + th + '</tr></thead><tbody><tr>' + td + '</tr></tbody>';
          block.replaceWith(tb);
          ensureTail(ed);
          placeCaret($('td', tb), true);
        });
        return true;
      }
    }
    return false;
  }

  function cellNav(cell, back) {
    var cells = $$('th,td', cell.closest('table'));
    var i = cells.indexOf(cell) + (back ? -1 : 1);
    if (i < 0) return;
    if (i >= cells.length) {
      mutate(function () {
        var tr = cell.parentNode, nr = document.createElement('tr');
        for (var k = 0; k < tr.children.length; k++) { var td = document.createElement('td'); td.appendChild(document.createElement('br')); nr.appendChild(td); }
        var body = $('tbody', cell.closest('table'));
        if (!body) { body = document.createElement('tbody'); cell.closest('table').appendChild(body); }
        body.appendChild(nr);
        placeCaret(nr.firstChild, true);
      });
      return;
    }
    var r = document.createRange(); r.selectNodeContents(cells[i]);
    sel.removeAllRanges(); sel.addRange(r);
  }

  ed.addEventListener('keydown', function (e) {
    var mod = e.ctrlKey || e.metaKey;
    var k = e.key.toLowerCase();
    if (e.isComposing || e.keyCode === 229) return;
    if (mod && !e.altKey) {
      if (k === 'z' && !e.shiftKey) { e.preventDefault(); undo(); return; }
      if (k === 'y' || (k === 'z' && e.shiftKey)) { e.preventDefault(); redo(); return; }
      if (k === 'b' || k === 'i') { e.preventDefault(); cmd(k === 'b' ? 'bold' : 'italic'); return; }
      if (k === 'u') { e.preventDefault(); return; } // Markdown 没有下划线
      if (k === 'k') { e.preventDefault(); cmd('link'); return; }
      if (k === 'e') { e.preventDefault(); cmd('code'); return; }
      if (e.shiftKey && k === 'x') { e.preventDefault(); cmd('strike'); return; }
      if (/^[0-4]$/.test(k) && e.altKey === false && e.shiftKey === false) {
        // Ctrl+0~4：正文 / 标题 1~4
        e.preventDefault(); setHeading(k === '0' ? 'p' : 'h' + k); return;
      }
    }
    var r = range();
    if (!r) return;
    var pre = closest(r.startContainer, 'pre');
    var block = textBlock(r.startContainer);

    if (pre) {
      if (e.key === 'Enter' && mod) { e.preventDefault(); mutate(function () { exitBlockAfter(pre); }); return; }
      if (e.key === 'Enter') {
        e.preventDefault();
        var text = codeText(pre), before = textBefore(pre, r);
        var atEnd = !textAfter(pre, r).replace(/\n$/, '').length;
        if (atEnd && r.collapsed && /\n\n$/.test(before) && before.trim()) {
          // 末尾连续两个空行再回车：跳出代码块
          mutate(function () {
            pre.textContent = text.replace(/\n+$/, '') + '\n';
            if (pre.nextElementSibling && pre.nextElementSibling.nodeName === 'P' && isEmptyBlock(pre.nextElementSibling)) placeCaret(pre.nextElementSibling, true);
            else exitBlockAfter(pre);
          });
          return;
        }
        var indent = (/(^|\n)([ \t]*)[^\n]*$/.exec(before) || [])[2] || '';
        if (histTimer === null) record();
        preInsert('\n' + indent);
        recordSoon();
        return;
      }
      if (e.key === 'Tab') {
        e.preventDefault();
        if (e.shiftKey) {
          var b4 = textBefore(pre, r), ls = b4.lastIndexOf('\n') + 1;
          var lineStart = locate(pre, ls), lead = /^( {1,4}|\t)/.exec(b4.slice(ls) + textAfter(pre, r).split('\n')[0]);
          if (lineStart && lead) {
            var dr = document.createRange(); dr.setStart(lineStart.n, lineStart.o);
            var endPos = locate(pre, ls + lead[0].length);
            if (endPos) { dr.setEnd(endPos.n, endPos.o); dr.deleteContents(); pre.normalize(); recordSoon(); changed(); }
          }
          return;
        }
        preInsert('    ');
        recordSoon();
        return;
      }
      if (e.key === 'Backspace' && r.collapsed && !codeText(pre).replace(/\n/g, '').length) {
        e.preventDefault();
        mutate(function () { var p = emptyP(); pre.replaceWith(p); placeCaret(p, true); });
        return;
      }
      if ((e.key === 'ArrowDown' || e.key === 'ArrowRight') && !pre.nextElementSibling && !textAfter(pre, r).replace(/\n$/, '').length) {
        e.preventDefault();
        mutate(function () { exitBlockAfter(pre); });
        return;
      }
      return;
    }

    if (e.key === 'ArrowRight' && r.collapsed && !e.shiftKey) {
      var ic = closest(r.startContainer, 'code');
      var nx = ic && ic.nextSibling;
      if (ic && !textAfter(ic, r).replace(/\u200b/g, '').length && !(nx && (nx.nodeType !== 3 || nx.nodeValue.replace(/\u200b/g, '').length))) {
        e.preventDefault(); toggleInlineCode(); return;
      }
    }
    var cell = closest(r.startContainer, 'td,th');
    if (cell && e.key === 'Tab') { e.preventDefault(); cellNav(cell, e.shiftKey); return; }
    if (cell && e.key === 'Enter') { e.preventDefault(); exec('insertLineBreak'); recordSoon(); return; }

    var li = closest(r.startContainer, 'li');
    if (li && e.key === 'Tab') {
      e.preventDefault();
      mutate(function () { exec(e.shiftKey ? 'outdent' : 'indent'); });
      return;
    }

    if (e.key === ' ' && r.collapsed && block && markdownShortcut(block, r)) { e.preventDefault(); return; }

    if (e.key === 'Enter' && !e.shiftKey) {
      if (block && r.collapsed && enterShortcut(block, r)) { e.preventDefault(); return; }
      // 引用里的空行再回车：跳出引用
      var bq = closest(r.startContainer, 'blockquote');
      if (bq && block && block.nodeName === 'P' && block.parentNode === bq && isEmptyBlock(block) && !block.nextElementSibling) {
        e.preventDefault();
        mutate(function () { bq.after(block); placeCaret(block, true); if (!bq.children.length) bq.remove(); });
        return;
      }
      // 标题末尾回车：新起一个普通段落
      var h = closest(r.startContainer, 'h1,h2,h3,h4,h5,h6');
      if (h && r.collapsed && !textAfter(h, r).length) {
        e.preventDefault();
        mutate(function () { exitBlockAfter(h); });
        return;
      }
      // 待办项里回车：新的一项保持未勾选
      if (li && li.classList.contains('task')) {
        setTimeout(function () { var n = current('li'); if (n && n !== li) n.removeAttribute('data-checked'); }, 0);
      }
    }
    if (e.key === 'Enter' && e.shiftKey) { e.preventDefault(); exec('insertLineBreak'); recordSoon(); return; }

    if (e.key === 'Backspace' && r.collapsed && block && !textBefore(block, r).length) {
      var hh = closest(r.startContainer, 'h1,h2,h3,h4,h5,h6');
      if (hh) { e.preventDefault(); mutate(function () { exec('formatBlock', '<p>'); }); return; }
      var q = closest(r.startContainer, 'blockquote');
      if (q && block.parentNode === q && block === q.firstElementChild) {
        e.preventDefault();
        mutate(function () { q.before(block); placeCaret(block, true); if (!q.children.length) q.remove(); });
        return;
      }
      if (li && li.classList.contains('task') && block === li) {
        e.preventDefault();
        mutate(function () { li.classList.remove('task'); li.removeAttribute('data-checked'); });
        return;
      }
    }
  });

  ed.addEventListener('beforeinput', function (e) {
    if (e.inputType === 'historyUndo') { e.preventDefault(); undo(); }
    else if (e.inputType === 'historyRedo') { e.preventDefault(); redo(); }
    else if (e.inputType === 'formatUnderline') e.preventDefault();
  });
  ed.addEventListener('input', function () {
    if (!composing) normalizeRoot();
    recordSoon();
    changed();
  });
  ed.addEventListener('compositionstart', function () { composing = true; });
  ed.addEventListener('compositionend', function () { composing = false; normalizeRoot(); recordSoon(); });

  // 代码块右上角的“复制代码”、待办项的勾选框都是用伪元素画的，按坐标判断点到了哪里
  function preHot(pre, e) {
    var b = pre.getBoundingClientRect();
    return e.clientY - b.top < 34 && b.right - e.clientX < 96;
  }
  function liHot(li, e) {
    var b = li.getBoundingClientRect();
    return e.clientX < b.left + 2 && e.clientX > b.left - 30;
  }
  ed.addEventListener('mousedown', function (e) {
    var pre = e.target.closest && e.target.closest('pre');
    if (pre && inEditor(pre) && e.target === pre && preHot(pre, e)) {
      e.preventDefault();
      copyText(codeText(pre).replace(/\n$/, ''), pre);
      return;
    }
    var li = e.target.closest && e.target.closest('li.task');
    if (li && inEditor(li) && liHot(li, e)) {
      e.preventDefault();
      mutate(function () { li.toggleAttribute('data-checked'); });
    }
  });
  ed.addEventListener('mousemove', function (e) {
    var pre = e.target.closest && e.target.closest('pre');
    var hot = pre && e.target === pre && preHot(pre, e);
    var li = !hot && e.target.closest && e.target.closest('li.task');
    ed.classList.toggle('is-pointing', !!(hot || (li && liHot(li, e))));
  });
  ed.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('a');
    if (a && inEditor(a) && (e.ctrlKey || e.metaKey)) { e.preventDefault(); window.open(a.href, '_blank', 'noopener'); }
    else if (a && a.classList.contains('file-link')) e.preventDefault();
  });

  function copyText(text, pre) {
    var done = function () {
      pre.setAttribute('data-copied', '');
      setTimeout(function () { pre.removeAttribute('data-copied'); }, 1600);
    };
    if (window.goblogCopy) window.goblogCopy(text).then(done, function () { toast('复制失败，请手动选中复制', 'error'); });
  }

  ed.addEventListener('paste', function (e) {
    var cd = e.clipboardData;
    if (!cd) return;
    var files = Array.prototype.slice.call(cd.files || []);
    if (files.length) { e.preventDefault(); uploadAndInsert(files); return; }
    var r = range();
    var html = cd.getData('text/html'), text = cd.getData('text/plain');
    if (r && closest(r.startContainer, 'pre')) {
      e.preventDefault();
      if (histTimer) record();
      preInsert(text.replace(/\r\n?/g, '\n'));
      record();
      return;
    }
    e.preventDefault();
    if (html && !/^\s*$/.test(html.replace(/<[^>]*>/g, ''))) {
      var box = sanitize(html);
      var inlineOnly = box.childNodes.length === 1 && box.firstChild.nodeName === 'P' || !$$(':scope > *', box).some(isBlock);
      if (inlineOnly) {
        var holder = box.firstChild && box.firstChild.nodeName === 'P' ? box.firstChild : box;
        mutate(function () { exec('insertHTML', holder.innerHTML); });
      } else {
        insertRendered(box.innerHTML, true);
      }
      return;
    }
    if (!text) return;
    text = text.replace(/\r\n?/g, '\n');
    // 多行纯文本按 Markdown 排版后插入；单行原样插入
    if (/\n/.test(text.trim()) || /^(#{1,6} |[-*+] |\d+\. |> |```|\|)/.test(text)) {
      render(text).then(function (h) { insertRendered(h, false); }, function (err) { toast(err.message, 'error'); });
    } else {
      exec('insertText', text);
      recordSoon();
    }
  });

  ['dragenter', 'dragover'].forEach(function (t) {
    ed.addEventListener(t, function (e) {
      if (e.dataTransfer && Array.prototype.indexOf.call(e.dataTransfer.types || [], 'Files') >= 0) {
        e.preventDefault(); ed.classList.add('dragover');
      }
    });
  });
  ['dragleave', 'dragend'].forEach(function (t) { ed.addEventListener(t, function () { ed.classList.remove('dragover'); }); });
  ed.addEventListener('drop', function (e) {
    ed.classList.remove('dragover');
    var files = e.dataTransfer && e.dataTransfer.files;
    if (!files || !files.length) return;
    e.preventDefault();
    var pos = document.caretRangeFromPoint ? document.caretRangeFromPoint(e.clientX, e.clientY) : null;
    if (!pos && document.caretPositionFromPoint) {
      var cp = document.caretPositionFromPoint(e.clientX, e.clientY);
      if (cp) { pos = document.createRange(); pos.setStart(cp.offsetNode, cp.offset); pos.collapse(true); }
    }
    if (pos && inEditor(pos.startContainer)) { ed.focus(); sel.removeAllRanges(); sel.addRange(pos); }
    uploadAndInsert(files);
  });

  /* =========================================================
     源码模式：工具栏按钮直接改 Markdown 文本
     ========================================================= */
  function srcInsert(text, selStart, selEnd) {
    ta.focus();
    var s = ta.selectionStart;
    if (!document.execCommand('insertText', false, text)) {
      ta.setRangeText(text, ta.selectionStart, ta.selectionEnd, 'end');
    }
    if (selStart !== undefined) ta.setSelectionRange(s + selStart, s + (selEnd === undefined ? selStart : selEnd));
    ta.dispatchEvent(new Event('input'));
  }
  function srcWrap(left, right, placeholder) {
    var s = ta.selectionStart, e = ta.selectionEnd, v = ta.value;
    var picked = v.slice(s, e);
    if (picked && v.slice(s - left.length, s) === left && v.slice(e, e + right.length) === right) {
      ta.setSelectionRange(s - left.length, e + right.length);
      srcInsert(picked, 0, picked.length);
      return;
    }
    var body = picked || placeholder;
    srcInsert(left + body + right, left.length, left.length + body.length);
  }
  function srcLines(fn) {
    var v = ta.value, s = ta.selectionStart, e = ta.selectionEnd;
    var ls = v.lastIndexOf('\n', s - 1) + 1;
    var le = v.indexOf('\n', e === s ? e : e - 1); if (le < 0) le = v.length;
    var lines = v.slice(ls, le).split('\n');
    var out = fn(lines).join('\n');
    ta.focus();
    ta.setSelectionRange(ls, le);
    srcInsert(out, 0, out.length);
  }
  function srcHeading(tag) {
    var lv = tag === 'p' ? 0 : +tag[1];
    srcLines(function (ls) { return ls.map(function (l) { l = l.replace(/^#{1,6}\s+/, ''); return lv ? new Array(lv + 1).join('#') + ' ' + l : l; }); });
  }
  function srcPrefix(re, make) {
    srcLines(function (ls) {
      var all = ls.every(function (l) { return !l.trim() || re.test(l); });
      return ls.map(function (l, i) { return all ? l.replace(re, '') : (l.trim() ? make(i) + l.replace(/^(\s*)([-*+] (\[[ xX]\] )?|\d+[.)] |> )/, '$1') : l); });
    });
  }
  function srcCodeBlock(lang) {
    var picked = ta.value.slice(ta.selectionStart, ta.selectionEnd);
    var fence = fenceFor(picked);
    var pre = (ta.selectionStart > 0 && ta.value[ta.selectionStart - 1] !== '\n') ? '\n' : '';
    srcInsert(pre + fence + (lang || '') + '\n' + (picked || '') + '\n' + fence + '\n', pre.length + fence.length + (lang || '').length + 1, pre.length + fence.length + (lang || '').length + 1 + picked.length);
  }
  function srcCmd(name) {
    ta.focus();
    switch (name) {
      case 'undo': return document.execCommand('undo');
      case 'redo': return document.execCommand('redo');
      case 'bold': return srcWrap('**', '**', '粗体');
      case 'italic': return srcWrap('*', '*', '斜体');
      case 'strike': return srcWrap('~~', '~~', '删除线');
      case 'code': return srcWrap('`', '`', 'code');
      case 'ul': return srcPrefix(/^[-*+] (?!\[[ xX]\] )/, function () { return '- '; });
      case 'task': return srcPrefix(/^[-*+] \[[ xX]\] /, function () { return '- [ ] '; });
      case 'ol': return srcPrefix(/^\d+[.)] /, function (i) { return (i + 1) + '. '; });
      case 'quote': return srcPrefix(/^> ?/, function () { return '> '; });
      case 'codeblock': return srcCodeBlock(langSel.value);
      case 'hr': return srcInsert('\n\n---\n\n');
      case 'table': return srcInsert('\n| 列 1 | 列 2 | 列 3 |\n| --- | --- | --- |\n|  |  |  |\n', 3, 6);
      case 'link':
        var picked = ta.value.slice(ta.selectionStart, ta.selectionEnd);
        var s = ta.selectionStart, e2 = ta.selectionEnd;
        return linkDialog(picked, '', function (v) {
          if (v.unlink) return;
          ta.focus(); ta.setSelectionRange(s, e2);
          srcInsert('[' + (v.text || v.url).replace(/[\[\]]/g, '') + '](' + linkDest(v.url) + ')');
        });
      case 'library': return pickFiles();
    }
  }

  ta.addEventListener('input', function () { if (source()) changed(); });
  ta.addEventListener('keydown', function (e) {
    var mod = e.ctrlKey || e.metaKey, k = e.key.toLowerCase();
    if (e.key === 'Tab' && !mod && !e.altKey) {
      e.preventDefault();
      if (e.shiftKey) srcLines(function (ls) { return ls.map(function (l) { return l.replace(/^( {1,4}|\t)/, ''); }); });
      else if (ta.selectionStart !== ta.selectionEnd && ta.value.slice(ta.selectionStart, ta.selectionEnd).indexOf('\n') >= 0) srcLines(function (ls) { return ls.map(function (l) { return l ? '    ' + l : l; }); });
      else srcInsert('    ');
      return;
    }
    if (mod && !e.altKey) {
      if (k === 'b') { e.preventDefault(); srcCmd('bold'); }
      else if (k === 'i') { e.preventDefault(); srcCmd('italic'); }
      else if (k === 'k') { e.preventDefault(); srcCmd('link'); }
      else if (k === 'e') { e.preventDefault(); srcCmd('code'); }
    }
  });
  ta.addEventListener('paste', function (e) {
    var files = e.clipboardData && Array.prototype.slice.call(e.clipboardData.files || []);
    if (files && files.length) { e.preventDefault(); uploadAndInsert(files); }
  });
  ['dragenter', 'dragover'].forEach(function (t) {
    ta.addEventListener(t, function (e) {
      if (e.dataTransfer && Array.prototype.indexOf.call(e.dataTransfer.types || [], 'Files') >= 0) { e.preventDefault(); ta.classList.add('dragover'); }
    });
  });
  ['dragleave', 'dragend'].forEach(function (t) { ta.addEventListener(t, function () { ta.classList.remove('dragover'); }); });
  ta.addEventListener('drop', function (e) {
    ta.classList.remove('dragover');
    if (e.dataTransfer && e.dataTransfer.files.length) { e.preventDefault(); uploadAndInsert(e.dataTransfer.files); }
  });

  /* ---------- 全局快捷键 ---------- */
  document.addEventListener('keydown', function (e) {
    var mod = e.ctrlKey || e.metaKey;
    if (mod && !e.altKey && e.key.toLowerCase() === 's') {
      e.preventDefault();
      if (!source()) ta.value = serialize();
      if (form.requestSubmit) form.requestSubmit(); else { submitting = true; form.submit(); }
      return;
    }
    if (e.key === 'Escape' && form.classList.contains('is-full') && !document.querySelector('.modal-overlay')) {
      setFull(false);
    }
  });

  /* =========================================================
     启动
     ========================================================= */
  clean(ed);
  normalizeRoot();
  initialMD = ta.value;
  var want = 'wysiwyg';
  try { want = localStorage.getItem(MODE_KEY) === 'source' ? 'source' : 'wysiwyg'; } catch (e) { /* 忽略 */ }
  form.classList.add('ed-ready');
  if (want === 'source') {
    mode = 'source';
    form.classList.add('is-source');
    syncModeBtns();
  } else {
    ta.hidden = true;
    ed.hidden = false;
  }
  remember(initialMD);
  resetHistory();
  updateCount();
  updateActive();
  dirty = false;
  draft.start();

  window.goblogEditor = {
    toMarkdown: function () { return toMarkdown(ed); },
    htmlToMarkdown: function (html) { var d = document.createElement('div'); d.innerHTML = html; clean(d); return toMarkdown(d); },
    setMode: setMode,
    mode: function () { return mode; }
  };
})();
