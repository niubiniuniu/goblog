package main

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ============================================================
// 通行密钥（passkey / WebAuthn）登录
//
// 登录后在“登录设备”页添加，以后用指纹、面容或锁屏密码就能登录，不用等邮件。
// 私钥只在用户自己的设备或密码管理器里，服务器只存公钥；浏览器保证通行密钥只能用在
// 添加它的那个域名上，所以钓鱼网站骗不走。邮箱验证码登录照常可用。
//
// 这里只实现用得到的部分：不校验设备厂商证明（attestation），要求验证本人（指纹 / 锁屏密码）。
// ============================================================

const (
	passkeyTimeout = 5 * time.Minute
	maxPasskeys    = 30 // 每个邮箱
)

var (
	errPasskey         = errors.New("通行密钥校验失败")
	errPasskeyUnknown  = errors.New("这个通行密钥已经被删除，请换一种方式登录")
	errPasskeyExpired  = errors.New("操作超时，请重试")
	errPasskeyExists   = errors.New("这个通行密钥已经添加过了")
	errPasskeyTooMany  = fmt.Errorf("最多添加 %d 个通行密钥，请先删除不用的", maxPasskeys)
	errPasskeyNotFound = errors.New("这个通行密钥不存在")
)

var b64 = base64.RawURLEncoding

// ---------- 存储 ----------

type Passkey struct {
	ID         int
	CredID     []byte
	Email      string
	UserHandle []byte
	RPID       string // 添加时的域名，只能在这个域名上使用
	PublicKey  []byte // COSE 格式
	SignCount  uint32
	Name       string
	Synced     bool   // 会通过 iCloud、Google 等同步到其他设备
	Transports string // 逗号分隔
	CreatedAt  time.Time
	LastUsed   time.Time // 从没用过为零值
}

const passkeyCols = `id, cred_id, email, user_handle, rp_id, public_key, sign_count, name, synced, transports, created_at, last_used`

func scanPasskey(sc interface{ Scan(...any) error }) (Passkey, error) {
	var p Passkey
	var created, used int64
	err := sc.Scan(&p.ID, &p.CredID, &p.Email, &p.UserHandle, &p.RPID, &p.PublicKey, &p.SignCount, &p.Name, &p.Synced, &p.Transports, &created, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errPasskeyNotFound
	}
	p.CreatedAt = time.Unix(created, 0)
	if used > 0 {
		p.LastUsed = time.Unix(used, 0)
	}
	return p, err
}

// Passkeys 返回所有通行密钥，先添加的在前。
func (s *Store) Passkeys() ([]Passkey, error) {
	rows, err := s.db.Query(`SELECT ` + passkeyCols + ` FROM passkeys ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Passkey
	for rows.Next() {
		p, err := scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) PasskeyByCred(credID []byte) (Passkey, error) {
	return scanPasskey(s.db.QueryRow(`SELECT `+passkeyCols+` FROM passkeys WHERE cred_id = ?`, credID))
}

func (s *Store) AddPasskey(p Passkey) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var total, same int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE email = ?`, p.Email).Scan(&total); err != nil {
		return err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE cred_id = ?`, p.CredID).Scan(&same); err != nil {
		return err
	}
	if same > 0 {
		return errPasskeyExists
	}
	if total >= maxPasskeys {
		return errPasskeyTooMany
	}
	_, err := s.db.Exec(`INSERT INTO passkeys (cred_id, email, user_handle, rp_id, public_key, sign_count, name, synced, transports, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, p.CredID, p.Email, p.UserHandle, p.RPID, p.PublicKey, p.SignCount, p.Name, p.Synced, p.Transports, time.Now().Unix())
	return err
}

// touchPasskey 登录成功后更新计数和最近使用时间。计数没有变大时返回 false：
// 会计数的安全密钥出现这种情况，说明它可能被复制过。
func (s *Store) touchPasskey(id int, count uint32, synced bool) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(`UPDATE passkeys SET sign_count = ?, synced = ?, last_used = ?
		WHERE id = ? AND (sign_count < ? OR (sign_count = 0 AND ? = 0))`, count, synced, time.Now().Unix(), id, count, count)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) RenamePasskey(id int, name string) error {
	return s.execPasskey(`UPDATE passkeys SET name = ? WHERE id = ?`, name, id)
}
func (s *Store) DeletePasskey(id int) error {
	return s.execPasskey(`DELETE FROM passkeys WHERE id = ?`, id)
}
func (s *Store) execPasskey(q string, args ...any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errPasskeyNotFound
	}
	return nil
}

