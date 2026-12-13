package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"mime"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP 是一个支持 STARTTLS 和 AUTH PLAIN/LOGIN 的最小 SMTP 服务器，仅用于测试。
type fakeSMTP struct {
	ln       net.Listener
	tlsConf  *tls.Config
	starttls bool
	mechs    string
	user     string
	pass     string

	mu   sync.Mutex
	msgs []fakeMsg
}

type fakeMsg struct {
	from, to, data string
	tls            bool
}

func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "fake smtp"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

func startFakeSMTP(t *testing.T, starttls bool, mechs string) (*fakeSMTP, *x509.CertPool) {
	t.Helper()
	cert, pool := testCert(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, tlsConf: &tls.Config{Certificates: []tls.Certificate{cert}},
		starttls: starttls, mechs: mechs, user: "blog@example.com", pass: "secret"}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return f, pool
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) handle(conn net.Conn) {
	defer func() { conn.Close() }()
	r := bufio.NewReader(conn)
	w := func(s string) { fmt.Fprintf(conn, "%s\r\n", s) }
	read := func() string { l, _ := r.ReadString('\n'); return strings.TrimRight(l, "\r\n") }
	tlsOn, authed := false, false
	var cur fakeMsg
	w("220 fake ESMTP ready")
	for {
		line := read()
		if line == "" {
			return
		}
		up := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(up, "EHLO"), strings.HasPrefix(up, "HELO"):
			w("250-fake")
			if f.starttls && !tlsOn {
				w("250-STARTTLS")
			}
			if tlsOn || !f.starttls {
				w("250-AUTH " + f.mechs)
			}
			w("250 8BITMIME")
		case up == "STARTTLS":
			w("220 go ahead")
			tc := tls.Server(conn, f.tlsConf)
			if err := tc.Handshake(); err != nil {
				return
			}
			conn, r, tlsOn = tc, bufio.NewReader(tc), true
		case strings.HasPrefix(up, "AUTH PLAIN "):
			raw, _ := base64.StdEncoding.DecodeString(line[len("AUTH PLAIN "):])
			parts := strings.Split(string(raw), "\x00")
			if len(parts) == 3 && parts[1] == f.user && parts[2] == f.pass {
				authed = true
				w("235 ok")
			} else {
				w("535 bad credentials")
			}
		case up == "AUTH LOGIN":
			w("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
			u, _ := base64.StdEncoding.DecodeString(read())
			w("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
			p, _ := base64.StdEncoding.DecodeString(read())
			if string(u) == f.user && string(p) == f.pass {
				authed = true
				w("235 ok")
			} else {
				w("535 bad credentials")
			}
		case strings.HasPrefix(up, "MAIL FROM:"):
			if !authed {
				w("530 auth required")
				continue
			}
			addr, _, _ := strings.Cut(strings.TrimSpace(line[10:]), " ")
			cur = fakeMsg{from: strings.Trim(addr, "<>"), tls: tlsOn}
			w("250 ok")
		case strings.HasPrefix(up, "RCPT TO:"):
			cur.to = strings.Trim(line[8:], "<> ")
			w("250 ok")
		case up == "DATA":
			w("354 end with .")
			var b strings.Builder
			for {
				l := read()
				if l == "." {
					break
				}
				b.WriteString(l + "\n")
			}
			cur.data = b.String()
			f.mu.Lock()
			f.msgs = append(f.msgs, cur)
			f.mu.Unlock()
			w("250 queued")
		case up == "QUIT":
			w("221 bye")
			return
		default:
			w("502 unknown")
		}
	}
}

func (f *fakeSMTP) messages() []fakeMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeMsg(nil), f.msgs...)
}

func testMailer(f *fakeSMTP, pool *x509.CertPool, pass string) *Mailer {
	m := NewMailer(SMTPConfig{Host: "127.0.0.1", Port: f.port(), Username: "blog@example.com",
		Password: pass, From: "blog@example.com", FromName: "我的博客"})
	m.tlsConfig = &tls.Config{RootCAs: pool}
	m.timeout = 5 * time.Second
	return m
}

func decodeBody(t *testing.T, data string) (*mail.Message, string) {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, msg.Body))
	return msg, string(b)
}

func TestMailerStartTLSPlain(t *testing.T) {
	f, pool := startFakeSMTP(t, true, "PLAIN LOGIN")
	if err := testMailer(f, pool, "secret").Send("me@example.com", "【我的博客】登录验证码 123456", "验证码是：123456\n第二行"); err != nil {
		t.Fatal(err)
	}
	msgs := f.messages()
	if len(msgs) != 1 || !msgs[0].tls || msgs[0].to != "me@example.com" || msgs[0].from != "blog@example.com" {
		t.Fatalf("收到的邮件不对: %+v", msgs)
	}
	msg, body := decodeBody(t, msgs[0].data)
	subj, _ := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	from, _ := mail.ParseAddress(msg.Header.Get("From"))
	if subj != "【我的博客】登录验证码 123456" || from.Name != "我的博客" || !strings.Contains(body, "验证码是：123456\r\n第二行") {
		t.Errorf("邮件内容不对: subject=%q from=%+v body=%q", subj, from, body)
	}
}

func TestMailerLoginAuth(t *testing.T) {
	f, pool := startFakeSMTP(t, true, "LOGIN")
	if err := testMailer(f, pool, "secret").Send("me@example.com", "s", "b"); err != nil {
		t.Fatal(err)
	}
	if len(f.messages()) != 1 {
		t.Fatal("AUTH LOGIN 方式没有发出邮件")
	}
}

func TestMailerErrors(t *testing.T) {
	f, pool := startFakeSMTP(t, true, "PLAIN")
	if err := testMailer(f, pool, "wrong").Send("me@example.com", "s", "b"); err == nil || !strings.Contains(err.Error(), "登录失败") {
		t.Errorf("密码错误应报登录失败，got %v", err)
	}
	// 证书不受信任时必须失败
	m := testMailer(f, pool, "secret")
	m.tlsConfig = &tls.Config{RootCAs: x509.NewCertPool()}
	if err := m.Send("me@example.com", "s", "b"); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("证书不受信任应失败，got %v", err)
	}
	// 服务器不支持 STARTTLS 时拒绝明文发送密码
	plain, pool2 := startFakeSMTP(t, false, "PLAIN")
	if err := testMailer(plain, pool2, "secret").Send("me@example.com", "s", "b"); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("不支持 STARTTLS 时应拒绝，got %v", err)
	}
	if len(plain.messages()) != 0 {
		t.Error("不应以明文发出邮件")
	}
	if err := testMailer(f, pool, "secret").Send("bad\r\nBcc: x@y.com", "s", "b"); err == nil {
		t.Error("非法收件地址应被拒绝")
	}
	// 连不上
	m = NewMailer(SMTPConfig{Host: "127.0.0.1", Port: 1, From: "a@b.com"})
	if err := m.Send("me@example.com", "s", "b"); err == nil {
		t.Error("连不上服务器应报错")
	}
}

func TestBuildMessageHeaderInjection(t *testing.T) {
	msg := string(buildMessage("名字\r\nBcc: evil@x.com", "a@b.com", "c@d.com", "标题\r\nBcc: evil@x.com", "正文"))
	head, _, _ := strings.Cut(msg, "\r\n\r\n")
	for _, l := range strings.Split(head, "\r\n") {
		if strings.HasPrefix(strings.ToLower(l), "bcc:") {
			t.Fatalf("发生了邮件头注入:\n%s", head)
		}
	}
	if !strings.Contains(head, "Content-Transfer-Encoding: base64") {
		t.Error("缺少编码头")
	}
}
