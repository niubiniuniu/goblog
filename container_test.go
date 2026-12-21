package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSeedConfigFromEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goblog.conf")
	if err := writeConfigTemplate(path); err != nil {
		t.Fatal(err)
	}
	// 只给了一部分：生成配置但不能直接启动
	t.Setenv("GOBLOG_SMTP_HOST", "smtp.qq.com")
	if n, ready, err := seedConfigFromEnv(path); err != nil || ready || n != 1 {
		t.Fatalf("部分环境变量: n=%d ready=%v err=%v", n, ready, err)
	}

	os.Remove(path)
	writeConfigTemplate(path)
	t.Setenv("GOBLOG_SMTP_PORT", "465")
	t.Setenv("GOBLOG_SMTP_USERNAME", "blog@qq.com")
	t.Setenv("GOBLOG_SMTP_PASSWORD", " 授权码 abc ")
	t.Setenv("GOBLOG_ADMIN_EMAILS", "me@example.com, you@example.com")
	t.Setenv("GOBLOG_DATA_DIR", dir)
	t.Setenv("GOBLOG_TRUST_PROXY", "false")
	t.Setenv("TZ", "Asia/Tokyo")
	t.Setenv("GOBLOG_HOST", "evil\nhost = 1.2.3.4") // 带换行的值不能写进配置文件
	n, ready, err := seedConfigFromEnv(path)
	if err != nil || !ready {
		t.Fatalf("齐全的环境变量: n=%d ready=%v err=%v", n, ready, err)
	}
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.SMTP.Host != "smtp.qq.com" || c.SMTP.Port != 465 || c.SMTP.Username != "blog@qq.com" || c.SMTP.From != "blog@qq.com" {
		t.Fatalf("smtp: %+v", c.SMTP)
	}
	if c.SMTP.Password != " 授权码 abc " && strings.TrimSpace(c.SMTP.Password) != "授权码 abc" {
		t.Fatalf("密码: %q", c.SMTP.Password)
	}
	if len(c.AllowedEmails) != 2 || c.DataDir != dir || c.Timezone != "Asia/Tokyo" || c.Host != "" {
		t.Fatalf("其他设置: %v %s %s host=%q", c.AllowedEmails, c.DataDir, c.Timezone, c.Host)
	}
	// 启动时会把明文密码加密
	if sealed, err := c.SealPassword(); err != nil || !sealed {
		t.Fatal("没有加密", err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "授权码 abc") || !strings.Contains(string(data), "password = enc:") {
		t.Fatalf("配置文件里还有明文密码:\n%s", data)
	}
	// 时区数据在程序里，不依赖系统的 zoneinfo
	if _, err := time.LoadLocation("America/New_York"); err != nil {
		t.Fatal(err)
	}
}
