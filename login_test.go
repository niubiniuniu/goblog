package main

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goblog.conf")
	if err := writeConfigTemplate(path); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("配置文件权限应为 600，实际 %v", st.Mode().Perm())
	}
	if writeConfigTemplate(path) == nil {
		t.Error("不应覆盖已有配置文件")
	}
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("模板应能解析: %v", err)
	}
	if c.Port != 8080 || c.SMTP.Port != 587 || c.DataDir != filepath.Join(dir, "data") ||
		c.LogFile != filepath.Join(dir, "data", "goblog.log") || c.CodeTTL != 10*time.Minute {
		t.Errorf("默认值不对: %+v", c)
	}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "password") {
		t.Errorf("模板里密码为空，应校验失败: %v", err)
	}

	full := `[server]
port = 9090
host = 127.0.0.1
data_dir = /var/lib/goblog
trust_proxy = true
[smtp]
host = smtp.qq.com
port = 587
username = me@qq.com
password = "a#b c=d"
from_name = 我的博客
[login]
allowed_emails = A@Example.com， b@example.com ; c@example.com
code_ttl_minutes = 5
`
	os.WriteFile(path, []byte(full), 0o600)
	c, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr() != "127.0.0.1:9090" || c.TrustProxy != "all" || c.SMTP.Password != "a#b c=d" || c.SMTP.From != "me@qq.com" ||
		c.DataDir != "/var/lib/goblog" || c.CodeTTL != 5*time.Minute || len(c.AllowedEmails) != 3 {
		t.Errorf("解析结果不对: %+v", c)
	}
	if !c.EmailAllowed(" a@EXAMPLE.com ") || c.EmailAllowed("d@example.com") {
		t.Error("白名单判断错误（应不区分大小写）")
	}
	if err := c.Validate(); err != nil {
		t.Errorf("完整配置应通过校验: %v", err)
	}

	for _, bad := range []string{"[server]\nprot = 1\n", "[server]\nport = 70000\n", "[login]\nallowed_emails = notanemail\n",
		"[server]\nport\n", "[server\n", "[server]\ntimezone = Mars/Base\n"} {
		os.WriteFile(path, []byte(bad), 0o600)
		if _, err := LoadConfig(path); err == nil {
			t.Errorf("应该报错: %q", bad)
		}
	}
}

func TestOTP(t *testing.T) {
	m := newOTPManager()
	now := time.Now()
	m.now = func() time.Time { return now }
	me := otpClient{token: "t1", source: "1.1.1.1"}
	code, _, err := m.issue("a@x.com", me, 10*time.Minute)
	if err != nil || len(code) != 6 {
		t.Fatal(code, err)
	}
	if _, wait, err := m.issue("a@x.com", me, 10*time.Minute); err != errOTPTooSoon || wait <= 0 {
		t.Error("60 秒内不应重复发送")
	}
	if m.verify("b@x.com", me, code) {
		t.Error("别的邮箱不能用这个验证码")
	}
	full := strings.Map(func(r rune) rune { return '０' + (r - '0') }, code)
	if !m.verify("a@x.com", me, " "+full[:3]+" "+full[3:]) {
		t.Error("应支持全角数字和空格")
	}
	if m.verify("a@x.com", me, code) {
		t.Error("验证码只能使用一次")
	}

	now = now.Add(61 * time.Second)
	code, _, _ = m.issue("a@x.com", me, 10*time.Minute)
	for i := 0; i < otpMaxTries; i++ {
		m.verify("a@x.com", me, "000000x")
	}
	if m.verify("a@x.com", me, code) {
		t.Error("输错 5 次后验证码应作废")
	}

	now = now.Add(61 * time.Second)
	code, _, _ = m.issue("a@x.com", me, 10*time.Minute)
	now = now.Add(11 * time.Minute)
	if m.verify("a@x.com", me, code) {
		t.Error("过期验证码不应通过")
	}

	for i := 0; i < otpPerIPMax; i++ {
		if !m.allowIP("1.2.3.4") {
			t.Fatal("未超限时应允许")
		}
	}
	if m.allowIP("1.2.3.4") || !m.allowIP("5.6.7.8") {
		t.Error("IP 频率限制错误")
	}
	now = now.Add(otpPerIPWindow + time.Second)
	if !m.allowIP("1.2.3.4") {
		t.Error("时间窗口过后应恢复")
	}
}

type sentMail struct{ to, subject, body string }

