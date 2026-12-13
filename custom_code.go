package main

import (
	"crypto/sha256"
	"encoding/hex"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// 自定义代码：站点设置里填写的 CSS 和 JavaScript，只加到前台页面
// （写作台和登录页不加载，写错了也不会把自己关在后台外面）。
// 代码以独立文件 /custom.css、/custom.js 提供，内容安全策略不需要放开内联脚本。

const maxCustomCode = 200 << 10 // 每项最多 200 KB

// CustomCode 是解析好的自定义代码。
type CustomCode struct {
	RawCSS, RawJS string          // 保存的原文（设置页里显示）
	CSS, JS       string          // 实际输出到 /custom.css、/custom.js 的内容
	Scripts       []template.HTML // 外部脚本标签，例如统计代码 <script src="https://...">
	Origins       []string        // 外部脚本的来源，加进内容安全策略
	Version       string          // 内容摘要，用作缓存版本号
	Notes         []string        // 解析时的提示（例如忽略了哪些 HTML）
}

func (c *CustomCode) Empty() bool {
	return c == nil || (c.CSS == "" && c.JS == "" && len(c.Scripts) == 0)
}

var (
	scriptTagRe   = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
	attrRe        = regexp.MustCompile(`([a-zA-Z_:][-a-zA-Z0-9_:.]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?`)
	attrNameOK    = regexp.MustCompile(`^(src|async|defer|type|id|crossorigin|integrity|referrerpolicy|charset|data-[a-z0-9_.:-]+)$`)
	styleTagRe    = regexp.MustCompile(`(?is)^\s*<style\b[^>]*>(.*)</style\s*>\s*$`)
	htmlCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
)

// parseCustomCode 解析设置里填写的代码。JavaScript 一栏既可以直接写脚本，
// 也可以粘贴统计平台给的 <script src="..."></script> 片段。
func parseCustomCode(rawCSS, rawJS string) *CustomCode {
	c := &CustomCode{RawCSS: rawCSS, RawJS: rawJS}
	css := strings.TrimSpace(rawCSS)
	if m := styleTagRe.FindStringSubmatch(css); m != nil { // 带着 <style> 标签粘贴的
		css = strings.TrimSpace(m[1])
	}
	c.CSS = css

	js := strings.TrimSpace(rawJS)
	if scriptTagRe.MatchString(js) {
		var inline []string
		seen := map[string]bool{}
		for _, m := range scriptTagRe.FindAllStringSubmatch(js, -1) {
			attrs, body := m[1], strings.TrimSpace(m[2])
			tag, origin, note := externalScript(attrs)
			if note != "" {
				c.Notes = append(c.Notes, note)
			}
			if tag != "" {
				c.Scripts = append(c.Scripts, tag)
				if origin != "" && !seen[origin] {
					seen[origin] = true
					c.Origins = append(c.Origins, origin)
				}
				continue
			}
			if body != "" {
				inline = append(inline, body)
			}
		}
		rest := htmlCommentRe.ReplaceAllString(scriptTagRe.ReplaceAllString(js, ""), "")
		if strings.TrimSpace(rest) != "" {
			c.Notes = append(c.Notes, "脚本以外的 HTML（例如 <noscript>、<div>）不会加到页面上，已忽略。")
		}
		js = strings.Join(inline, "\n;\n")
	}
	c.JS = js
	sum := sha256.Sum256([]byte(c.CSS + "\x00" + c.JS + "\x00" + strings.Join(c.Origins, " ")))
	c.Version = hex.EncodeToString(sum[:6])
	return c
}

// externalScript 把 <script src="..."> 的属性整理成安全的标签；没有 src 时返回空。
func externalScript(attrs string) (template.HTML, string, string) {
	var src string
	var parts []string
	for _, m := range attrRe.FindAllStringSubmatch(attrs, -1) {
		name := strings.ToLower(m[1])
		val := m[2] + m[3] + m[4]
		if !attrNameOK.MatchString(name) {
			continue // 不接受 onload 之类的事件属性
		}
		if name == "src" {
			src = strings.TrimSpace(val)
			continue
		}
		if m[2] == "" && m[3] == "" && m[4] == "" {
			parts = append(parts, name)
		} else {
			parts = append(parts, name+`="`+html.EscapeString(val)+`"`)
		}
	}
	if src == "" {
		return "", "", ""
	}
	if strings.HasPrefix(src, "//") {
		src = "https:" + src
	}
	u, err := url.Parse(src)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		if strings.HasPrefix(src, "/") && !strings.HasPrefix(src, "//") {
			// 本站的脚本
			return template.HTML(`<script src="` + html.EscapeString(src) + `" ` + strings.Join(parts, " ") + `></script>`), "", ""
		}
		return "", "", "无法识别的脚本地址“" + clip(src, 60) + "”，已忽略（需要以 https:// 开头）。"
	}
	tag := `<script src="` + html.EscapeString(u.String()) + `"`
	if len(parts) > 0 {
		tag += " " + strings.Join(parts, " ")
	}
	return template.HTML(tag + `></script>`), u.Scheme + "://" + u.Host, ""
}

