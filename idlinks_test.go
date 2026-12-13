package main

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 文章链接用数字 ID，旧的 /post/别名 链接 301 跳转过来
func TestPostIDLinks(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	p, err := app.store.SavePost(Post{Title: "Alpine 安装 CUPS", Content: "正文"})
	if err != nil {
		t.Fatal(err)
	}
	if got := postURL(p); got != "/post/"+strconv.Itoa(p.ID) {
		t.Fatalf("postURL = %s", got)
	}
	anon := noRedirectClient()
	if code, body := getPage(t, anon, srv.URL+postURL(p)); code != 200 || !strings.Contains(body, "Alpine 安装 CUPS") {
		t.Fatalf("用 ID 打开: %d", code)
	}
	// 旧链接
	resp, err := anon.Get(srv.URL + "/post/" + url.PathEscape(p.Slug) + "?reply=3")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != postURL(p)+"?reply=3" {
		t.Fatalf("旧链接应 301 到新地址: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// 首页、RSS、站点地图里都是数字地址
	for _, u := range []string{"/", "/feed.xml", "/sitemap.xml"} {
		if _, body := getPage(t, anon, srv.URL+u); !strings.Contains(body, "/post/"+strconv.Itoa(p.ID)) || strings.Contains(body, "/post/"+p.Slug) {
			t.Errorf("%s 里的文章链接不对", u)
		}
	}
	// 草稿：访客打开旧链接也是 404，不跳转（不泄露 ID）
	d, _ := app.store.SavePost(Post{Title: "草稿 draft-x", Slug: "draft-x", Content: "x", Draft: true})
	if code, _ := getPage(t, anon, srv.URL+"/post/draft-x"); code != 404 {
		t.Fatalf("草稿旧链接: %d", code)
	}
	if code, _ := getPage(t, anon, srv.URL+postURL(d)); code != 404 {
		t.Fatalf("草稿: %d", code)
	}
	// 标题是数字的旧文章：别名和别的文章 ID 撞车时，ID 优先；没有这个 ID 时按别名找
	n, _ := app.store.SavePost(Post{Title: "2024", Slug: "2024", Content: "年度总结"})
	resp, _ = anon.Get(srv.URL + "/post/2024")
	resp.Body.Close()
	if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != postURL(n) {
		t.Fatalf("数字别名: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// 编辑页“更多设置”里显示完整链接，别名藏起来保留
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/edit/"+strconv.Itoa(p.ID))
	if !strings.Contains(page, `id="postLink" value="`+srv.URL+postURL(p)+`"`) || !strings.Contains(page, `type="hidden" name="slug"`) {
		t.Fatal("编辑页没有显示文章链接")
	}
}

// 保持登录：有效期 session_days 天，期间有访问就自动续期，并重新下发 cookie
func TestSessionSlidingRenewal(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	if app.cfg().SessionDays != 7 {
		t.Fatalf("默认应为 7 天，实际 %d", app.cfg().SessionDays)
	}
	c, _ := login(t, srv.URL, sent, false, "test")
	u, _ := url.Parse(srv.URL)
	var token string
	for _, ck := range c.Jar.Cookies(u) {
		if ck.Name == sessionCookie {
			token = ck.Value
		}
	}
	if token == "" {
		t.Fatal("没有登录 cookie")
	}
	// 模拟 6 天前登录、之后没有访问
	old := time.Now().Add(-6 * 24 * time.Hour).Unix()
	app.store.db.Exec(`UPDATE sessions SET last_seen = ?, expires = ? WHERE id = ?`, old, old+7*86400, sessionID(token))
	req, _ := http.NewRequest("GET", srv.URL+"/admin", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("还在有效期内应能访问: %d", resp.StatusCode)
	}
	var renewed *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie {
			renewed = ck
		}
	}
	if renewed == nil || renewed.Value != token || renewed.MaxAge != 7*86400 || !renewed.HttpOnly {
		t.Fatalf("应重新下发 7 天的 cookie: %+v", renewed)
	}
	var exp int64
	app.store.db.QueryRow(`SELECT expires FROM sessions WHERE id = ?`, sessionID(token)).Scan(&exp)
	if time.Until(time.Unix(exp, 0)) < 7*24*time.Hour-time.Minute {
		t.Fatal("服务端有效期没有顺延")
	}
	// 刚续期过：5 分钟内的请求不再重复下发
	resp, _ = http.DefaultTransport.RoundTrip(req)
	resp.Body.Close()
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie {
			t.Fatal("不需要每次请求都下发 cookie")
		}
	}
	// 超过 7 天没访问：失效
	gone := time.Now().Add(-8 * 24 * time.Hour).Unix()
	app.store.db.Exec(`UPDATE sessions SET last_seen = ?, expires = ? WHERE id = ?`, gone, gone+7*86400, sessionID(token))
	resp, _ = http.DefaultTransport.RoundTrip(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("过期后应要求重新登录: %d", resp.StatusCode)
	}
}

// 旧版本默认的 session_days = 30 自动改成 7；手动改过的不动
func TestMigrateSessionDays(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goblog.conf")
	old := "[login]\nallowed_emails = a@b.com\n# 验证码有效期（分钟）\ncode_ttl_minutes = 10\n# 登录后保持多少天\nsession_days = 30\n"
	os.WriteFile(path, []byte(old), 0o600)
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.SessionDays != 7 {
		t.Fatalf("应按 7 天生效: %d", c.SessionDays)
	}
	if done, err := c.MigrateSessionDays(); !done || err != nil {
		t.Fatal("没有改写", err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "session_days = 7\n") || !strings.Contains(string(data), "code_ttl_minutes = 10") {
		t.Fatalf("改写结果:\n%s", data)
	}
	// 用户自己改过的值不动
	os.WriteFile(path, []byte("[login]\nallowed_emails = a@b.com\nsession_days = 30\n"), 0o600)
	c, _ = LoadConfig(path)
	if c.SessionDays != 30 {
		t.Fatal("手动设置的值被改了")
	}
	if done, _ := c.MigrateSessionDays(); done {
		t.Fatal("不应改写")
	}
}

// 附件可以设为非公开：访客打不开，登录后才能查看
func TestPrivateAttachment(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/files")
	csrf := csrfRe.FindStringSubmatch(page)[1]

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("csrf", csrf)
	fw, _ := mw.CreateFormFile("file", "合同.pdf")
	fw.Write([]byte("%PDF-1.4 secret"))
	mw.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/admin/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	list, _ := app.store.Attachments()
	if len(list) != 1 {
		t.Fatal("上传失败")
	}
	at := list[0]
	anon := noRedirectClient()
	get := func(cl *http.Client, nav bool) (int, http.Header, string) {
		req, _ := http.NewRequest("GET", srv.URL+at.URL(), nil)
		if nav {
			req.Header.Set("Sec-Fetch-Mode", "navigate")
		}
		resp, err := cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(b)
	}
	if code, h, _ := get(anon, false); code != 200 || !strings.HasPrefix(h.Get("Cache-Control"), "public") {
		t.Fatalf("默认公开: %d %s", code, h.Get("Cache-Control"))
	}

	setVis := func(action string, ids ...int) {
		v := url.Values{"csrf": {csrf}, "action": {action}}
		for _, id := range ids {
			v.Add("id", strconv.Itoa(id))
		}
		req, _ := http.NewRequest("POST", srv.URL+"/admin/files/bulk", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Requested-With", "fetch")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(b), `"ok":true`) {
			t.Fatalf("%s: %d %s", action, resp.StatusCode, b)
		}
	}
	setVis("private", at.ID)
	if got, _ := app.store.AttachmentByID(at.ID); !got.Private {
		t.Fatal("没有设为非公开")
	}
	// 访客：页面里嵌入的请求当作不存在；直接打开链接提示登录，登录后回到这个附件
	if code, _, _ := get(anon, false); code != 404 {
		t.Fatalf("访客子请求: %d", code)
	}
	code, h, body := get(anon, true)
	if code != 403 || !strings.Contains(body, "这个附件没有公开") || !strings.Contains(strings.ToLower(body), strings.ToLower("/login?next="+url.QueryEscape(at.URL()))) {
		t.Fatalf("访客直接打开: %d\n%s", code, body)
	}
	if h.Get("Cache-Control") != "private, no-store" {
		t.Fatal("提示页不能被缓存")
	}
	// 登录后可以看，而且不能被公共缓存
	if code, h, body := get(c, false); code != 200 || body != "%PDF-1.4 secret" || h.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("登录后: %d %s", code, h.Get("Cache-Control"))
	}
	// 附件页显示“非公开”，按钮变成“设为公开”；被公开文章引用时提醒访客看不到
	app.store.SavePost(Post{Title: "公开文章", Content: "[合同](" + at.URL() + ")"})
	_, page = getPage(t, c, srv.URL+"/admin/files")
	if !strings.Contains(page, "is-private") || !strings.Contains(page, `value="public"`) || !strings.Contains(page, "公开文章在用，访客看不到") {
		t.Fatal("附件页没有显示非公开状态")
	}
	// 被公开文章引用也不会自动变公开
	if code, _, _ := get(anon, false); code != 404 {
		t.Fatalf("被公开文章引用后访客: %d", code)
	}
	// 编辑器的附件库里也带着标记
	if _, js := getPage(t, c, srv.URL+"/admin/files.json"); !strings.Contains(js, `"private":true`) {
		t.Fatal("files.json 没有 private")
	}
	setVis("public", at.ID)
	if code, _, _ := get(anon, false); code != 200 {
		t.Fatalf("改回公开后访客: %d", code)
	}
	// 不带 fetch 头的表单提交（没开 JS）：跳回附件页并提示
	code, _ = post(t, c, srv.URL+"/admin/files/bulk", url.Values{"csrf": {csrf}, "action": {"private"}, "id": {strconv.Itoa(at.ID)}})
	if code != http.StatusSeeOther {
		t.Fatalf("表单提交: %d", code)
	}
	if _, page = getPage(t, c, srv.URL+"/admin/files?ok=files_private"); !strings.Contains(page, "已设为非公开") {
		t.Fatal("没有提示")
	}
}
