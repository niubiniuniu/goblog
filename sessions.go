package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// 登录会话保存在数据库里，cookie 中只放随机令牌，数据库只存令牌的哈希。
// 这样才能列出“登录设备”，并单独让某台设备退出。

const (
	tempSessionIdle  = 12 * time.Hour  // 临时登录：12 小时不操作自动失效（关闭浏览器时 cookie 也会被删除）
	sessionTouchStep = 5 * time.Minute // 最近活动时间每 5 分钟最多写一次数据库
)

// Session 是一个登录会话（一台登录设备）。
type Session struct {
	ID         string // 令牌哈希
	Email      string
	Persistent bool
	CreatedAt  time.Time
	LastSeen   time.Time
	Expires    time.Time
	IP         string
	UserAgent  string
	Renewed    bool // 这次请求刚刚延长了有效期（需要重新下发 cookie）
}

func newSessionToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func sessionID(token string) string {
	h := sha256.Sum256([]byte("goblog-session:" + token))
	return hex.EncodeToString(h[:])
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) { // 不要把多字节字符截成半个
		s = s[:len(s)-1]
	}
	return s
}

// CreateSession 新建会话，返回令牌（放进 cookie）。
func (s *Store) CreateSession(email string, persistent bool, ttl time.Duration, ip, ua string) (string, Session, error) {
	token := newSessionToken()
	now := time.Now()
	if !persistent {
		ttl = tempSessionIdle
	}
	ss := Session{ID: sessionID(token), Email: email, Persistent: persistent, CreatedAt: now, LastSeen: now,
		Expires: now.Add(ttl), IP: clip(ip, 64), UserAgent: clip(ua, 400)}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE expires <= ?`, now.Unix())
	_, err := s.db.Exec(`INSERT INTO sessions (id, email, persistent, created_at, last_seen, expires, ip, user_agent)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, ss.ID, ss.Email, ss.Persistent, now.Unix(), now.Unix(), ss.Expires.Unix(), ss.IP, ss.UserAgent)
	return token, ss, err
}

func scanSession(sc interface{ Scan(...any) error }) (Session, error) {
	var ss Session
	var c, l, e int64
	err := sc.Scan(&ss.ID, &ss.Email, &ss.Persistent, &c, &l, &e, &ss.IP, &ss.UserAgent)
	ss.CreatedAt, ss.LastSeen, ss.Expires = time.Unix(c, 0), time.Unix(l, 0), time.Unix(e, 0)
	return ss, err
}

const sessionCols = `id, email, persistent, created_at, last_seen, expires, ip, user_agent`

// LookupSession 根据令牌查找有效会话，并顺便更新最近活动时间、延长有效期。
func (s *Store) LookupSession(token string, ttl time.Duration, ip string) (Session, error) {
	if token == "" || len(token) > 100 {
		return Session{}, ErrNotFound
	}
	now := time.Now()
	ss, err := scanSession(s.db.QueryRow(`SELECT `+sessionCols+` FROM sessions WHERE id = ? AND expires > ?`,
		sessionID(token), now.Unix()))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	if now.Sub(ss.LastSeen) >= sessionTouchStep || (ip != "" && ip != ss.IP) {
		if !ss.Persistent {
			ttl = tempSessionIdle
		}
		ss.LastSeen, ss.Expires, ss.IP, ss.Renewed = now, now.Add(ttl), clip(ip, 64), true
		s.writeMu.Lock()
		_, err = s.db.Exec(`UPDATE sessions SET last_seen = ?, expires = ?, ip = ? WHERE id = ?`,
			now.Unix(), ss.Expires.Unix(), ss.IP, ss.ID)
		s.writeMu.Unlock()
		if err != nil {
			return Session{}, err
		}
	}
	return ss, nil
}

// SessionValid 判断会话是否还有效。不算作一次活动，不会延长有效期。
func (s *Store) SessionValid(id string) bool {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id = ? AND expires > ?`, id, time.Now().Unix()).Scan(&n)
	return err == nil && n > 0
}

// Sessions 返回所有有效会话，最近活动的排在前面。
func (s *Store) Sessions() ([]Session, error) {
	rows, err := s.db.Query(`SELECT `+sessionCols+` FROM sessions WHERE expires > ? ORDER BY last_seen DESC`, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		ss, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ss)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSession(id string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`DELETE FROM sessions WHERE id = ?`, id)
	return err
}

// DeleteOtherSessions 让除当前设备以外的所有设备退出，返回退出的数量。
func (s *Store) DeleteOtherSessions(keepID string) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(`DELETE FROM sessions WHERE id <> ?`, keepID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ---------- 设备名称（从浏览器标识里粗略识别） ----------

func deviceName(ua string) (browser, system string) {
	u := strings.ToLower(ua)
	switch {
	case strings.Contains(u, "micromessenger"):
		browser = "微信"
	case strings.Contains(u, " qq/") || strings.Contains(u, "mqqbrowser"):
		browser = "QQ 浏览器"
	case strings.Contains(u, "edg/") || strings.Contains(u, "edga/") || strings.Contains(u, "edgios/"):
		browser = "Edge"
	case strings.Contains(u, "opr/") || strings.Contains(u, "opera"):
		browser = "Opera"
	case strings.Contains(u, "firefox/") || strings.Contains(u, "fxios/"):
		browser = "Firefox"
	case strings.Contains(u, "samsungbrowser"):
		browser = "三星浏览器"
	case strings.Contains(u, "ucbrowser"):
		browser = "UC 浏览器"
	case strings.Contains(u, "miuibrowser") || strings.Contains(u, "xiaomi/miuibrowser"):
		browser = "小米浏览器"
	case strings.Contains(u, "huaweibrowser"):
		browser = "华为浏览器"
	case strings.Contains(u, "chrome/") || strings.Contains(u, "crios/"):
		browser = "Chrome"
	case strings.Contains(u, "safari/"):
		browser = "Safari"
	case strings.Contains(u, "curl/"):
		browser = "curl"
	default:
		browser = "浏览器"
	}
	switch {
	case strings.Contains(u, "iphone"):
		system = "iPhone"
	case strings.Contains(u, "ipad"):
		system = "iPad"
	case strings.Contains(u, "harmonyos") || strings.Contains(u, "openharmony"):
		system = "鸿蒙"
	case strings.Contains(u, "android"):
		system = "安卓"
	case strings.Contains(u, "windows"):
		system = "Windows"
	case strings.Contains(u, "mac os x") || strings.Contains(u, "macintosh"):
		system = "Mac"
	case strings.Contains(u, "cros"):
		system = "ChromeOS"
	case strings.Contains(u, "linux"):
		system = "Linux"
	default:
		system = "未知系统"
	}
	return
}

// isMobileUA 用于显示手机还是电脑图标。
func isMobileUA(ua string) bool {
	u := strings.ToLower(ua)
	return strings.Contains(u, "mobile") || strings.Contains(u, "iphone") || strings.Contains(u, "android") || strings.Contains(u, "ipad")
}
