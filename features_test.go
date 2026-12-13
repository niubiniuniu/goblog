package main

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCategories(t *testing.T) {
	s, _ := openTest(t)
	go1, err := s.CreateCategory("  Go 语言 ")
	if err != nil || go1.Name != "Go 语言" {
		t.Fatalf("新建分类: %+v %v", go1, err)
	}
	if _, err := s.CreateCategory("go 语言"); err != ErrCategoryDuplicate {
		t.Errorf("重名（不区分大小写）应报错，got %v", err)
	}
	if _, err := s.CreateCategory("   "); err != ErrCategoryName {
		t.Errorf("空名称应报错，got %v", err)
	}
	if _, err := s.CreateCategory(strings.Repeat("长", 31)); err != ErrCategoryName {
		t.Errorf("超长名称应报错，got %v", err)
	}
	life, _ := s.CreateCategory("生活")
	if err := s.RenameCategory(life.ID, "GO 语言"); err != ErrCategoryDuplicate {
		t.Errorf("改成已有的名称应报错，got %v", err)
	}
	if err := s.RenameCategory(life.ID, "随笔"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameCategory(go1.ID, "go 语言"); err != nil {
		t.Errorf("只改大小写应允许: %v", err)
	}
	if err := s.RenameCategory(9999, "x"); err != ErrCategoryNotFound {
		t.Errorf("改不存在的分类应报错，got %v", err)
	}

	p1, _ := s.SavePost(Post{Title: "一", CategoryID: go1.ID})
	s.SavePost(Post{Title: "二", CategoryID: go1.ID, Draft: true})
	s.SavePost(Post{Title: "三", CategoryID: life.ID})
	if _, err := s.SavePost(Post{Title: "四", CategoryID: 9999}); err != ErrCategoryNotFound {
		t.Errorf("不存在的分类应报错，got %v", err)
	}
	if p1.CategoryName != "go 语言" {
		t.Errorf("保存后应带分类名: %q", p1.CategoryName)
	}
	got, _ := s.PostByID(p1.ID)
	if got.CategoryID != go1.ID || got.CategoryName != "go 语言" {
		t.Errorf("读取的分类不对: %+v", got)
	}
	if _, n, _ := s.List(ListQuery{Kind: KindPosts, CategoryID: go1.ID}); n != 1 {
		t.Errorf("按分类筛选（不含草稿）= %d", n)
	}
	cats, _ := s.Categories()
	if len(cats) != 2 || cats[0].Published != 1 || cats[0].Total != 2 {
		t.Errorf("分类统计不对: %+v", cats)
	}

	moved, err := s.DeleteCategory(go1.ID)
	if err != nil || moved != 2 {
		t.Fatalf("删除分类: moved=%d err=%v", moved, err)
	}
	got, err = s.PostByID(p1.ID)
	if err != nil || got.CategoryID != 0 || got.CategoryName != "" {
		t.Errorf("删除分类后文章应保留并变为未分类: %+v %v", got, err)
	}
	if _, err := s.DeleteCategory(go1.ID); err != ErrCategoryNotFound {
		t.Errorf("重复删除应报错，got %v", err)
	}
}

func TestSessionsStore(t *testing.T) {
	s, _ := openTest(t)
	tok, ss, err := s.CreateSession("a@x.com", true, 24*time.Hour, "1.1.1.1",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit Version/17.0 Mobile/15E148 Safari/604.1")
	if err != nil {
		t.Fatal(err)
	}
	if ss.ID == tok || len(tok) < 40 {
		t.Error("数据库里应只存令牌的哈希")
	}
	got, err := s.LookupSession(tok, 24*time.Hour, "1.1.1.1")
	if err != nil || got.Email != "a@x.com" || !got.Persistent {
		t.Fatalf("查找会话: %+v %v", got, err)
	}
	if _, err := s.LookupSession(tok+"x", time.Hour, ""); err != ErrNotFound {
		t.Error("错误的令牌不应找到会话")
	}
	tmpTok, tmp, _ := s.CreateSession("a@x.com", false, 30*24*time.Hour, "2.2.2.2", "curl/8.0")
	if tmp.Persistent || tmp.Expires.After(time.Now().Add(tempSessionIdle+time.Minute)) {
		t.Errorf("临时登录应短时有效: %+v", tmp)
	}
	list, _ := s.Sessions()
	if len(list) != 2 {
		t.Fatalf("设备数 = %d", len(list))
	}
	if n, _ := s.DeleteOtherSessions(ss.ID); n != 1 {
		t.Errorf("退出其他设备数量 = %d", n)
	}
	if _, err := s.LookupSession(tmpTok, time.Hour, ""); err != ErrNotFound {
		t.Error("被踢下线的设备应失效")
	}
	if b, sys := deviceName(ss.UserAgent); b != "Safari" || sys != "iPhone" {
		t.Errorf("设备识别: %s %s", b, sys)
	}
	if b, sys := deviceName("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36 Edg/131.0"); b != "Edge" || sys != "Windows" {
		t.Errorf("设备识别: %s %s", b, sys)
	}
	if clip("中文字符", 4) != "中" {
		t.Errorf("截断不应切坏汉字: %q", clip("中文字符", 4))
	}
}

// login 走一遍邮箱验证码登录，返回带 cookie 的客户端和 Set-Cookie 头。
func login(t *testing.T, srvURL string, sent *[]sentMail, temp bool, ua string) (*http.Client, string) {
	t.Helper()
	c := noRedirectClient()
	do := func(path string, v url.Values) *http.Response {
		req, _ := http.NewRequest("POST", srvURL+path, strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", ua)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}
	n := len(*sent)
	do("/login/code", url.Values{"email": {"admin@example.com"}})
	if len(*sent) != n+1 {
		t.Fatal("没有发出验证码")
	}
	code := codeRe.FindStringSubmatch((*sent)[n].subject)[1]
	v := url.Values{"email": {"admin@example.com"}, "code": {code}}
	if temp {
		v.Set("temp", "1")
	}
	resp := do("/login/verify", v)
	if resp.StatusCode != 303 {
		t.Fatalf("登录失败: %d", resp.StatusCode)
	}
	return c, resp.Header.Get("Set-Cookie")
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func getPage(t *testing.T, c *http.Client, u string) (int, string) {
	t.Helper()
	resp, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestTempLoginAndDevices(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	pc, persistentCookie := login(t, srv.URL, sent, false, "Mozilla/5.0 (Windows NT 10.0) Chrome/131.0")
	if !strings.Contains(persistentCookie, "Max-Age=") {
		t.Errorf("保持登录的 cookie 应有有效期: %s", persistentCookie)
	}
	app.otp = newOTPManager() // 跳过 60 秒重发限制
	tc, tempCookie := login(t, srv.URL, sent, true, "Mozilla/5.0 (Linux; Android 14) Mobile Safari Chrome/131.0")
	if strings.Contains(tempCookie, "Max-Age=") || strings.Contains(tempCookie, "Expires=") {
		t.Errorf("临时登录应是关闭浏览器就失效的会话 cookie: %s", tempCookie)
	}

	st, body := getPage(t, pc, srv.URL+"/admin/devices")
	if st != 200 || !strings.Contains(body, "Chrome（Windows）") || !strings.Contains(body, "Chrome（安卓）") ||
		!strings.Contains(body, "临时登录") || !strings.Contains(body, "当前设备") {
		t.Fatalf("设备列表不对 (%d)", st)
	}
	csrf := csrfRe.FindStringSubmatch(body)[1]

	// 电脑端把其他设备踢下线：手机立即失效
	if st, _ := post(t, pc, srv.URL+"/admin/devices/others/revoke", url.Values{"csrf": {csrf}}); st != 303 {
		t.Fatalf("退出其他设备: %d", st)
	}
	if st, _ := getPage(t, tc, srv.URL+"/admin"); st != 303 {
		t.Errorf("被踢下线的手机应要求重新登录, got %d", st)
	}
	if st, _ := getPage(t, pc, srv.URL+"/admin"); st != 200 {
		t.Errorf("当前设备应保持登录, got %d", st)
	}
	// CSRF 令牌不对时拒绝
	if st, _ := post(t, pc, srv.URL+"/admin/devices/others/revoke", url.Values{"csrf": {"bad"}}); st != 403 {
		t.Errorf("CSRF 校验失败应为 403, got %d", st)
	}
	// 退出登录：会话从数据库删除
	post(t, pc, srv.URL+"/logout", url.Values{"csrf": {csrf}})
	if list, _ := app.store.Sessions(); len(list) != 0 {
		t.Errorf("退出后会话应删除，还剩 %d", len(list))
	}
}

func TestCategoryAndAvatarPages(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, body := getPage(t, c, srv.URL+"/admin/categories")
	csrf := csrfRe.FindStringSubmatch(body)[1]

	if st, _ := post(t, c, srv.URL+"/admin/categories", url.Values{"csrf": {csrf}, "name": {"读书"}}); st != 303 {
		t.Fatalf("新建分类: %d", st)
	}
	st, body := post(t, c, srv.URL+"/admin/categories", url.Values{"csrf": {csrf}, "name": {"读书"}})
	if st != 400 || !strings.Contains(body, "已经有同名的分类了") {
		t.Errorf("重名应提示: %d", st)
	}
	cats, _ := app.store.Categories()
	p, _ := app.store.SavePost(Post{Title: "分类里的文章", CategoryID: cats[0].ID})

	if st, body := getPage(t, c, srv.URL+"/categories"); st != 200 || !strings.Contains(body, "读书") {
		t.Errorf("分类页: %d", st)
	}
	if st, body := getPage(t, c, srv.URL+categoryURL(cats[0].ID)); st != 200 || !strings.Contains(body, "分类里的文章") {
		t.Errorf("分类文章列表: %d", st)
	}
	if st, _ := getPage(t, c, srv.URL+"/category/999"); st != 404 {
		t.Errorf("不存在的分类应 404: %d", st)
	}
	if _, body := getPage(t, c, srv.URL+"/"); !strings.Contains(body, `class="chip`) || !strings.Contains(body, "post-cat") {
		t.Error("首页应显示分类筛选和文章分类")
	}
	if st, _ := post(t, c, srv.URL+"/admin/categories/"+itoa(cats[0].ID)+"/rename", url.Values{"csrf": {csrf}, "name": {"读书笔记"}}); st != 303 {
		t.Errorf("改名: %d", st)
	}
	if st, _ := post(t, c, srv.URL+"/admin/categories/"+itoa(cats[0].ID)+"/delete", url.Values{"csrf": {csrf}}); st != 303 {
		t.Errorf("删除分类: %d", st)
	}
	if got, _ := app.store.PostByID(p.ID); got.CategoryID != 0 {
		t.Error("删除分类后文章应变为未分类")
	}

	// 上传头像（一张 1x1 的 PNG）
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde\x00\x00\x00\x0cIDATx\x9cc\xf8\x0f\x00\x01\x01\x01\x00\x18\xdd\x8d\xb4\x00\x00\x00\x00IEND\xaeB`\x82")
	upload := func(data []byte) int {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		mw.WriteField("csrf", csrf)
		fw, _ := mw.CreateFormFile("avatar", "a.png")
		fw.Write(data)
		mw.Close()
		resp, err := c.Post(srv.URL+"/admin/avatar", mw.FormDataContentType(), &buf)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if st := upload(png); st != 303 {
		t.Fatalf("上传头像: %d", st)
	}
	av := app.store.Settings().Avatar
	if !strings.HasPrefix(av, "/uploads/avatar/") {
		t.Fatalf("头像地址: %q", av)
	}
	if _, body := getPage(t, c, srv.URL+"/"); !strings.Contains(body, `src="`+av+`"`) {
		t.Error("页面左上角应显示头像")
	}
	if st := upload([]byte("<script>alert(1)</script>")); st != 400 {
		t.Errorf("非图片应被拒绝: %d", st)
	}
	// 修改站点设置不能把头像清掉
	post(t, c, srv.URL+"/admin/settings", url.Values{"csrf": {csrf}, "title": {"新名字"}, "posts_per_page": {"10"}})
	if app.store.Settings().Avatar != av {
		t.Error("保存设置后头像丢了")
	}
	post(t, c, srv.URL+"/admin/avatar/remove", url.Values{"csrf": {csrf}})
	if app.store.Settings().Avatar != "" {
		t.Error("恢复默认头像失败")
	}
	if _, err := os.Stat(filepath.Join(app.uploadDir, strings.TrimPrefix(av, "/uploads/"))); !os.IsNotExist(err) {
		t.Error("旧头像文件应删除")
	}
	// 页脚不再有登录按钮
	if _, body := getPage(t, noRedirectClient(), srv.URL+"/"); strings.Contains(body, `href="/login"`) {
		t.Error("页脚不应出现登录链接")
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