// ---------- 随机挑战 ----------

// 挑战值自带有效期和签名，服务器不用保存发出去的（免得被人刷内存）；用过的记下来，不能重复用。
type usedChallenges struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func (u *usedChallenges) use(c string, until time.Time) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	now := time.Now()
	for k, t := range u.m {
		if now.After(t) {
			delete(u.m, k)
		}
	}
	if _, dup := u.m[c]; dup {
		return false
	}
	if u.m == nil {
		u.m = map[string]time.Time{}
	}
	u.m[c] = until
	return true
}

func (a *App) newChallenge(purpose string) (string, error) {
	body := randomHex(16) + "." + strconv.FormatInt(time.Now().Add(passkeyTimeout).Unix(), 10)
	sum := a.mac("passkey|" + purpose + "|" + body)
	if sum == "" {
		return "", errors.New("读取会话密钥失败")
	}
	return b64.EncodeToString([]byte(body + "." + sum)), nil
}

func (a *App) useChallenge(purpose, challenge string) error {
	raw, err := b64.DecodeString(challenge)
	if err != nil {
		return errPasskey
	}
	i := strings.LastIndexByte(string(raw), '.')
	if i < 0 {
		return errPasskey
	}
	body, sum := string(raw[:i]), raw[i+1:]
	want := a.mac("passkey|" + purpose + "|" + body)
	if want == "" || !hmac.Equal(sum, []byte(want)) {
		return errPasskey
	}
	_, exp, _ := strings.Cut(body, ".")
	sec, err := strconv.ParseInt(exp, 10, 64)
	if err != nil {
		return errPasskey
	}
	until := time.Unix(sec, 0)
	if time.Now().After(until) || !a.challenges.use(body, until) {
		return errPasskeyExpired
	}
	return nil
}

// ---------- 校验 ----------

// passkeyRP 返回通行密钥绑定的域名；用 IP 访问时浏览器不支持，返回空。
// 反向代理没有把域名传过来时，用站点设置里的网址。
func (a *App) passkeyRP(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if isIPHost(host) {
		host = ""
		if u, err := url.Parse(a.store.Settings().BaseURL); err == nil {
			host = u.Hostname()
		}
	}
	if isIPHost(host) {
		return ""
	}
	return strings.ToLower(host)
}

func isIPHost(h string) bool {
	_, err := netip.ParseAddr(strings.Trim(h, "[]"))
	return err == nil
}

// checkClientData 核对浏览器给出的操作类型、网站来源，返回其中的挑战值。
func checkClientData(raw []byte, typ, rpID string) (challenge string, err error) {
	var c struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return "", errPasskey
	}
	o, err := url.Parse(c.Origin)
	if err != nil || c.Type != typ || c.CrossOrigin || !strings.EqualFold(o.Hostname(), rpID) ||
		!(o.Scheme == "https" || o.Scheme == "http" && rpID == "localhost") {
		return "", fmt.Errorf("%w：来源 %q 和网站域名 %q 对不上", errPasskey, clip(c.Origin, 100), rpID)
	}
	return c.Challenge, nil
}

type authData struct {
	synced    bool
	signCount uint32
	aaguid    []byte
	credID    []byte
	publicKey []byte
}

// parseAuthData 解析验证器数据，并要求：域名一致、本人在场、已经验证过指纹或锁屏密码。
func parseAuthData(b []byte, rpID string, wantCred bool) (d authData, err error) {
	if len(b) < 37 {
		return d, errPasskey
	}
	want := sha256.Sum256([]byte(rpID))
	flags := b[32]
	if !bytes.Equal(b[:32], want[:]) {
		return d, fmt.Errorf("%w：域名不一致", errPasskey)
	}
	if flags&0x01 == 0 || flags&0x04 == 0 {
		return d, errors.New("需要用指纹、面容或锁屏密码验证本人。安全密钥请先设置 PIN 码")
	}
	d.synced = flags&0x10 != 0
	d.signCount = binary.BigEndian.Uint32(b[33:37])
	if !wantCred {
		return d, nil
	}
	b = b[37:]
	if flags&0x40 == 0 || len(b) < 18 {
		return d, errPasskey
	}
	n := int(binary.BigEndian.Uint16(b[16:18]))
	if n == 0 || n > 1023 || len(b) < 18+n {
		return d, errPasskey
	}
	d.aaguid, d.credID = b[:16], b[18:18+n]
	b = b[18+n:]
	_, rest, err := cborDecode(b, 0)
	if err != nil {
		return d, errPasskey
	}
	d.publicKey = b[:len(b)-len(rest)]
	return d, nil
}

