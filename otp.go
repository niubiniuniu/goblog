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
	otpResendInterval = 60 * time.Second // 同一邮箱 60 秒内只能发一次
	otpPerEmailHour   = 10               // 同一邮箱每小时最多 10 次
	otpPerIPWindow    = 10 * time.Minute // 同一 IP 每 10 分钟……
	otpPerIPMax       = 10               // ……最多请求 10 次
)

var errOTPTooSoon = errors.New("too soon")

type otpEntry struct {
	hash    [32]byte
	expires time.Time
	tries   int
}

// otpManager 在内存中保存验证码（只存哈希），重启后旧验证码失效。
type otpManager struct {
	mu     sync.Mutex
	codes  map[string]*otpEntry
	sends  map[string][]time.Time // 邮箱 -> 发送时间
	ipReqs map[string][]time.Time // IP -> 请求时间
	now    func() time.Time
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
func (m *otpManager) issue(email string, ttl time.Duration) (code string, wait time.Duration, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	s := keepSince(m.sends[email], now.Add(-time.Hour))
	if n := len(s); n > 0 {
		if d := s[n-1].Add(otpResendInterval).Sub(now); d > 0 {
			m.sends[email] = s
			return "", d, errOTPTooSoon
		}
		if n >= otpPerEmailHour {
			m.sends[email] = s
			return "", s[0].Add(time.Hour).Sub(now), errOTPTooSoon
		}
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", 0, err
	}
	code = fmt.Sprintf("%06d", n.Int64())
	m.sends[email] = append(s, now)
	m.codes[email] = &otpEntry{hash: otpHash(email, code), expires: now.Add(ttl)}
	return code, 0, nil
}

// revoke 作废验证码（例如邮件发送失败时），并撤回这次的发送记录。
func (m *otpManager) revoke(email string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.codes, email)
	if s := m.sends[email]; len(s) > 0 {
		m.sends[email] = s[:len(s)-1]
	}
}

// verify 校验验证码；成功后验证码立即作废（只能用一次）。
func (m *otpManager) verify(email, code string) bool {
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
	e := m.codes[email]
	if e == nil {
		return false
	}
	if m.now().After(e.expires) {
		delete(m.codes, email)
		return false
	}
	h := otpHash(email, code)
	if len(code) == 6 && subtle.ConstantTimeCompare(h[:], e.hash[:]) == 1 {
		delete(m.codes, email)
		return true
	}
	e.tries++
	if e.tries >= otpMaxTries {
		delete(m.codes, email)
	}
	return false
}
