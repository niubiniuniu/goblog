package main

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// ---------- 模拟的验证器 ----------

func cborHead(major byte, n int) []byte {
	switch {
	case n < 24:
		return []byte{major<<5 | byte(n)}
	case n < 256:
		return []byte{major<<5 | 24, byte(n)}
	}
	return []byte{major<<5 | 25, byte(n >> 8), byte(n)}
}
func cborInt(n int) []byte {
	if n < 0 {
		return cborHead(1, -1-n)
	}
	return cborHead(0, n)
}
func cborBytes(b []byte) []byte { return append(cborHead(2, len(b)), b...) }
func cborText(s string) []byte  { return append(cborHead(3, len(s)), s...) }

type softKey struct {
	id     []byte
	signer crypto.Signer
	cose   []byte
	count  uint32
	flags  byte
	rp     string // 认证器数据里的域名
	origin string
	user   string
	cross  bool
}

func newSoftKey(t *testing.T, kind string) *softKey {
	t.Helper()
	k := &softKey{id: []byte(randomHex(16)), flags: 0x05, rp: "blog.test", origin: "https://blog.test"}
	var parts [][]byte
	switch kind {
	case "es256":
		p, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		pub, err := p.PublicKey.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		k.signer = p
		parts = [][]byte{cborHead(5, 5), cborInt(1), cborInt(2), cborInt(3), cborInt(-7), cborInt(-1), cborInt(1), cborInt(-2), cborBytes(pub[1:33]), cborInt(-3), cborBytes(pub[33:])}
	case "eddsa":
		pub, p, _ := ed25519.GenerateKey(rand.Reader)
		k.signer = p
		parts = [][]byte{cborHead(5, 4), cborInt(1), cborInt(1), cborInt(3), cborInt(-8), cborInt(-1), cborInt(6), cborInt(-2), cborBytes(pub)}
	case "rs256":
		p, _ := rsa.GenerateKey(rand.Reader, 2048)
		k.signer = p
		parts = [][]byte{cborHead(5, 4), cborInt(1), cborInt(3), cborInt(3), cborInt(-257), cborInt(-1), cborBytes(p.N.Bytes()), cborInt(-2), cborBytes(big.NewInt(int64(p.E)).Bytes())}
	}
	k.cose = bytes.Join(parts, nil)
	return k
}

func (k *softKey) auth(withCred bool) []byte {
	h := sha256.Sum256([]byte(k.rp))
	flags := k.flags
	if withCred {
		flags |= 0x40
	}
	b := append(h[:], flags)
	b = binary.BigEndian.AppendUint32(b, k.count)
	if withCred {
		b = append(b, make([]byte, 16)...)
		b = binary.BigEndian.AppendUint16(b, uint16(len(k.id)))
		b = append(append(b, k.id...), k.cose...)
	}
	return b
}

func (k *softKey) client(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": k.origin, "crossOrigin": k.cross})
	return b
}

func (k *softKey) create(challenge string) map[string]any {
	obj := bytes.Join([][]byte{cborHead(5, 3), cborText("fmt"), cborText("none"), cborText("attStmt"), cborHead(5, 0), cborText("authData"), cborBytes(k.auth(true))}, nil)
	return map[string]any{"id": b64.EncodeToString(k.id), "clientDataJSON": b64.EncodeToString(k.client("webauthn.create", challenge)),
		"attestationObject": b64.EncodeToString(obj), "transports": []string{"internal", "<x>"}}
}

func (k *softKey) get(t *testing.T, challenge string) map[string]any {
	auth, client := k.auth(false), k.client("webauthn.get", challenge)
	h := sha256.Sum256(client)
	msg := append(bytes.Clone(auth), h[:]...)
	var sig []byte
	var err error
	if _, ok := k.signer.(ed25519.PrivateKey); ok {
		sig, err = k.signer.Sign(rand.Reader, msg, crypto.Hash(0))
	} else {
		d := sha256.Sum256(msg)
		sig, err = k.signer.Sign(rand.Reader, d[:], crypto.SHA256)
	}
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"id": b64.EncodeToString(k.id), "clientDataJSON": b64.EncodeToString(client), "authenticatorData": b64.EncodeToString(auth),
		"signature": b64.EncodeToString(sig), "userHandle": k.user}
}

