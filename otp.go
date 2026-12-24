package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"
)

// 验证码规则
const (
	otpMaxTries       = 5                // 每个验证码最多输错 5 次
	otpResendInterval = 60 * time.Second // 同一来源对同一邮箱 60 秒内只能发一次
	otpPerEmailHour   = 10               // 陌生设备合计：同一邮箱每小时最多 10 次
	otpPerClientHour  = 5                // 其中同一来源最多 5 次，免得一个人把次数用光
	otpPerIPWindow    = 10 * time.Minute // 同一 IP 每 10 分钟……
	otpPerIPMax       = 10               // ……最多请求 10 次
)

var errOTPTooSoon = errors.New("too soon")

type otpEntry struct {
	hash    [32]byte
	expires time.Time
	tries   int

	// 给已登录设备看的（见 login_codes.go）。只有白名单邮箱的验证码才留明文，只在内存里，用掉或过期就删
	code       string
	ip, ua     string
	created    time.Time
	mailFailed bool
}

// otpManager 在内存中保存验证码，重启后旧验证码失效。
type otpManager struct {
	mu     sync.Mutex
	codes  map[string]*otpEntry   // 邮箱 + 浏览器标识 -> 验证码
	sends  map[string][]time.Time // 邮箱、邮箱 + 来源 -> 发送时间
	ipReqs map[string][]time.Time // IP -> 请求时间
	now    func() time.Time
	subs   map[chan struct{}]struct{} // 验证码有增减时通知（写作台实时显示用）
}

// otpClient 是请求验证码的一方。
//
// 验证码只能在请求它的那个浏览器里用（token 存在 cookie 里）：别人拿着同一个邮箱
// 反复请求或故意输错，用的是他自己的那一份，不会让真正的主人手里的验证码失效。
type otpClient struct {
	token  string // 这个浏览器的随机标识
	source string // 计算频率用：IP，或者登录过的设备
	known  bool   // 用这个邮箱登录过的设备，不受陌生设备的次数限制影响
	show   bool   // 在已登录的设备上显示这次的验证码（只用于白名单邮箱）
	ip, ua string // 显示是谁在请求
}

func newOTPManager() *otpManager {
	return &otpManager{
		codes:  map[string]*otpEntry{},
		sends:  map[string][]time.Time{},
		ipReqs: map[string][]time.Time{},
		now:    time.Now,
	}
}

func otpHash(email, code string) [32]byte { return sha256.Sum256([]byte(email + "\x00" + code)) }

func keepSince(ts []time.Time, since time.Time) []time.Time {
	out := ts[:0]
	for _, t := range ts {
		if t.After(since) {
			out = append(out, t)
		}
	}
	return out
}

func (m *otpManager) pruneLocked(now time.Time) {
	if len(m.codes)+len(m.sends)+len(m.ipReqs) < 2000 {
		return
	}
	for k, e := range m.codes {
		if now.After(e.expires) {
			delete(m.codes, k)
		}
	}
	for k, v := range m.sends {
		if v = keepSince(v, now.Add(-time.Hour)); len(v) == 0 {
			delete(m.sends, k)
		} else {
			m.sends[k] = v
		}
	}
	for k, v := range m.ipReqs {
		if v = keepSince(v, now.Add(-otpPerIPWindow)); len(v) == 0 {
			delete(m.ipReqs, k)
		} else {
			m.ipReqs[k] = v
		}
	}
}

// allowIP 记录一次来自该 IP 的发码请求，超过频率返回 false。
func (m *otpManager) allowIP(ip string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.pruneLocked(now)
	r := keepSince(m.ipReqs[ip], now.Add(-otpPerIPWindow))
	if len(r) >= otpPerIPMax {
		m.ipReqs[ip] = r
		return false
	}
	m.ipReqs[ip] = append(r, now)
	return true
}

// issue 为邮箱生成新验证码。无论邮箱是否在白名单都会计入频率限制，避免被用来探测白名单。
// 返回 errOTPTooSoon 时，wait 是还需等待的时间。
func (m *otpManager) issue(email string, c otpClient, ttl time.Duration) (code string, wait time.Duration, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	own := email + "\x00" + c.source
	mine := keepSince(m.sends[own], now.Add(-time.Hour))
	all := keepSince(m.sends[email], now.Add(-time.Hour))
	m.sends[own], m.sends[email] = mine, all
	limit := otpPerClientHour
	if c.known {
		limit = otpPerEmailHour
	}
	if n := len(mine); n > 0 {
		if d := mine[n-1].Add(otpResendInterval).Sub(now); d > 0 {
			return "", d, errOTPTooSoon
		}
		if n >= limit {
			return "", mine[0].Add(time.Hour).Sub(now), errOTPTooSoon
		}
	}
	if n := len(all); !c.known && n >= otpPerEmailHour {
		return "", all[0].Add(time.Hour).Sub(now), errOTPTooSoon
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", 0, err
	}
	code = fmt.Sprintf("%06d", n.Int64())
	m.sends[own] = append(mine, now)
	if !c.known {
		m.sends[email] = append(all, now)
	}
	for k, e := range m.codes { // 过期的马上清掉，不让明文留着
		if now.After(e.expires) {
			delete(m.codes, k)
		}
	}
	e := &otpEntry{hash: otpHash(email, code), expires: now.Add(ttl)}
	if c.show {
		e.code, e.ip, e.ua, e.created = code, clip(c.ip, 64), clip(c.ua, 400), now
	}
	m.codes[email+"\x00"+c.token] = e
	m.notifyLocked()
	return code, 0, nil
}

// mailFailed 邮件没有发出去：撤回这次的发送记录，可以马上重发。
// 验证码仍然有效，因为在已登录的设备上能看到它。
func (m *otpManager) mailFailed(email string, c otpClient, code string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.codes[email+"\x00"+c.token]; e != nil && e.code == code {
		e.mailFailed = true
		m.notifyLocked()
	}
	keys := []string{email + "\x00" + c.source}
	if !c.known {
		keys = append(keys, email)
	}
	for _, k := range keys {
		if s := m.sends[k]; len(s) > 0 {
			m.sends[k] = s[:len(s)-1]
		}
	}
}

// verify 校验验证码；成功后验证码立即作废（只能用一次）。
func (m *otpManager) verify(email string, c otpClient, code string) bool {
	code = strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		if r >= '０' && r <= '９' { // 全角数字
			return '0' + (r - '０')
		}
		return -1
	}, code)
	m.mu.Lock()
	defer m.mu.Unlock()
	key := email + "\x00" + c.token
	e := m.codes[key]
	if e == nil {
		return false
	}
	if m.now().After(e.expires) {
		delete(m.codes, key)
		return false
	}
	h := otpHash(email, code)
	if len(code) == 6 && subtle.ConstantTimeCompare(h[:], e.hash[:]) == 1 {
		delete(m.codes, key)
		m.notifyLocked()
		return true
	}
	e.tries++
	if e.tries >= otpMaxTries {
		delete(m.codes, key)
		m.notifyLocked()
	}
	return false
}