// passkeyAlgs 支持的签名算法：ES256（绝大多数设备）、EdDSA、RS256（部分 Windows Hello）。
var passkeyAlgs = []int64{-7, -8, -257}

func parseCOSEKey(b []byte) (crypto.PublicKey, error) {
	bad := errors.New("不支持这种通行密钥的签名算法")
	v, rest, err := cborDecode(b, 0)
	m, ok := v.(map[any]any)
	if err != nil || !ok || len(rest) > 0 {
		return nil, bad
	}
	num := func(k int64) int64 { n, _ := m[k].(int64); return n }
	raw := func(k int64) []byte { x, _ := m[k].([]byte); return x }
	switch kty, alg := num(1), num(3); {
	case kty == 2 && alg == -7 && num(-1) == 1: // P-256
		x, y := raw(-2), raw(-3)
		if len(x) != 32 || len(y) != 32 {
			return nil, bad
		}
		return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
	case kty == 1 && alg == -8 && num(-1) == 6: // Ed25519
		if x := raw(-2); len(x) == ed25519.PublicKeySize {
			return ed25519.PublicKey(x), nil
		}
	case kty == 3 && alg == -257:
		n, e := new(big.Int).SetBytes(raw(-1)), new(big.Int).SetBytes(raw(-2))
		if n.BitLen() >= 2048 && n.BitLen() <= 8192 && e.IsInt64() && e.Int64() >= 3 && e.Int64() <= 1<<31-1 {
			return &rsa.PublicKey{N: n, E: int(e.Int64())}, nil
		}
	}
	return nil, bad
}

func verifyPasskeySig(key crypto.PublicKey, msg, sig []byte) bool {
	h := sha256.Sum256(msg)
	switch k := key.(type) {
	case *ecdsa.PublicKey:
		return ecdsa.VerifyASN1(k, h[:], sig)
	case ed25519.PublicKey:
		return ed25519.Verify(k, msg, sig)
	case *rsa.PublicKey:
		return rsa.VerifyPKCS1v15(k, crypto.SHA256, h[:], sig) == nil
	}
	return false
}

// cborDecode 解出一个 CBOR 值，返回剩下的字节。只支持 WebAuthn 会用到的类型。
func cborDecode(b []byte, depth int) (v any, rest []byte, err error) {
	bad := errors.New("CBOR 格式不对")
	if len(b) == 0 || depth > 8 {
		return nil, nil, bad
	}
	major, info := b[0]>>5, b[0]&31
	b = b[1:]
	var n uint64
	switch {
	case info < 24:
		n = uint64(info)
	case info <= 27:
		size := 1 << (info - 24)
		if len(b) < size {
			return nil, nil, bad
		}
		for _, x := range b[:size] {
			n = n<<8 | uint64(x)
		}
		b = b[size:]
	default:
		return nil, nil, bad
	}
	if n > 1<<62 {
		return nil, nil, bad
	}
	switch major {
	case 0:
		return int64(n), b, nil
	case 1:
		return -1 - int64(n), b, nil
	case 2, 3:
		if n > uint64(len(b)) {
			return nil, nil, bad
		}
		if major == 2 {
			return b[:n:n], b[n:], nil
		}
		return string(b[:n]), b[n:], nil
	case 4:
		if n > uint64(len(b)) {
			return nil, nil, bad
		}
		var list []any
		for ; n > 0; n-- {
			if v, b, err = cborDecode(b, depth+1); err != nil {
				return nil, nil, err
			}
			list = append(list, v)
		}
		return list, b, nil
	case 5:
		if n > uint64(len(b)) {
			return nil, nil, bad
		}
		m := map[any]any{}
		for ; n > 0; n-- {
			var k any
			if k, b, err = cborDecode(b, depth+1); err != nil {
				return nil, nil, err
			}
			if v, b, err = cborDecode(b, depth+1); err != nil {
				return nil, nil, err
			}
			switch k.(type) {
			case int64, string:
			default:
				return nil, nil, bad
			}
			if _, dup := m[k]; dup {
				return nil, nil, bad
			}
			m[k] = v
		}
		return m, b, nil
	case 7:
		switch info {
		case 20, 21:
			return info == 21, b, nil
		case 22, 23:
			return nil, b, nil
		}
	}
	return nil, nil, bad
}