type passkeyEnv struct {
	t    *testing.T
	app  *App
	base string
	c    *http.Client
	csrf string
}

func (e *passkeyEnv) post(c *http.Client, path string, body any) (int, map[string]any, *http.Response) {
	e.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.base+path, bytes.NewReader(b))
	req.Host = "blog.test"
	req.Header.Set("Content-Type", "application/json")
	if c == e.c {
		req.Header.Set("X-CSRF-Token", e.csrf)
	}
	r, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer r.Body.Close()
	raw, _ := io.ReadAll(r.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return r.StatusCode, out, r
}

func (e *passkeyEnv) challenge(c *http.Client, path string) string {
	e.t.Helper()
	code, d, _ := e.post(c, path, nil)
	s, _ := d["challenge"].(string)
	if code != 200 || s == "" {
		e.t.Fatalf("%s: %d %v", path, code, d)
	}
	return s
}

func (e *passkeyEnv) add(k *softKey) (int, map[string]any) {
	code, d, _ := e.post(e.c, "/admin/passkeys", k.create(e.challenge(e.c, "/admin/passkeys/options")))
	return code, d
}

func (e *passkeyEnv) login(k *softKey) (int, map[string]any, *http.Response) {
	c := noRedirectClient()
	return e.post(c, "/login/passkey", k.get(e.t, e.challenge(c, "/login/passkey/options")))
}

func newPasskeyEnv(t *testing.T) (*passkeyEnv, *[]sentMail) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/devices")
	// Go 1.27 起，请求设置了 Host 时按 Host 找 cookie
	from, _ := url.Parse(srv.URL)
	c.Jar.SetCookies(&url.URL{Scheme: "http", Host: "blog.test"}, c.Jar.Cookies(from))
	return &passkeyEnv{t, app, srv.URL, c, csrfRe.FindStringSubmatch(page)[1]}, sent
}

func TestPasskeyLogin(t *testing.T) {
	e, sent := newPasskeyEnv(t)
	for _, kind := range []string{"es256", "eddsa", "rs256"} {
		k := newSoftKey(t, kind)
		mails := len(*sent)
		if code, d := e.add(k); code != 200 {
			t.Fatalf("%s 添加: %d %v", kind, code, d)
		}
		if len(*sent) != mails+1 || !strings.Contains((*sent)[mails].subject, "通行密钥") {
			t.Error("添加后应发邮件告知")
		}
		if code, d := e.add(k); code != 400 || !strings.Contains(d["error"].(string), "已经添加过") {
			t.Errorf("重复添加: %d %v", code, d)
		}
		k.user = b64.EncodeToString(passkeyUser("admin@example.com"))
		code, d, r := e.login(k)
		if code != 200 || d["next"] != "/admin" {
			t.Fatalf("%s 登录: %d %v", kind, code, d)
		}
		ck := strings.Join(r.Header.Values("Set-Cookie"), "\n")
		if !strings.Contains(ck, sessionCookie+"=") || !strings.Contains(ck, "Max-Age=") {
			t.Errorf("没有下发登录 cookie: %s", ck)
		}
	}
	list, _ := e.app.store.Passkeys()
	if len(list) != 3 || list[0].LastUsed.IsZero() || list[0].Transports != "internal" || list[0].RPID != "blog.test" {
		t.Fatalf("%+v", list)
	}

	// 临时登录、登录后跳转
	k := newSoftKey(t, "es256")
	e.add(k)
	c := noRedirectClient()
	in := k.get(t, e.challenge(c, "/login/passkey/options"))
	in["temp"], in["next"] = true, "//evil.com"
	code, d, r := e.post(c, "/login/passkey", in)
	if code != 200 || d["next"] != "/admin" || strings.Contains(strings.Join(r.Header.Values("Set-Cookie"), ""), "Max-Age") {
		t.Errorf("临时登录: %d %v %v", code, d, r.Header.Values("Set-Cookie"))
	}
	// 同一份登录数据不能重放
	if code, _, _ := e.post(noRedirectClient(), "/login/passkey", in); code != 401 {
		t.Errorf("重放应失败: %d", code)
	}

	// 登录页有按钮；用 IP 访问时没有
	req, _ := http.NewRequest("GET", e.base+"/login", nil)
	req.Host = "blog.test"
	res, _ := http.DefaultClient.Do(req)
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(b), `id="passkeyLogin"`) {
		t.Error("登录页应有通行密钥按钮")
	}
	if _, body := getPage(t, noRedirectClient(), e.base+"/login"); strings.Contains(body, `id="passkeyLogin"`) {
		t.Error("用 IP 访问时不应显示按钮")
	}

	// 改名、删除；删除后不能再登录
	p, _ := e.app.store.PasskeyByCred(k.id)
	id := "/admin/passkeys/" + itoaInt(p.ID)
	if code, _ := post(t, e.c, e.base+id+"/rename", url.Values{"csrf": {e.csrf}, "name": {"  我的   手机 "}}); code != 303 {
		t.Error("改名失败")
	}
	if _, page := getPage(t, e.c, e.base+"/admin/devices"); !strings.Contains(page, "我的 手机") {
		t.Error("设备页应显示新名称")
	}
	if code, _ := post(t, e.c, e.base+id+"/delete", url.Values{"csrf": {e.csrf}}); code != 303 {
		t.Error("删除失败")
	}
	if code, d, _ := e.login(k); code != 401 || d["unknown"] != true {
		t.Errorf("删除后不能登录: %d %v", code, d)
	}
}

