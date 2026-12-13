package main

// SMTP 密码加密保存：
//   - 首次运行时在数据目录生成随机密钥 secret.key（权限 600）
//   - 用 AES-256-GCM 把配置文件里的明文密码加密，原地改写成 password = enc:v1:...
//   - 程序读取配置时自动解密
// 作用：配置文件被复制、截图、误传到 GitHub 时不会泄露密码（密钥在另一个文件里）。
// 注意：能读取服务器上 secret.key 的人仍然可以解密，所以 secret.key 不要外传。

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	encPrefix   = "enc:v1:"
	keyFileName = "secret.key"
	secretAAD   = "goblog-smtp-password"
)

func (c *Config) KeyFile() string { return filepath.Join(c.DataDir, keyFileName) }

// loadKey 读取密钥；create 为 true 且文件不存在时生成新密钥。
func loadKey(path string, create bool) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		k, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(k) != 32 {
			return nil, fmt.Errorf("密钥文件 %s 已损坏", path)
		}
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) || !create {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return loadKey(path, false) // 并发创建时以先写入的为准
	}
	if err != nil {
		return nil, err
	}
	if _, err := f.WriteString(hex.EncodeToString(k) + "\n"); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	return k, f.Close()
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func encryptSecret(key []byte, plain string) (string, error) {
	g, err := newGCM(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := g.Seal(nonce, nonce, []byte(plain), []byte(secretAAD))
	return encPrefix + base64.RawStdEncoding.EncodeToString(ct), nil
}

func decryptSecret(key []byte, s string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(s, encPrefix))
	if err != nil {
		return "", errors.New("加密内容格式错误")
	}
	g, err := newGCM(key)
	if err != nil {
		return "", err
	}
	if len(raw) < g.NonceSize()+g.Overhead() {
		return "", errors.New("加密内容格式错误")
	}
	plain, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], []byte(secretAAD))
	if err != nil {
		return "", errors.New("解密失败（密钥文件和配置文件不是同一套？）")
	}
	return string(plain), nil
}

// decryptPassword 在 LoadConfig 中调用：把 enc:v1: 开头的密码解密到内存中。
func (c *Config) decryptPassword(raw string) error {
	if !strings.HasPrefix(raw, encPrefix) {
		c.SMTP.Password = raw
		c.plainPassword = raw != ""
		return nil
	}
	key, err := loadKey(c.KeyFile(), false)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("配置文件里的 SMTP 密码是加密保存的，但找不到密钥文件 %s。\n"+
			"如果换过服务器或数据目录，请把 password 改回明文密码，程序启动时会重新加密", c.KeyFile())
	}
	if err != nil {
		return fmt.Errorf("读取密钥文件失败: %w", err)
	}
	if c.SMTP.Password, err = decryptSecret(key, raw); err != nil {
		return fmt.Errorf("SMTP 密码%v。请把 password 改回明文密码，程序会重新加密", err)
	}
	return nil
}

// SealPassword 如果配置文件里的 SMTP 密码还是明文，就加密并改写配置文件。返回是否做了改写。
func (c *Config) SealPassword() (bool, error) {
	if !c.plainPassword {
		return false, nil
	}
	key, err := loadKey(c.KeyFile(), true)
	if err != nil {
		return false, fmt.Errorf("生成密钥文件失败: %w", err)
	}
	enc, err := encryptSecret(key, c.SMTP.Password)
	if err != nil {
		return false, err
	}
	if err := rewriteConfigValue(c.Path, "smtp", "password", enc); err != nil {
		return false, err
	}
	c.plainPassword = false
	return true, nil
}

// MigrateSessionDays 把旧版本默认的 session_days = 30 改写成 7（只在没改过默认值时）。返回是否改写了。
func (c *Config) MigrateSessionDays() (bool, error) {
	if !c.oldSessionDays {
		return false, nil
	}
	if err := rewriteConfigValue(c.Path, "login", "session_days", "7"); err != nil {
		return false, err
	}
	c.oldSessionDays = false
	return true, nil
}

// rewriteConfigValue 只替换配置文件中某一项的值，保留其余所有内容（注释、空行、顺序）。
// 写入临时文件后原子替换，并保持原文件的权限和所有者。
func rewriteConfigValue(path, section, key, value string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	nl := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		nl = "\r\n"
	}
	var out []string
	cur, found := "", false
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]"):
			cur = strings.ToLower(strings.TrimSpace(t[1 : len(t)-1]))
		case !found && cur == section && t != "" && t[0] != '#' && t[0] != ';':
			if k, _, ok := strings.Cut(t, "="); ok && strings.EqualFold(strings.TrimSpace(k), key) {
				indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
				line = indent + key + " = " + value
				found = true
			}
		}
		out = append(out, line)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("配置文件中没有找到 [%s] %s", section, key)
	}
	content := strings.Join(out, nl)
	if bytes.HasSuffix(data, []byte("\n")) {
		content += nl
	}

	tmp := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".tmp")
	if err := os.WriteFile(tmp, []byte(content), st.Mode().Perm()); err != nil {
		return fmt.Errorf("改写配置文件失败: %w", err)
	}
	_ = os.Chmod(tmp, st.Mode().Perm())
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
		_ = os.Chown(tmp, int(sys.Uid), int(sys.Gid))
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("改写配置文件失败: %w", err)
	}
	return nil
}