// ---------- 名称 ----------

// 常见的通行密钥保存位置。多数浏览器会给出这个编号，拿不到就用浏览器和系统的名字。
var passkeyProviders = map[string]string{
	"fbfc3007154e4ecc8c0b6e020557d7bd": "iCloud 钥匙串",
	"dd4ec289e01d41c9bb8970fa845d4bf2": "iCloud 钥匙串",
	"ea9b8d664d011d213ce4b6b48cb575d4": "Google 密码管理工具",
	"adce000235bcc60a648b0b25f1f05503": "Chrome（Mac）",
	"08987058cadc4b81b6e130de50dcbe96": "Windows Hello",
	"9ddd1817af5a4672a2b93e3dd95000a9": "Windows Hello",
	"6028b017b1d44c02b4b3afcdafc96bb2": "Windows Hello",
	"bada5566a7aa401fbd9645619a55120d": "1Password",
	"d548826e79b4db40a3d811116f7e8349": "Bitwarden",
}

func passkeyName(aaguid []byte, ua string) string {
	if n := passkeyProviders[hex.EncodeToString(aaguid)]; n != "" {
		return n
	}
	b, sys := deviceName(ua)
	return b + "（" + sys + "）"
}

func cleanPasskeyName(s string) string {
	return clipRunes(strings.Join(strings.Fields(s), " "), 40)
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ---------- 接口 ----------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

const passkeyNeedsDomain = "通行密钥需要通过 https 的域名访问网站，用 IP 地址访问时不能使用。"

// hasPasskeys 这个域名下有没有能用的通行密钥（决定登录页显不显示按钮）。
func (a *App) hasPasskeys(r *http.Request) bool {
	rp := a.passkeyRP(r)
	list, err := a.store.Passkeys()
	if err != nil || rp == "" {
		return false
	}
	for _, p := range list {
		if p.RPID == rp && a.cfg().EmailAllowed(p.Email) {
			return true
		}
	}
	return false
}

// POST /admin/passkeys/options 准备添加
func (a *App) handlePasskeyNew(w http.ResponseWriter, r *http.Request) {
	sess, _ := a.session(r)
	rp := a.passkeyRP(r)
	if rp == "" {
		jsonError(w, http.StatusBadRequest, passkeyNeedsDomain)
		return
	}
	list, err := a.store.Passkeys()
	if err != nil {
		log.Printf("读取通行密钥失败: %v", err)
		jsonError(w, http.StatusInternalServerError, "读取失败，请稍后再试。")
		return
	}
	challenge, err := a.newChallenge("add|" + sess.ID + "|" + rp)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "服务器出错了，请稍后再试。")
		return
	}
	exclude := []any{} // 已经添加过的设备，浏览器会直接提示
	for _, p := range list {
		if p.Email == sess.Email && p.RPID == rp {
			c := map[string]any{"type": "public-key", "id": b64.EncodeToString(p.CredID)}
			if p.Transports != "" {
				c["transports"] = strings.Split(p.Transports, ",")
			}
			exclude = append(exclude, c)
		}
	}
	algs := []any{}
	for _, n := range passkeyAlgs {
		algs = append(algs, map[string]any{"type": "public-key", "alg": n})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"challenge":              challenge,
		"rp":                     map[string]string{"id": rp, "name": a.store.Settings().Title},
		"user":                   map[string]string{"id": b64.EncodeToString(passkeyUser(sess.Email)), "name": sess.Email, "displayName": sess.Email},
		"pubKeyCredParams":       algs,
		"excludeCredentials":     exclude,
		"authenticatorSelection": map[string]any{"residentKey": "required", "requireResidentKey": true, "userVerification": "required"},
		"attestation":            "none",
		"timeout":                passkeyTimeout.Milliseconds(),
	})
}

// passkeyUser 是同一个邮箱固定不变的标识，换设备、换服务器都一样。
func passkeyUser(email string) []byte {
	h := sha256.Sum256([]byte("goblog-passkey-user\x00" + email))
	return h[:]
}

type passkeyResponse struct {
	ID          string   `json:"id"`
	ClientData  string   `json:"clientDataJSON"`
	AuthData    string   `json:"authenticatorData"`
	Signature   string   `json:"signature"`
	UserHandle  string   `json:"userHandle"`
	Attestation string   `json:"attestationObject"`
	Transports  []string `json:"transports"`
	Temp        bool     `json:"temp"`
	Next        string   `json:"next"`
}