func TestPasskeyRejects(t *testing.T) {
	e, _ := newPasskeyEnv(t)
	good := newSoftKey(t, "es256")
	good.count = 5
	if code, d := e.add(good); code != 200 {
		t.Fatal(code, d)
	}
	try := func(name string, change func(k *softKey, in map[string]any)) {
		t.Helper()
		e.app.limiter = newLoginLimiter()
		k := *good
		k.count = 1000
		change(&k, nil)
		c := noRedirectClient()
		in := k.get(t, e.challenge(c, "/login/passkey/options"))
		change(&softKey{}, in)
		if code, d, r := e.post(c, "/login/passkey", in); code != 401 || strings.Contains(strings.Join(r.Header.Values("Set-Cookie"), ""), sessionCookie) {
			t.Errorf("%s 应该被拒绝: %d %v", name, code, d)
		}
	}
	key := func(f func(k *softKey)) func(*softKey, map[string]any) {
		return func(k *softKey, in map[string]any) {
			if in == nil {
				f(k)
			}
		}
	}
	data := func(f func(in map[string]any)) func(*softKey, map[string]any) {
		return func(k *softKey, in map[string]any) {
			if in != nil {
				f(in)
			}
		}
	}
	other := newSoftKey(t, "es256")
	try("钓鱼网站来源", key(func(k *softKey) { k.origin = "https://blog.test.evil.com" }))
	try("http 来源", key(func(k *softKey) { k.origin = "http://blog.test" }))
	try("别的域名", key(func(k *softKey) { k.rp = "evil.com" }))
	try("嵌在别的网站里", key(func(k *softKey) { k.cross = true }))
	try("没有验证指纹", key(func(k *softKey) { k.flags = 0x01 }))
	try("没有本人操作", key(func(k *softKey) { k.flags = 0x04 }))
	try("别的私钥签名", key(func(k *softKey) { k.signer = other.signer }))
	try("计数没有增加", key(func(k *softKey) { k.count = 5 }))
	try("计数变成 0", key(func(k *softKey) { k.count = 0 }))
	try("别的用户标识", key(func(k *softKey) { k.user = b64.EncodeToString([]byte("someone")) }))
	try("空签名", data(func(in map[string]any) { in["signature"] = "" }))
	try("空认证器数据", data(func(in map[string]any) { in["authenticatorData"] = "" }))
	try("乱写的数据", data(func(in map[string]any) { in["clientDataJSON"] = "!!!" }))
	try("自己编的挑战值", data(func(in map[string]any) {
		k := *good
		k.count = 1001
		for f, v := range k.get(t, b64.EncodeToString([]byte("abc.9999999999.xyz"))) {
			in[f] = v
		}
	}))
	try("拿添加用的挑战值来登录", data(func(in map[string]any) {
		k := *good
		k.count = 1002
		for f, v := range k.get(t, e.challenge(e.c, "/admin/passkeys/options")) {
			in[f] = v
		}
	}))
	// 上面都没有影响正常登录
	e.app.limiter = newLoginLimiter()
	good.count = 6
	if code, d, _ := e.login(good); code != 200 {
		t.Fatalf("正常登录: %d %v", code, d)
	}
	// 反复失败会被限制
	bad := *good
	bad.signer = other.signer
	last := 0
	for i := 0; i < 7; i++ {
		last, _, _ = e.login(&bad)
	}
	if last != 429 {
		t.Errorf("反复失败应限制: %d", last)
	}
	e.app.limiter = newLoginLimiter()
	// 邮箱移出白名单
	cfg := *e.app.cfg()
	cfg.AllowedEmails = []string{"new@example.com"}
	e.app.SetConfig(&cfg)
	good.count = 50
	if code, _, _ := e.login(good); code != 401 {
		t.Errorf("移出白名单后不能登录: %d", code)
	}
}

