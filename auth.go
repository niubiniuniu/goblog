package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// 新的会话 cookie 名称（旧版签名 cookie 自动作废，需要重新登录一次）
const sessionCookie = "goblog_sid"

// mac 用会话密钥做签名；密钥读取失败时返回空串，调用方一律视为校验失败。
func (a *App) mac(msg string) string {
	secret := a.store.SessionSecret()
	if len(secret) == 0 {
		return ""
	}
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(msg))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

type sessionCtxKey struct{}

// sessionMemo 让同一个请求最多只查一次数据库。
type sessionMemo struct {
	done bool
	s    *Session
}

// withSessionMemo 给每个请求准备会话缓存。带着登录 cookie 的请求（静态文件除外）会先查一次会话：
// 有活动就把有效期往后顺延（滑动过期），并重新下发 cookie，让浏览器里的过期时间也跟着延长。
func (a *App) withSessionMemo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), sessionCtxKey{}, &sessionMemo{}))
		if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" && !strings.HasPrefix(r.URL.Path, "/static/") {
			if s, ok := a.session(r); ok && s.Renewed && s.Persistent {
				a.writeSessionCookie(w, r, c.Value, true)
				a.rememberDevice(w, r, s.Email)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) sessionTTL() time.Duration { return time.Duration(a.cfg().SessionDays) * 24 * time.Hour }

// session 返回当前请求的登录会话。邮箱被移出白名单后，它的会话立即删除。
func (a *App) session(r *http.Request) (*Session, bool) {
	m, _ := r.Context().Value(sessionCtxKey{}).(*sessionMemo)
	if m != nil && m.done {
		return m.s, m.s != nil
	}
	s := a.lookupSession(r)
	if m != nil {
		m.done, m.s = true, s
	}
	return s, s != nil
}

func (a *App) lookupSession(r *http.Request) *Session {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	ss, err := a.store.LookupSession(c.Value, a.sessionTTL(), a.clientIP(r))
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			log.Printf("读取登录会话失败: %v", err)
		}
		return nil
	}
	if !a.cfg().EmailAllowed(ss.Email) {
		_ = a.store.DeleteSession(ss.ID)
		return nil
	}
	return &ss
}

func (a *App) csrfToken(s *Session) string {
	if s == nil {
		return ""
	}
	m := a.mac("csrf|" + s.ID)
	if len(m) < 32 {
		return ""
	}
	return m[:32]
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// setSession 登录：在数据库里新建会话并下发 cookie。
// persistent=false 为临时登录：cookie 不设过期时间，关闭浏览器即失效；服务端 12 小时不活动也会失效。
func (a *App) setSession(w http.ResponseWriter, r *http.Request, email string, persistent bool) error {
	ttl := a.sessionTTL()
	token, _, err := a.store.CreateSession(email, persistent, ttl, a.clientIP(r), r.UserAgent())
	if err != nil {
		return err
	}
	a.writeSessionCookie(w, r, token, persistent)
	if persistent { // 临时登录多半是别人的电脑，不记
		a.rememberDevice(w, r, email)
	}
	return nil
}

// ---------- 请求验证码的浏览器 ----------

const (
	loginCookie  = "goblog_login"  // 请求验证码的浏览器标识，验证码只在这个浏览器里有效
	deviceCookie = "goblog_device" // 登录过的设备：不受别人刷验证码的影响。它不能用来登录
)

func (a *App) deviceMAC(email, id string) string { return a.mac("device|" + email + "|" + id) }

func (a *App) rememberDevice(w http.ResponseWriter, r *http.Request, email string) {
	if a.knownDevice(r, email) != "" {
		return
	}
	id := randomHex(16)
	sum := a.deviceMAC(email, id)
	if sum == "" {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: deviceCookie, Value: id + "." + sum, Path: "/", MaxAge: 365 * 86400,
		HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode})
}

// knownDevice 这个浏览器用这个邮箱登录过时返回它的标识，否则为空。
func (a *App) knownDevice(r *http.Request, email string) string {
	c, err := r.Cookie(deviceCookie)
	if err != nil {
		return ""
	}
	id, sum, _ := strings.Cut(c.Value, ".")
	if want := a.deviceMAC(email, id); id == "" || want == "" || !hmac.Equal([]byte(sum), []byte(want)) {
		return ""
	}
	return id
}