func newTestApp(t *testing.T) (*App, *httptest.Server, *[]sentMail, *sync.Mutex) {
	t.Helper()
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	cfg := defaultConfig()
	cfg.DataDir = dir
	cfg.SMTP = SMTPConfig{Host: "smtp.example.com", Port: 587, From: "blog@example.com"}
	cfg.AllowedEmails = []string{"admin@example.com"}
	app, err := NewApp(store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var sent []sentMail
	app.sendMail = func(c *Config, to, subject, body string) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, sentMail{to, subject, body})
		return nil
	}
	app.background = func(f func()) { f() }
	srv := httptest.NewServer(app.routes())
	t.Cleanup(srv.Close)
	return app, srv, &sent, &mu
}

func noRedirectClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func post(t *testing.T, c *http.Client, u string, v url.Values) (int, string) {
	t.Helper()
	resp, err := c.PostForm(u, v)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

var codeRe = regexp.MustCompile(`\b(\d{6})\b`)

func TestEmailLoginFlow(t *testing.T) {
	app, srv, sent, mu := newTestApp(t)
	c := noRedirectClient()

	// 白名单外的邮箱：页面表现与白名单内完全一致，但不发信
	st1, body1 := post(t, c, srv.URL+"/login/code", url.Values{"email": {"stranger@example.com"}})
	st2, body2 := post(t, c, srv.URL+"/login/code", url.Values{"email": {"Admin@Example.com"}})
	if st1 != 200 || st2 != 200 {
		t.Fatalf("发送验证码状态码: %d %d", st1, st2)
	}
	notice := "如果该邮箱在白名单中，验证码已经发出"
	if !strings.Contains(body1, notice) || !strings.Contains(body2, notice) {
		t.Error("白名单内外的提示应一致")
	}
	mu.Lock()
	if len(*sent) != 1 || (*sent)[0].to != "admin@example.com" {
		t.Fatalf("只应给白名单邮箱发信: %+v", *sent)
	}
	code := codeRe.FindStringSubmatch((*sent)[0].subject)[1]
	if !strings.Contains((*sent)[0].body, code) {
		t.Error("邮件正文里应有验证码")
	}
	mu.Unlock()

	// 60 秒内重发被限制
	if st, _ := post(t, c, srv.URL+"/login/code", url.Values{"email": {"admin@example.com"}}); st != 429 {
		t.Errorf("重发限制状态码 = %d", st)
	}
	// 错误验证码
	if st, _ := post(t, c, srv.URL+"/login/verify", url.Values{"email": {"admin@example.com"}, "code": {"999999x"}}); st != 401 {
		t.Errorf("错误验证码状态码 = %d", st)
	}
	// 非白名单邮箱即使拿到别人的验证码也不行
	if st, _ := post(t, c, srv.URL+"/login/verify", url.Values{"email": {"stranger@example.com"}, "code": {code}}); st != 401 {
		t.Errorf("非白名单登录状态码 = %d", st)
	}
	// 正确验证码
	resp, err := c.PostForm(srv.URL+"/login/verify", url.Values{"email": {"admin@example.com"}, "code": {code}, "next": {"/admin/settings"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 303 || resp.Header.Get("Location") != "/admin/settings" {
		t.Fatalf("登录应跳转到 next，got %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	r2, _ := c.Get(srv.URL + "/admin")
	b, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if r2.StatusCode != 200 || !strings.Contains(string(b), "admin@example.com") {
		t.Fatalf("登录后应能进后台，got %d", r2.StatusCode)
	}
	// 验证码只能用一次（换一个没登录的客户端）
	if st, _ := post(t, noRedirectClient(), srv.URL+"/login/verify", url.Values{"email": {"admin@example.com"}, "code": {code}}); st != 401 {
		t.Errorf("验证码重复使用状态码 = %d", st)
	}

	// 把邮箱移出白名单（模拟 reload），已有会话立即失效
	nc := *app.cfg()
	nc.AllowedEmails = []string{"other@example.com"}
	app.SetConfig(&nc)
	r3, _ := c.Get(srv.URL + "/admin")
	r3.Body.Close()
	if r3.StatusCode != 303 {
		t.Errorf("移出白名单后应要求重新登录，got %d", r3.StatusCode)
	}
}

func TestLoginBruteForceLock(t *testing.T) {
	_, srv, _, _ := newTestApp(t)
	c := noRedirectClient()
	post(t, c, srv.URL+"/login/code", url.Values{"email": {"admin@example.com"}})
	for i := 0; i < 5; i++ {
		post(t, c, srv.URL+"/login/verify", url.Values{"email": {"admin@example.com"}, "code": {"000000"}})
	}
	if st, _ := post(t, c, srv.URL+"/login/verify", url.Values{"email": {"admin@example.com"}, "code": {"000000"}}); st != 429 {
		t.Errorf("连续输错后应锁定，got %d", st)
	}
	if st, _ := post(t, c, srv.URL+"/login/code", url.Values{"email": {"admin@example.com"}}); st != 429 {
		t.Errorf("锁定期间也不能再发验证码，got %d", st)
	}
}