// decodeB64 一次解开多个字段。
func decodeB64(in ...string) ([][]byte, error) {
	out := make([][]byte, len(in))
	for i, s := range in {
		b, err := b64.DecodeString(strings.TrimRight(s, "="))
		if err != nil {
			return nil, errPasskey
		}
		out[i] = b
	}
	return out, nil
}

var passkeyTransports = map[string]bool{"usb": true, "nfc": true, "ble": true, "smart-card": true, "hybrid": true, "internal": true}

func (a *App) registerPasskey(r *http.Request, sess *Session, in passkeyResponse) (Passkey, error) {
	var none Passkey
	rp := a.passkeyRP(r)
	f, err := decodeB64(in.ClientData, in.Attestation)
	if err != nil {
		return none, err
	}
	challenge, err := checkClientData(f[0], "webauthn.create", rp)
	if err != nil {
		return none, err
	}
	if err := a.useChallenge("add|"+sess.ID+"|"+rp, challenge); err != nil {
		return none, err
	}
	v, _, err := cborDecode(f[1], 0)
	obj, ok := v.(map[any]any)
	if err != nil || !ok {
		return none, errPasskey
	}
	raw, _ := obj["authData"].([]byte)
	d, err := parseAuthData(raw, rp, true)
	if err != nil {
		return none, err
	}
	if _, err := parseCOSEKey(d.publicKey); err != nil {
		return none, err
	}
	var tr []string
	for _, t := range in.Transports {
		if passkeyTransports[t] && len(tr) < 6 {
			tr = append(tr, t)
		}
	}
	p := Passkey{CredID: d.credID, Email: sess.Email, UserHandle: passkeyUser(sess.Email), RPID: rp, PublicKey: d.publicKey,
		SignCount: d.signCount, Name: passkeyName(d.aaguid, r.UserAgent()), Synced: d.synced, Transports: strings.Join(tr, ",")}
	return p, a.store.AddPasskey(p)
}

// POST /admin/passkeys 保存新添加的通行密钥
func (a *App) handlePasskeyAdd(w http.ResponseWriter, r *http.Request) {
	sess, _ := a.session(r)
	var in passkeyResponse
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "请求格式不对")
		return
	}
	p, err := a.registerPasskey(r, sess, in)
	if err != nil {
		log.Printf("添加通行密钥失败（%s）: %v", sess.Email, err)
		jsonError(w, http.StatusBadRequest, "添加失败："+err.Error())
		return
	}
	ip := a.clientIP(r)
	log.Printf("添加了通行密钥: %s（%s，IP %s）", sess.Email, p.Name, ip)
	a.passkeyMail(sess.Email, p, ip)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": p.Name})
}

// passkeyMail 有新的通行密钥时发邮件告知：万一不是本人加的，能马上发现。
func (a *App) passkeyMail(email string, p Passkey, ip string) {
	cfg := *a.cfg()
	if cfg.Validate() != nil {
		return
	}
	site := a.store.Settings().Title
	if cfg.SMTP.FromName == "" {
		cfg.SMTP.FromName = site
	}
	body := fmt.Sprintf("你好！\n\n「%s」的后台刚刚添加了一个通行密钥，以后可以用它直接登录：\n\n    %s（用于 %s）\n\n"+
		"时间：%s\nIP：%s\n\n如果不是你本人操作，请马上登录后台，在“登录设备”页删除这个通行密钥，并退出其他所有设备。\n",
		site, p.Name, p.RPID, time.Now().Format("2006-01-02 15:04:05"), ip)
	a.background(func() {
		if err := a.sendMail(&cfg, email, "【"+site+"】添加了新的通行密钥", body); err != nil {
			log.Printf("发送通行密钥通知到 %s 失败: %v", email, err)
		}
	})
}

// POST /login/passkey/options 准备登录
func (a *App) handlePasskeyLoginOptions(w http.ResponseWriter, r *http.Request) {
	rp := a.passkeyRP(r)
	if rp == "" {
		jsonError(w, http.StatusBadRequest, passkeyNeedsDomain)
		return
	}
	challenge, err := a.newChallenge("login|" + rp)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "服务器出错了，请稍后再试。")
		return
	}
	// 不列出有哪些通行密钥（会暴露信息），由浏览器让用户自己选
	writeJSON(w, http.StatusOK, map[string]any{"challenge": challenge, "rpId": rp,
		"userVerification": "required", "timeout": passkeyTimeout.Milliseconds()})
}

