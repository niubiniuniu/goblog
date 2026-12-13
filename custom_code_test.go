package main

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestParseCustomCode(t *testing.T) {
	c := parseCustomCode("<style>\nbody{color:red}\n</style>", "console.log(1)")
	if c.CSS != "body{color:red}" || c.JS != "console.log(1)" || len(c.Scripts) != 0 {
		t.Fatalf("普通代码: %+v", c)
	}
	ga := `<!-- Google tag (gtag.js) -->
<script async src="https://www.googletagmanager.com/gtag/js?id=G-XXXX"></script>
<script>
  window.dataLayer = window.dataLayer || [];
  function gtag(){dataLayer.push(arguments);}
  gtag('js', new Date());
</script>
<noscript><img src="https://x.example/p.gif"></noscript>`
	c = parseCustomCode("", ga)
	if len(c.Scripts) != 1 || !strings.Contains(string(c.Scripts[0]), `src="https://www.googletagmanager.com/gtag/js?id=G-XXXX" async`) {
		t.Fatalf("外部脚本: %v", c.Scripts)
	}
	if !strings.Contains(c.JS, "gtag('js', new Date())") || strings.Contains(c.JS, "<script") {
		t.Errorf("内联脚本: %q", c.JS)
	}
	if len(c.Origins) != 1 || c.Origins[0] != "https://www.googletagmanager.com" {
		t.Errorf("来源: %v", c.Origins)
	}
	if len(c.Notes) != 1 {
		t.Errorf("应提示忽略了 noscript: %v", c.Notes)
	}
	c = parseCustomCode("", `<script defer src="https://umami.example.com/script.js" data-website-id="abc-123" onload="alert(1)"></script><script src="javascript:alert(1)"></script>`)
	if len(c.Scripts) != 1 {
		t.Fatalf("应只保留一个外部脚本: %v", c.Scripts)
	}
	s := string(c.Scripts[0])
	if !strings.Contains(s, `data-website-id="abc-123"`) || !strings.Contains(s, "defer") || strings.Contains(s, "onload") {
		t.Errorf("属性处理: %s", s)
	}
	if len(c.Notes) != 1 || !strings.Contains(c.Notes[0], "javascript:alert") {
		t.Errorf("无效地址应提示: %v", c.Notes)
	}
	if parseCustomCode("a", "b").Version == parseCustomCode("a", "c").Version {
		t.Error("内容变了版本号应该变")
	}
}

func TestCustomCodeInjection(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/settings")
	csrf := csrfRe.FindStringSubmatch(page)[1]
	if !strings.Contains(page, `id="customCode"`) {
		t.Fatal("设置页缺少自定义代码")
	}
	// 没有自定义代码时不输出任何标签
	if _, home := getPage(t, noRedirectClient(), srv.URL+"/"); strings.Contains(home, "/custom.") {
		t.Fatal("没有自定义代码时不应引用 custom 文件")
	}

	css := ".post-title { color: #c2410c; }"
	js := "<script async src=\"https://stats.example.com/s.js\"></script>\n<script>document.documentElement.dataset.hello = '1';</script>"
	code, _ := post(t, c, srv.URL+"/admin/settings/code", url.Values{"csrf": {csrf}, "custom_css": {css}, "custom_js": {js}})
	if code != http.StatusSeeOther {
		t.Fatalf("保存: %d", code)
	}
	cc := app.store.CustomCode()

	resp, err := noRedirectClient().Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{`/custom.css?v=` + cc.Version, `/custom.js?v=` + cc.Version, `<script src="https://stats.example.com/s.js" async></script>`} {
		if !strings.Contains(string(home), want) {
			t.Errorf("首页缺少 %q", want)
		}
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self' https://stats.example.com") || !strings.Contains(csp, "connect-src 'self' https:") {
		t.Errorf("前台 CSP 没有放行统计脚本: %s", csp)
	}
	// 写作台、登录页不加载，CSP 保持严格
	for _, u := range []string{"/admin", "/admin/settings"} {
		resp, _ := c.Get(srv.URL + u)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(string(b), "/custom.js") || strings.Contains(string(b), "stats.example.com/s.js\"") {
			t.Errorf("%s 不应加载自定义代码", u)
		}
		if strings.Contains(resp.Header.Get("Content-Security-Policy"), "stats.example.com") {
			t.Errorf("%s 的 CSP 不应放行外部脚本", u)
		}
	}
	if _, lp := getPage(t, noRedirectClient(), srv.URL+"/login"); strings.Contains(lp, "/custom.") {
		t.Error("登录页不应加载自定义代码")
	}
	// 设置页显示原文
	if _, sp := getPage(t, c, srv.URL+"/admin/settings"); !strings.Contains(sp, "stats.example.com/s.js") || !strings.Contains(sp, "已放行的外部脚本来源") {
		t.Error("设置页应显示保存的代码")
	}

	// 文件内容和缓存
	resp, _ = noRedirectClient().Get(srv.URL + "/custom.js?v=" + cc.Version)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "document.documentElement.dataset.hello = '1';" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("custom.js: %q %v", b, resp.Header)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/custom.css", nil)
	req.Header.Set("If-None-Match", `"`+cc.Version+`"`)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		t.Errorf("ETag 应返回 304: %d", resp.StatusCode)
	}
	if _, body := getPage(t, noRedirectClient(), srv.URL+"/custom.css"); body != css {
		t.Errorf("custom.css = %q", body)
	}

	// 太长
	if code, _ := post(t, c, srv.URL+"/admin/settings/code", url.Values{"csrf": {csrf}, "custom_css": {strings.Repeat("a", maxCustomCode+1)}}); code != 400 {
		t.Errorf("超长应返回 400: %d", code)
	}
	// 清空后不再输出
	post(t, c, srv.URL+"/admin/settings/code", url.Values{"csrf": {csrf}, "custom_css": {""}, "custom_js": {""}})
	if _, home := getPage(t, noRedirectClient(), srv.URL+"/"); strings.Contains(home, "/custom.") || strings.Contains(home, "stats.example.com") {
		t.Error("清空后不应再加载")
	}
	// 修改站点信息不会清掉自定义代码
	post(t, c, srv.URL+"/admin/settings/code", url.Values{"csrf": {csrf}, "custom_css": {css}})
	post(t, c, srv.URL+"/admin/settings", url.Values{"csrf": {csrf}, "title": {"新标题"}, "posts_per_page": {"10"}})
	if app.store.CustomCode().CSS != css {
		t.Error("保存站点信息不应影响自定义代码")
	}
}