func TestPasskeyAddNeedsLogin(t *testing.T) {
	e, _ := newPasskeyEnv(t)
	k := newSoftKey(t, "es256")
	anon := noRedirectClient()
	if code, _, _ := e.post(anon, "/admin/passkeys/options", nil); code != 401 {
		t.Errorf("没登录: %d", code)
	}
	csrf := e.csrf
	e.csrf = "x"
	if code, _, _ := e.post(e.c, "/admin/passkeys", k.create("x")); code != 403 {
		t.Errorf("CSRF: %d", code)
	}
	e.csrf = csrf
	// 登录用的挑战值不能拿来添加；没验证本人的不能添加
	if code, _, _ := e.post(e.c, "/admin/passkeys", k.create(e.challenge(anon, "/login/passkey/options"))); code != 400 {
		t.Errorf("挑战值用途不对: %d", code)
	}
	k.flags = 0x01
	if code, _ := e.add(k); code != 400 {
		t.Errorf("没验证本人: %d", code)
	}
	if l, _ := e.app.store.Passkeys(); len(l) != 0 {
		t.Fatal("不该有记录")
	}
	// 恢复备份不影响通行密钥
	k.flags = 0x05
	backup := t.TempDir() + "/b.db"
	e.app.store.BackupTo(backup)
	e.add(k)
	if _, err := restoreBackup(e.app.store, backup, e.app.dataDir, e.app.uploadDir); err != nil {
		t.Fatal(err)
	}
	if l, _ := e.app.store.Passkeys(); len(l) != 1 {
		t.Fatalf("恢复备份后通行密钥应保留: %d", len(l))
	}
}

func TestChallengeExpiry(t *testing.T) {
	app, _, _, _ := newTestApp(t)
	body := randomHex(16) + "." + itoaInt(int(time.Now().Add(-time.Second).Unix()))
	c := b64.EncodeToString([]byte(body + "." + app.mac("passkey|login|x|"+body)))
	if err := app.useChallenge("login|x", c); err != errPasskeyExpired {
		t.Errorf("过期的挑战值: %v", err)
	}
}

func FuzzPasskeyParse(f *testing.F) {
	k := &softKey{id: []byte("id"), cose: []byte{0xa1, 1, 2}, rp: "x"}
	f.Add(k.auth(true))
	f.Add([]byte{0xa1, 0x01, 0x9f})
	f.Add([]byte{0xbb, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, b []byte) {
		cborDecode(b, 0)
		parseCOSEKey(b)
		h := sha256.Sum256([]byte("x"))
		parseAuthData(append(append(h[:], 0x45, 0, 0, 0, 0), b...), "x", true)
	})
}
