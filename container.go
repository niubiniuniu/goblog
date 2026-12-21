package main

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // 时区数据打进程序里：精简的容器镜像里没有 /usr/share/zoneinfo 也能用 timezone 配置
)

// ============================================================
// 容器运行（Podman / Docker）
//
// 第一次启动、数据目录里还没有 goblog.conf 时，用环境变量生成配置文件：
//
//	GOBLOG_ADMIN_EMAILS   能登录后台的邮箱（白名单），多个用逗号分隔   [login] allowed_emails
//	GOBLOG_SMTP_HOST      发信服务器                                     [smtp] host
//	GOBLOG_SMTP_PORT      发信端口，默认 587                             [smtp] port
//	GOBLOG_SMTP_USERNAME  SMTP 账号                                      [smtp] username
//	GOBLOG_SMTP_PASSWORD  SMTP 密码 / 授权码（写进配置文件后立即加密）    [smtp] password
//	GOBLOG_SMTP_FROM      发信邮箱，默认同账号                           [smtp] from
//	GOBLOG_SMTP_FROM_NAME 发件人名称                                     [smtp] from_name
//	GOBLOG_HOST / GOBLOG_PORT    监听地址和端口                          [server] host / port
//	GOBLOG_DATA_DIR       数据目录（镜像里默认 /data）                   [server] data_dir
//	GOBLOG_TRUST_PROXY    auto / false / true                            [server] trust_proxy
//	GOBLOG_TIMEZONE       时区，也认 TZ                                  [server] timezone
//
// 之后以配置文件为准（改环境变量不会再覆盖它），要改就直接编辑挂载目录里的 goblog.conf。
// ============================================================

type envSeed struct {
	env, section, key string
}

var configEnvSeeds = []envSeed{
	{"GOBLOG_HOST", "server", "host"},
	{"GOBLOG_PORT", "server", "port"},
	{"GOBLOG_DATA_DIR", "server", "data_dir"},
	{"GOBLOG_TRUST_PROXY", "server", "trust_proxy"},
	{"GOBLOG_TIMEZONE", "server", "timezone"},
	{"GOBLOG_MAX_UPLOAD_MB", "server", "max_upload_mb"},
	{"GOBLOG_SMTP_HOST", "smtp", "host"},
	{"GOBLOG_SMTP_PORT", "smtp", "port"},
	{"GOBLOG_SMTP_USERNAME", "smtp", "username"},
	{"GOBLOG_SMTP_USER", "smtp", "username"},
	{"GOBLOG_SMTP_PASSWORD", "smtp", "password"},
	{"GOBLOG_SMTP_FROM", "smtp", "from"},
	{"GOBLOG_SMTP_FROM_NAME", "smtp", "from_name"},
	{"GOBLOG_ADMIN_EMAILS", "login", "allowed_emails"},
	{"GOBLOG_ALLOWED_EMAILS", "login", "allowed_emails"},
}

// seedConfigFromEnv 把环境变量写进刚生成的配置模板。返回写入了几项，以及发信和白名单是否都已经填好（可以直接启动）。
func seedConfigFromEnv(path string) (int, bool, error) {
	vals := map[[2]string]string{}
	for _, s := range configEnvSeeds {
		v := strings.TrimSpace(os.Getenv(s.env))
		if s.env == "GOBLOG_SMTP_PASSWORD" {
			v = os.Getenv(s.env) // 密码前后的空格也可能是密码的一部分
		}
		if v == "" || strings.ContainsAny(v, "\r\n") {
			continue
		}
		vals[[2]string{s.section, s.key}] = v
	}
	if _, ok := vals[[2]string{"server", "timezone"}]; !ok {
		if tz := strings.TrimSpace(os.Getenv("TZ")); tz != "" && !strings.HasPrefix(tz, ":") {
			if _, err := time.LoadLocation(tz); err == nil {
				vals[[2]string{"server", "timezone"}] = tz
			}
		}
	}
	// 发信邮箱默认和账号相同
	if u, ok := vals[[2]string{"smtp", "username"}]; ok {
		if _, has := vals[[2]string{"smtp", "from"}]; !has && strings.Contains(u, "@") {
			vals[[2]string{"smtp", "from"}] = u
		}
	}
	for k, v := range vals {
		if err := rewriteConfigValue(path, k[0], k[1], v); err != nil {
			return 0, false, fmt.Errorf("写入 [%s] %s 失败: %w", k[0], k[1], err)
		}
	}
	_, host := vals[[2]string{"smtp", "host"}]
	_, pass := vals[[2]string{"smtp", "password"}]
	_, admins := vals[[2]string{"login", "allowed_emails"}]
	return len(vals), host && pass && admins, nil
}

// cmdHealthcheck 给容器的健康检查用：访问本机的 /healthz，正常返回 0。
func cmdHealthcheck(cfg *Config) error {
	c := &http.Client{Timeout: 4 * time.Second}
	resp, err := c.Get("http://" + cfg.LocalAddr() + "/healthz")
	if err != nil {
		return fmt.Errorf("连不上 %s: %w", cfg.LocalAddr(), err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("健康检查返回 %s", strconv.Itoa(resp.StatusCode))
	}
	return nil
}
