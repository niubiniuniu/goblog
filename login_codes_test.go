package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// codeStream 打开推送连接，返回读取下一次内容的函数；连接断开时 ok = false。
func codeStream(t *testing.T, c *http.Client, base string) func() (list []LoginCode, ok bool) {
	t.Helper()
	r, err := c.Get(base + "/admin/codes/events")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Body.Close() })
	if r.StatusCode != 200 {
		t.Fatalf("状态 %d", r.StatusCode)
	}
	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(r.Body)
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				lines <- d
			}
		}
	}()
	return func() ([]LoginCode, bool) {
		t.Helper()
		select {
		case d, ok := <-lines:
			if !ok {
				return nil, false
			}
			var l []LoginCode
			if err := json.Unmarshal([]byte(d), &l); err != nil {
				t.Fatal(err)
			}
			return l, true
		case <-time.After(3 * time.Second):
			t.Fatal("没有收到推送")
		}
		return nil, false
	}
}

func TestLoginCodesOnDevices(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	owner, _ := login(t, srv.URL, sent, false, "test")
	next := codeStream(t, owner, srv.URL)
	if l, _ := next(); len(l) != 0 {
		t.Fatalf("已经用掉的验证码不该显示: %v", l)
	}

	// 新设备请求验证码（邮件发送失败也一样能用）
	app.sendMail = func(*Config, string, string, string) error { return errors.New("SMTP 连不上") }
	dev := noRedirectClient()
	app.limiter, app.otp.sends = newLoginLimiter(), map[string][]time.Time{}
	req, _ := http.NewRequest("POST", srv.URL+"/login/code", strings.NewReader("email=admin%40example.com"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0) Chrome/140 Safari/537")
	if r, err := dev.Do(req); err != nil || r.StatusCode != 200 {
		t.Fatal(r, err)
	}
	var l []LoginCode
	for len(l) == 0 || !l[0].MailFailed {
		l, _ = next()
	}
	if len(l) != 1 || len(l[0].Code) != 6 || l[0].Device != "Chrome（Windows）" || l[0].Left < 60 {
		t.Fatalf("%+v", l)
	}
	if code, _ := post(t, dev, srv.URL+"/login/verify", url.Values{"email": {"admin@example.com"}, "code": {l[0].Code}}); code != 303 {
		t.Fatalf("用看到的验证码登录: %d", code)
	}
	for len(l) != 0 { // 等到推送空列表；一直不来会在 next 里超时
		l, _ = next()
	}

	// 没登录的看不到；临时登录的设备不显示
	if c, _ := statusOf(t, noRedirectClient(), srv.URL+"/admin/codes/events"); c != 303 {
		t.Errorf("没登录: %d", c)
	}
	app.sendMail = func(_ *Config, to, subject, body string) error {
		*sent = append(*sent, sentMail{to: to, subject: subject, body: body})
		return nil
	}
	app.otp.sends = map[string][]time.Time{}
	temp, _ := login(t, srv.URL, sent, true, "test")
	if c, _ := statusOf(t, temp, srv.URL+"/admin/codes/events"); c != 204 {
		t.Errorf("临时登录: %d", c)
	}
	// 设备被退出登录后，已经打开的连接不能再收到验证码
	ss, _ := app.store.Sessions()
	for _, s := range ss {
		app.store.DeleteSession(s.ID)
	}
	secret, _, _ := app.otp.issue("admin@example.com", otpClient{token: "z", source: "z", show: true}, time.Minute)
	for {
		l, ok := next()
		if !ok {
			break // 服务器断开了
		}
		if len(l) > 0 && l[0].Code == secret {
			t.Fatal("退出登录后不该再推送")
		}
	}
}

func TestPendingCodes(t *testing.T) {
	m := newOTPManager()
	now := time.Now()
	m.now = func() time.Time { return now }
	issue := func(email, tok string, show bool) string {
		code, _, err := m.issue(email, otpClient{token: tok, source: tok, show: show}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
		return code
	}
	c1, c2 := issue("a@x.com", "1", true), issue("a@x.com", "2", true)
	issue("a@x.com.cn", "3", true)
	issue("other@x.com", "4", false) // 不在白名单
	if l := m.pending("a@x.com"); len(l) != 2 || l[0].Code != c2 || l[1].Code != c1 {
		t.Fatalf("只应有自己的两个，新的在前: %+v", l)
	}
	if l := m.pending("other@x.com"); len(l) != 0 {
		t.Fatal("白名单以外的不该留明文")
	}
	for i := 0; i < otpMaxTries; i++ {
		m.verify("a@x.com", otpClient{token: "1"}, "abc")
	}
	if l := m.pending("a@x.com"); len(l) != 1 {
		t.Fatalf("输错太多次后应消失: %+v", l)
	}
	now = now.Add(time.Minute)
	if l := m.pending("a@x.com"); len(l) != 0 || len(m.codes) != 0 {
		t.Fatalf("过期后应消失并从内存清掉: %+v %d", l, len(m.codes))
	}
}