// loginClient 识别请求验证码 / 提交验证码的是哪个浏览器。
func (a *App) loginClient(r *http.Request, email string) otpClient {
	c := otpClient{source: ipBucket(a.clientIP(r))}
	if ck, err := r.Cookie(loginCookie); err == nil && len(ck.Value) == 32 {
		c.token = ck.Value
	}
	if id := a.knownDevice(r, email); id != "" {
		c.source, c.known = "device:"+id, true
	}
	return c
}

// ipBucket 计算频率时 IPv6 按 /64 网段算：一条宽带就有一整个 /64，按单个地址算等于不限制。
func ipBucket(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.Unmap().Is4() {
		return ip
	}
	p, err := addr.WithZone("").Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}

// writeSessionCookie 下发登录 cookie。保持登录的会话带上 session_days 天的过期时间；
// 每次续期都会重新下发，所以只要一直有访问就不会过期。
func (a *App) writeSessionCookie(w http.ResponseWriter, r *http.Request, token string, persistent bool) {
	c := &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	}
	if persistent {
		ttl := a.sessionTTL()
		c.Expires = time.Now().Add(ttl)
		c.MaxAge = int(ttl.Seconds())
	}
	http.SetCookie(w, c)
}

func (a *App) clearSession(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode,
	})
}

// clientIP 返回访客 IP。直接连接的对方是受信任的反向代理时，从 X-Forwarded-For
// 里从右往左找第一个不是受信任代理的地址（防止访客自己伪造这个请求头）。
func (a *App) clientIP(r *http.Request) string {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	mode := a.trustProxy()
	if !trustedProxy(peer, mode) {
		return peer
	}
	if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
		parts := strings.Split(strings.Join(xff, ","), ",")
		first := ""
		for i := len(parts) - 1; i >= 0; i-- {
			ip := cleanIP(parts[i])
			if ip == "" {
				continue
			}
			first = ip
			if !trustedProxy(ip, mode) || mode == "all" {
				return ip
			}
		}
		if first != "" {
			return first // 全是内网地址：取最左边的
		}
	}
	for _, h := range []string{"X-Real-IP", "CF-Connecting-IP"} {
		if ip := cleanIP(r.Header.Get(h)); ip != "" {
			return ip
		}
	}
	return peer
}

// cleanIP 去掉空格、端口和方括号，不是合法 IP 返回空。
func cleanIP(s string) string {
	s = strings.TrimSpace(s)
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	s = strings.Trim(s, "[]")
	ip := net.ParseIP(s)
	if ip == nil {
		return ""
	}
	return ip.String()
}

// trustedProxy 判断这个地址来的转发请求头是否可信。
func trustedProxy(addr, mode string) bool {
	ip := net.ParseIP(strings.Trim(addr, "[]"))
	if ip == nil {
		return false
	}
	switch mode {
	case "all":
		return true
	case "auto":
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	default: // local
		return ip.IsLoopback()
	}
}

// loginLimiter：同一 IP 连续输错验证码 5 次，锁定 10 分钟。
type loginLimiter struct {
	mu sync.Mutex
	m  map[string]*attempt
}

type attempt struct {
	fails int
	until time.Time
	last  time.Time
}

func newLoginLimiter() *loginLimiter { return &loginLimiter{m: map[string]*attempt{}} }

func (l *loginLimiter) blocked(ip string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a := l.m[ip]; a != nil && time.Now().Before(a.until) {
		return true, time.Until(a.until)
	}
	return false, 0
}

func (l *loginLimiter) fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.m) > 10000 {
		for k, v := range l.m {
			if now.Sub(v.last) > time.Hour {
				delete(l.m, k)
			}
		}
	}
	a := l.m[ip]
	if a == nil || now.Sub(a.last) > time.Hour {
		a = &attempt{}
		l.m[ip] = a
	}
	a.fails++
	a.last = now
	if a.fails >= 5 {
		a.until = now.Add(10 * time.Minute)
		a.fails = 0
	}
}

func (l *loginLimiter) reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, ip)
}
