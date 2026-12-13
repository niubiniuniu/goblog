package main

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Mailer 通过 SMTP 发信。587 端口使用 STARTTLS，465 端口使用 SSL；不允许明文发送密码。
type Mailer struct {
	cfg       SMTPConfig
	tlsConfig *tls.Config // 为空时使用系统证书校验服务器（测试时可替换）
	timeout   time.Duration
}

func NewMailer(cfg SMTPConfig) *Mailer {
	return &Mailer{cfg: cfg, timeout: 30 * time.Second}
}

// loginAuth 实现 AUTH LOGIN（部分邮箱服务商不支持 PLAIN）。
type loginAuth struct{ user, pass string }

func (a loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS {
		return "", nil, errors.New("拒绝在未加密的连接上发送密码")
	}
	return "LOGIN", nil, nil
}

func (a loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	p := strings.ToLower(string(fromServer))
	switch {
	case strings.Contains(p, "user"):
		return []byte(a.user), nil
	case strings.Contains(p, "pass"):
		return []byte(a.pass), nil
	}
	return nil, fmt.Errorf("SMTP 服务器返回了无法识别的 LOGIN 提示: %q", fromServer)
}

func (m *Mailer) tlsConf() *tls.Config {
	if m.tlsConfig != nil {
		c := m.tlsConfig.Clone()
		if c.ServerName == "" {
			c.ServerName = m.cfg.Host
		}
		return c
	}
	return &tls.Config{ServerName: m.cfg.Host, MinVersion: tls.VersionTLS12}
}

// Send 发送一封纯文本邮件。
func (m *Mailer) Send(to, subject, body string) error {
	c := m.cfg
	if c.Host == "" || c.From == "" {
		return errors.New("SMTP 未配置")
	}
	if !validEmail(to) {
		return fmt.Errorf("收件邮箱格式不正确: %q", to)
	}
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	dialer := &net.Dialer{Timeout: 15 * time.Second}

	var conn net.Conn
	var err error
	if c.Port == 465 {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, m.tlsConf())
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("连接 SMTP 服务器 %s 失败: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(m.timeout))

	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("SMTP 握手失败: %w", err)
	}
	defer client.Close()

	if err := client.Hello(heloName(c.From)); err != nil {
		return fmt.Errorf("SMTP EHLO 失败: %w", err)
	}
	if c.Port != 465 {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("SMTP 服务器不支持 STARTTLS，为了安全拒绝明文发信（如果服务商用 465 端口，请把 port 改成 465）")
		}
		if err := client.StartTLS(m.tlsConf()); err != nil {
			return fmt.Errorf("STARTTLS 失败: %w", err)
		}
	}
	if c.Username != "" {
		ok, mechs := client.Extension("AUTH")
		if !ok {
			return errors.New("SMTP 服务器不支持登录认证（AUTH）")
		}
		var auth smtp.Auth
		upper := strings.ToUpper(mechs)
		switch {
		case strings.Contains(upper, "PLAIN"):
			auth = smtp.PlainAuth("", c.Username, c.Password, c.Host)
		case strings.Contains(upper, "LOGIN"):
			auth = loginAuth{c.Username, c.Password}
		default:
			return fmt.Errorf("SMTP 服务器只支持这些认证方式: %s（需要 PLAIN 或 LOGIN）", mechs)
		}
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("SMTP 登录失败（检查账号和密码/授权码）: %w", err)
		}
	}
	if err := client.Mail(c.From); err != nil {
		return fmt.Errorf("SMTP 发件人被拒绝: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("SMTP 收件人被拒绝: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP DATA 失败: %w", err)
	}
	if _, err := w.Write(buildMessage(c.FromName, c.From, to, subject, body)); err != nil {
		return fmt.Errorf("写入邮件内容失败: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("SMTP 服务器拒收邮件: %w", err)
	}
	_ = client.Quit()
	return nil
}

func emailDomain(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return addr[i+1:]
	}
	return "localhost"
}

func heloName(from string) string {
	d := emailDomain(from)
	if d == "" || strings.ContainsAny(d, " \r\n") {
		return "localhost"
	}
	return d
}

func stripCRLF(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }

// buildMessage 生成 UTF-8 编码的纯文本邮件（正文 base64，标题和发件人名 RFC 2047 编码）。
func buildMessage(fromName, from, to, subject, body string) []byte {
	var b bytes.Buffer
	hdr := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	hdr("From", (&mail.Address{Name: stripCRLF(fromName), Address: from}).String())
	hdr("To", (&mail.Address{Address: to}).String())
	hdr("Subject", mime.BEncoding.Encode("UTF-8", stripCRLF(subject)))
	hdr("Date", time.Now().Format(time.RFC1123Z))
	hdr("Message-ID", "<"+randomHex(16)+"@"+emailDomain(from)+">")
	hdr("MIME-Version", "1.0")
	hdr("Content-Type", `text/plain; charset="UTF-8"`)
	hdr("Content-Transfer-Encoding", "base64")
	hdr("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(body, "\n", "\r\n")))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return b.Bytes()
}