// CustomCode 返回当前的自定义代码。
func (s *Store) CustomCode() *CustomCode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.custom == nil {
		return parseCustomCode("", "")
	}
	return s.custom
}

// SetCustomCode 保存自定义代码。
func (s *Store) SetCustomCode(css, js string) (*CustomCode, error) {
	c := parseCustomCode(css, js)
	s.writeMu.Lock()
	tx, err := s.db.Begin()
	if err != nil {
		s.writeMu.Unlock()
		return nil, err
	}
	defer tx.Rollback()
	if err := setSetting(tx, "custom_css", css); err != nil {
		s.writeMu.Unlock()
		return nil, err
	}
	if err := setSetting(tx, "custom_js", js); err != nil {
		s.writeMu.Unlock()
		return nil, err
	}
	err = tx.Commit()
	s.writeMu.Unlock()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.custom = c
	s.mu.Unlock()
	return c, nil
}

// customAllowed 写作台、登录页不加载自定义代码。
func customAllowed(path string) bool {
	return !(path == "/admin" || strings.HasPrefix(path, "/admin/") || path == "/login" || strings.HasPrefix(path, "/login/"))
}

func (a *App) serveCustom(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := a.store.CustomCode()
		body, ctype := c.CSS, "text/css; charset=utf-8"
		if kind == "js" {
			body, ctype = c.JS, "text/javascript; charset=utf-8"
		}
		w.Header().Set("Content-Type", ctype)
		etag := `"` + c.Version + `"`
		w.Header().Set("ETag", etag)
		if r.URL.Query().Get("v") == c.Version {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write([]byte(body))
	}
}

// handleCustomCode 保存设置页里的自定义代码。
func (a *App) handleCustomCode(w http.ResponseWriter, r *http.Request) {
	css := strings.ReplaceAll(r.FormValue("custom_css"), "\r\n", "\n")
	js := strings.ReplaceAll(r.FormValue("custom_js"), "\r\n", "\n")
	if len(css) > maxCustomCode || len(js) > maxCustomCode {
		d := a.adminBase(r)
		d.Title = "站点设置"
		d.Custom = parseCustomCode(css, js)
		d.Error = "自定义代码太长了，每项最多 200 KB。"
		a.render(w, http.StatusBadRequest, "settings.html", d)
		return
	}
	if _, err := a.store.SetCustomCode(css, js); err != nil {
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/settings?ok=custom_code#customCode", http.StatusSeeOther)
}

// contentSecurityPolicy 前台页面在设置了自定义代码时，放行统计脚本的来源；
// 后台始终使用最严格的策略。
func (a *App) contentSecurityPolicy(path string) string {
	script, style, font, connect := "'self'", "'self'", "'self' data:", "'self'"
	if customAllowed(path) {
		c := a.store.CustomCode()
		if len(c.Origins) > 0 {
			script += " " + strings.Join(c.Origins, " ")
		}
		if c.JS != "" || len(c.Scripts) > 0 {
			connect = "'self' https:" // 统计脚本上报数据
		}
		if c.CSS != "" {
			style += " https:" // 允许 @import 网络字体等
			font += " https:"
		}
	}
	return "default-src 'self'; img-src * data: blob:; style-src " + style + "; script-src " + script +
		"; font-src " + font + "; connect-src " + connect + "; object-src 'none'; base-uri 'self'; frame-ancestors 'self'; form-action 'self'"
}
