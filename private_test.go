package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestPrivatePosts(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	s := app.store
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/new")
	csrf := csrfRe.FindStringSubmatch(page)[1]
	cat, _ := s.CreateCategory("日记")
	_, up := uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"私密.txt": []byte("secret"), "公开.txt": []byte("public")})
	files := up["files"].([]any)
	urlOf := func(name string) string {
		for _, f := range files {
			m := f.(map[string]any)
			if m["name"] == name {
				return m["url"].(string)
			}
		}
		t.Fatalf("没有 %s", name)
		return ""
	}
	secretURL, publicURL := urlOf("私密.txt"), urlOf("公开.txt")

	// 通过编辑器表单保存非公开文章
	code, _ := post(t, c, srv.URL+"/admin/new", url.Values{"csrf": {csrf}, "title": {"私密日记"}, "content": {"心事 [附件](" + secretURL + ") [公开附件](" + publicURL + ")"},
		"tags": {"心情"}, "category_id": {strconv.Itoa(cat.ID)}, "private": {"on"}})
	if code != http.StatusSeeOther {
		t.Fatalf("保存: %d", code)
	}
	pub, _ := s.SavePost(Post{Title: "公开文章", Content: "大家好 [公开附件](" + publicURL + ")", CategoryID: cat.ID, Tags: []string{"心情"}})
	list, _, _ := s.List(ListQuery{Kind: KindAll, Drafts: true, ShowPrivate: true})
	var priv Post
	for _, p := range list {
		if p.Title == "私密日记" {
			priv = p
		}
	}
	if !priv.Private {
		t.Fatal("编辑器里勾选的非公开没有保存")
	}

	anon := noRedirectClient()
	// 访客：文章页提示登录、不显示标题；列表、归档、标签、分类数、RSS、站点地图都看不到
	code, body := getPage(t, anon, srv.URL+postURL(priv))
	if code != http.StatusForbidden || strings.Contains(body, "私密日记") || !strings.Contains(body, "登录后查看") || !strings.Contains(body, "/login?next=") {
		t.Fatalf("访客打开非公开文章: %d", code)
	}
	for _, u := range []string{"/", "/archive", "/tags", "/tag/心情", "/category/" + strconv.Itoa(cat.ID), "/feed.xml", "/sitemap.xml", "/?q=心事"} {
		_, body := getPage(t, anon, srv.URL+u)
		if strings.Contains(body, "私密日记") {
			t.Errorf("访客在 %s 看到了非公开文章", u)
		}
	}
	if _, body := getPage(t, anon, srv.URL+"/categories"); !strings.Contains(body, "1 篇") {
		t.Error("访客看到的分类文章数应只算公开文章")
	}
	if _, body := getPage(t, anon, srv.URL+postURL(pub)); strings.Contains(body, "私密日记") {
		t.Error("上一篇/下一篇不应出现非公开文章")
	}
	// 只被非公开文章引用的附件：访客打不开；同时被公开文章引用的照常公开
	if code, _ := getPage(t, anon, srv.URL+secretURL); code != 404 {
		t.Errorf("访客不应能打开只被非公开文章引用的附件: %d", code)
	}
	if code, _ := getPage(t, anon, srv.URL+publicURL); code != 200 {
		t.Errorf("公开文章也引用的附件应能打开: %d", code)
	}

	// 登录后：都能看到
	code, body = getPage(t, c, srv.URL+postURL(priv))
	if code != 200 || !strings.Contains(body, "私密日记") || !strings.Contains(body, "非公开，仅登录后可见") {
		t.Fatalf("登录后打开非公开文章: %d", code)
	}
	if _, body := getPage(t, c, srv.URL+"/"); !strings.Contains(body, "私密日记") || !strings.Contains(body, `class="post-private"`) {
		t.Error("登录后首页应显示非公开文章并带标记")
	}
	if _, body := getPage(t, c, srv.URL+"/admin"); !strings.Contains(body, "state-private") {
		t.Error("后台列表缺少非公开标记")
	}
	if code, body := getPage(t, c, srv.URL+secretURL); code != 200 || body != "secret" {
		t.Errorf("登录后应能打开附件: %d", code)
	}
	if _, body := getPage(t, anon, srv.URL+"/feed.xml"); strings.Contains(body, "私密日记") {
		t.Error("RSS 不应包含非公开文章")
	}

	// 改成公开后，附件立即对访客可见（缓存随文章变动刷新）
	priv.Private = false
	full, _ := s.PostByID(priv.ID)
	full.Private = false
	s.SavePost(full)
	if code, _ := getPage(t, anon, srv.URL+secretURL); code != 200 {
		t.Errorf("文章公开后附件应可访问: %d", code)
	}
	if code, _ := getPage(t, anon, srv.URL+postURL(priv)); code != 200 {
		t.Errorf("文章公开后访客应能打开: %d", code)
	}
}

func TestClientIPBehindProxy(t *testing.T) {
	app, _, _, _ := newTestApp(t)
	cases := []struct {
		mode, remote, xff, realIP, want string
	}{
		{"local", "127.0.0.1:5000", "203.0.113.7", "", "203.0.113.7"},          // Caddy 在本机
		{"local", "127.0.0.1:5000", "1.2.3.4, 203.0.113.7", "", "203.0.113.7"}, // 访客伪造的放在左边，取最右边
		{"local", "198.51.100.9:5000", "203.0.113.7", "", "198.51.100.9"},      // 直连的访客不能伪造
		{"local", "172.17.0.2:5000", "203.0.113.7", "", "172.17.0.2"},          // local 模式不信任内网
		{"auto", "172.17.0.2:5000", "203.0.113.7", "", "203.0.113.7"},          // Docker 网络里的反向代理
		{"auto", "127.0.0.1:5000", "203.0.113.7, 10.0.0.5", "", "203.0.113.7"}, // 多层代理
		{"auto", "127.0.0.1:5000", "", "203.0.113.8", "203.0.113.8"},           // 只有 X-Real-IP
		{"auto", "[::1]:5000", "2001:db8::1", "", "2001:db8::1"},               // IPv6
		{"auto", "127.0.0.1:5000", "not-an-ip", "", "127.0.0.1"},               // 无效值
		{"all", "198.51.100.9:5000", "203.0.113.7", "", "203.0.113.7"},         // 全部信任
	}
	for _, tc := range cases {
		cfg := *app.cfg()
		cfg.TrustProxy = tc.mode
		app.SetConfig(&cfg)
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tc.remote
		if tc.xff != "" {
			r.Header.Set("X-Forwarded-For", tc.xff)
		}
		if tc.realIP != "" {
			r.Header.Set("X-Real-IP", tc.realIP)
		}
		if got := app.clientIP(r); got != tc.want {
			t.Errorf("%s %s xff=%q: got %s, want %s", tc.mode, tc.remote, tc.xff, got, tc.want)
		}
	}
}
