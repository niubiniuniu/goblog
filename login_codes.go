package main

import (
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"time"
)

// ============================================================
// 在已登录的设备上查看登录验证码
//
// 在新设备上请求验证码时，其他已登录设备的写作台会实时显示它，不用打开邮箱。
//   - 只显示发给自己这个邮箱的；临时登录的设备（多半是别人的电脑）不显示；
//   - 验证码用掉、输错次数过多或过期后自动消失；
//   - 明文只在内存里，不写进数据库和日志。
// ============================================================

// LoginCode 是写作台上显示的一条验证码。
type LoginCode struct {
	Code       string `json:"code"`
	Device     string `json:"device"` // 请求验证码的浏览器
	IP         string `json:"ip"`
	Left       int    `json:"left"` // 剩余秒数
	MailFailed bool   `json:"mailFailed"`

	created time.Time
}

func (m *otpManager) notifyLocked() {
	for ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default: // 已经有一个没处理的通知
		}
	}
}

func (m *otpManager) subscribe() chan struct{} {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.subs == nil {
		m.subs = map[chan struct{}]struct{}{}
	}
	m.subs[ch] = struct{}{}
	return ch
}

func (m *otpManager) unsubscribe(ch chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.subs, ch)
}

// pending 返回发给这个邮箱、还能用的验证码，新的在前。顺便清掉过期的。
func (m *otpManager) pending(email string) []LoginCode {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	out := []LoginCode{}
	for k, e := range m.codes {
		if !now.Before(e.expires) {
			delete(m.codes, k)
			continue
		}
		if e.code == "" || len(k) <= len(email) || k[:len(email)+1] != email+"\x00" {
			continue
		}
		b, sys := deviceName(e.ua)
		out = append(out, LoginCode{Code: e.code, Device: b + "（" + sys + "）", IP: e.ip,
			Left: int(e.expires.Sub(now).Seconds()), MailFailed: e.mailFailed, created: e.created})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].created.After(out[j].created) })
	return out
}

// handleCodeEvents 实时推送当前有效的验证码。
func (a *App) handleCodeEvents(w http.ResponseWriter, r *http.Request) {
	sess, _ := a.session(r)
	if !sess.Persistent {
		w.WriteHeader(http.StatusNoContent) // 浏览器收到 204 就不再重连
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	ch := a.otp.subscribe()
	defer a.otp.unsubscribe(ch)

	// 连接会开很久，期间这台设备可能被退出登录、邮箱可能被移出白名单，所以每次发送前都重新确认
	send := func(codes bool) bool {
		if !a.store.SessionValid(sess.ID) || !a.cfg().EmailAllowed(sess.Email) {
			return false
		}
		msg := ": ping\n\n"
		if codes {
			b, _ := json.Marshal(a.otp.pending(sess.Email))
			msg = "event: codes\ndata: " + string(b) + "\n\n"
		}
		_ = rc.SetWriteDeadline(time.Now().Add(time.Minute))
		if _, err := io.WriteString(w, msg); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	ok := send(true)
	for ok {
		select {
		case <-r.Context().Done():
			return
		case <-a.files.done: // 服务器正在停止
			return
		case <-ch:
			ok = send(true)
		case <-ping.C:
			ok = send(false)
		}
	}
}
