package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSealPassword(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goblog.conf")
	conf := "# 注释保留\n[server]\nport = 8080\n\n[smtp]\nhost = smtp.example.com\n# 下面是密码\n  password = p@ss#word = 1\nfrom = a@b.com\n[login]\nallowed_emails = a@b.com\npassword_hint_not_a_key = x\n"
	conf = strings.Replace(conf, "password_hint_not_a_key = x\n", "", 1)
	if err := os.WriteFile(path, []byte(conf), 0o640); err != nil {
		t.Fatal(err)
	}

	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.SMTP.Password != "p@ss#word = 1" || !c.plainPassword {
		t.Fatalf("明文密码解析错误: %q", c.SMTP.Password)
	}
	sealed, err := c.SealPassword()
	if err != nil || !sealed {
		t.Fatalf("加密失败: %v", err)
	}

	data, _ := os.ReadFile(path)
	s := string(data)
	if strings.Contains(s, "p@ss#word") {
		t.Fatal("配置文件里仍有明文密码")
	}
	if !strings.Contains(s, "  password = enc:v1:") || !strings.Contains(s, "# 注释保留") || !strings.Contains(s, "# 下面是密码") ||
		!strings.Contains(s, "from = a@b.com\n[login]") {
		t.Fatalf("改写时破坏了配置文件其他内容:\n%s", s)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Errorf("改写后权限变了: %v", st.Mode().Perm())
	}
	if st, err := os.Stat(c.KeyFile()); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("密钥文件应为 600: %v", err)
	}

	// 再读一次：自动解密，不再重复加密
	c2, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c2.SMTP.Password != "p@ss#word = 1" {
		t.Errorf("解密结果不对: %q", c2.SMTP.Password)
	}
	if sealed, _ := c2.SealPassword(); sealed {
		t.Error("已加密的不应再次改写")
	}

	// 篡改密文
	tampered := strings.Replace(s, "enc:v1:", "enc:v1:AAAA", 1)
	os.WriteFile(path, []byte(tampered), 0o640)
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "明文") {
		t.Errorf("密文被改动应报错并提示改回明文: %v", err)
	}

	// 密钥文件丢失
	os.WriteFile(path, data, 0o640)
	os.Rename(c.KeyFile(), c.KeyFile()+".bak")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "找不到密钥文件") {
		t.Errorf("密钥丢失应给出明确提示: %v", err)
	}

	// 换一个密钥（例如复制到别的服务器）
	os.WriteFile(c.KeyFile(), []byte(strings.Repeat("ab", 32)+"\n"), 0o600)
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "解密失败") {
		t.Errorf("密钥不匹配应报错: %v", err)
	}
}

func TestEncryptDistinctNonce(t *testing.T) {
	k := make([]byte, 32)
	a, _ := encryptSecret(k, "same")
	b, _ := encryptSecret(k, "same")
	if a == b {
		t.Error("每次加密结果应不同（随机 nonce）")
	}
	if p, err := decryptSecret(k, a); err != nil || p != "same" {
		t.Error(p, err)
	}
}