func (a *App) verifyPasskey(r *http.Request, in passkeyResponse) (Passkey, error) {
	var none Passkey
	rp := a.passkeyRP(r)
	f, err := decodeB64(in.ID, in.ClientData, in.AuthData, in.Signature, in.UserHandle)
	if err != nil {
		return none, err
	}
	credID, clientData, auth, sig, user := f[0], f[1], f[2], f[3], f[4]
	challenge, err := checkClientData(clientData, "webauthn.get", rp)
	if err != nil {
		return none, err
	}
	p, err := a.store.PasskeyByCred(credID)
	if errors.Is(err, errPasskeyNotFound) {
		return none, errPasskeyUnknown
	} else if err != nil {
		return none, err
	}
	if p.RPID != rp || len(user) > 0 && !bytes.Equal(user, p.UserHandle) {
		return none, errPasskey
	}
	d, err := parseAuthData(auth, rp, false)
	if err != nil {
		return none, err
	}
	key, err := parseCOSEKey(p.PublicKey)
	if err != nil {
		return none, err
	}
	hash := sha256.Sum256(clientData)
	if !verifyPasskeySig(key, append(bytes.Clone(auth), hash[:]...), sig) {
		return none, fmt.Errorf("%w：签名不对", errPasskey)
	}
	if err := a.useChallenge("login|"+rp, challenge); err != nil {
		return none, err
	}
	if !a.cfg().EmailAllowed(p.Email) {
		return none, errors.New("这个通行密钥对应的邮箱不在白名单里")
	}
	ok, err := a.store.touchPasskey(p.ID, d.signCount, d.synced)
	if err != nil {
		return none, err
	}
	if !ok {
		return none, fmt.Errorf("%w：使用次数异常，这个安全密钥可能被复制过", errPasskey)
	}
	return p, nil
}

// POST /login/passkey 用通行密钥登录
func (a *App) handlePasskeyLogin(w http.ResponseWriter, r *http.Request) {
	ip := a.clientIP(r)
	source := ipBucket(ip)
	if blocked, wait := a.limiter.blocked(source); blocked {
		jsonError(w, http.StatusTooManyRequests, fmt.Sprintf("失败次数过多，请 %d 分钟后再试。", int(wait.Minutes())+1))
		return
	}
	var in passkeyResponse
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "请求格式不对")
		return
	}
	p, err := a.verifyPasskey(r, in)
	if err != nil {
		log.Printf("通行密钥登录失败（IP %s）: %v", ip, err)
		if errors.Is(err, errPasskeyUnknown) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error(), "unknown": true})
			return
		}
		if !errors.Is(err, errPasskeyExpired) {
			a.limiter.fail(source)
		}
		msg := "通行密钥校验失败，请重试或用邮箱验证码登录。"
		if errors.Is(err, errPasskeyExpired) {
			msg = err.Error()
		}
		jsonError(w, http.StatusUnauthorized, msg)
		return
	}
	a.limiter.reset(source)
	if err := a.setSession(w, r, p.Email, !in.Temp); err != nil {
		log.Printf("新建登录会话失败: %v", err)
		jsonError(w, http.StatusInternalServerError, "服务器出错了，请稍后再试。")
		return
	}
	kind := "保持登录"
	if in.Temp {
		kind = "临时登录"
	}
	log.Printf("登录成功: %s（通行密钥“%s”，%s，IP %s）", p.Email, p.Name, kind, ip)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "next": safeNext(in.Next)})
}

func (a *App) handlePasskeyRename(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	name := cleanPasskeyName(r.FormValue("name"))
	if name == "" {
		a.errorPage(w, r, http.StatusBadRequest, "名称不能为空。")
		return
	}
	a.passkeyDone(w, r, a.store.RenamePasskey(id, name), "passkey_renamed")
}

func (a *App) handlePasskeyDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	err := a.store.DeletePasskey(id)
	if err == nil {
		log.Printf("删除了通行密钥 #%d（IP %s）", id, a.clientIP(r))
	}
	a.passkeyDone(w, r, err, "passkey_deleted")
}

func (a *App) passkeyDone(w http.ResponseWriter, r *http.Request, err error, ok string) {
	if err != nil && !errors.Is(err, errPasskeyNotFound) {
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/devices?ok="+ok+"#passkeys", http.StatusSeeOther)
}
