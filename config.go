package main

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// SMTPConfig 是发信服务器配置。
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	FromName string
}

// Config 是配置文件 goblog.conf 的内容。
type Config struct {
	Path string // 配置文件的绝对路径

	Host       string
	Port       int
	DataDir    string
	LogFile    string
	PidFile    string
	User       string
	TrustProxy string // 信任哪些反向代理转发的访客 IP：local / auto / all
	Timezone   string
	// 单个上传文件的大小上限（MB）
	MaxUploadMB int
	TrashDays   int // 回收站保留天数，0 表示不自动清除

	SMTP SMTPConfig

	AllowedEmails []string
	CodeTTL       time.Duration
	SessionDays   int

	plainPassword  bool // 配置文件里的 SMTP 密码还是明文（需要加密）
	oldSessionDays bool // 还是旧版本默认的 session_days = 30（改成 7 天）
}

const defaultConfigName = "goblog.conf"

const configTemplate = `# ============================================================
# GoBlog 配置文件
# 格式：键 = 值；以 # 开头的行是注释（值的后面不能写注释）
# 修改后执行  ./goblog restart  生效
# （只改了 [smtp] 或 [login] 的话，也可以用 ./goblog reload，不中断服务）
# ============================================================

[server]
# 网站监听的 HTTP 端口
port = 8080
# 监听地址：留空表示所有网卡；只允许本机访问（放在 Nginx/Caddy 后面）填 127.0.0.1
host =
# 数据目录：数据库、上传的图片、日志、PID 文件都放在这里（相对路径以本配置文件所在目录为准）
data_dir = ./data
# 日志文件和 PID 文件（留空则放在数据目录里）
log_file =
pid_file =
# 以 root 启动时，切换到这个系统用户运行（更安全）；留空则不切换
user =
# 识别反向代理（Caddy、Nginx 等）转发来的访客真实 IP：
#   auto  = 信任本机和内网（Docker 等）的反向代理（推荐）
#   false = 只信任本机（127.0.0.1）的反向代理
#   true  = 信任所有来源（只在确定访客无法直连本程序端口时使用）
trust_proxy = auto
# 时区
timezone = Asia/Shanghai
# 上传附件的大小上限（MB）。放在 Nginx 后面时，Nginx 的 client_max_body_size 也要相应调大
max_upload_mb = 100
# 删除的文章和附件在回收站保留的天数，过期自动彻底删除；0 表示一直保留
trash_days = 30

[smtp]
# 发信服务器地址和端口（587 = STARTTLS 加密，465 = SSL 加密）
host = smtp.example.com
port = 587
# 登录 SMTP 的账号和密码（很多邮箱要用“授权码”而不是登录密码）
# 密码直接填明文即可：程序第一次运行时会自动把它加密，改写成 enc:v1: 开头的密文。
# 以后要换密码，把整行改回明文再运行一次就会重新加密。
username = blog@example.com
password =
# 发信邮箱（一般和 username 相同）
from = blog@example.com
# 发件人显示名称（留空则使用站点标题）
from_name =

[login]
# 白名单：只有这些邮箱能收到验证码并登录后台，多个用英文逗号分隔
allowed_emails = you@example.com
# 验证码有效期（分钟）
code_ttl_minutes = 10
# 登录后保持多少天。期间只要访问过网站就自动续期，连续这么多天不访问才需要重新登录
session_days = 7
`

func defaultConfig() *Config {
	return &Config{
		Port:        8080,
		DataDir:     "./data",
		Timezone:    "Asia/Shanghai",
		TrustProxy:  "auto",
		MaxUploadMB: 100,
		TrashDays:   30,
		SMTP:        SMTPConfig{Port: 587},
		CodeTTL:     10 * time.Minute,
		SessionDays: 7,
	}
}

func normalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// validEmail 检查是否为一个纯邮箱地址（不带显示名）。
func validEmail(s string) bool {
	if s == "" || len(s) > 254 || strings.ContainsAny(s, " <>\"\r\n,;") {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && strings.EqualFold(a.Address, s) && strings.Contains(s, "@")
}

// parseINI 解析简单的 INI 格式，返回 "节.键" => 值。
func parseINI(data string) (map[string]string, map[string]int, error) {
	out := map[string]string{}
	lines := map[string]int{}
	section := ""
	sc := bufio.NewScanner(strings.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if n == 1 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			if !strings.HasSuffix(line, "]") {
				return nil, nil, fmt.Errorf("第 %d 行：节名格式错误 %q", n, line)
			}
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, nil, fmt.Errorf("第 %d 行：应为 “键 = 值” 格式：%q", n, line)
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		key := section + "." + k
		out[key] = v
		lines[key] = n
	}
	return out, lines, sc.Err()
}

// LoadConfig 读取并解析配置文件。
func LoadConfig(path string) (*Config, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	kv, lines, err := parseINI(string(data))
	if err != nil {
		return nil, fmt.Errorf("配置文件 %s %w", abs, err)
	}
	c := defaultConfig()
	c.Path = abs
	rawPassword := ""
	// 旧版本生成的配置文件默认是 30 天，没改过的话跟着新默认值改成 7 天
	c.oldSessionDays = strings.Contains(strings.ReplaceAll(string(data), "\r\n", "\n"), "# 登录后保持多少天\nsession_days = 30\n")
	bad := func(key, msg string) error {
		return fmt.Errorf("配置文件 %s 第 %d 行（%s）：%s", abs, lines[key], key, msg)
	}
	atoi := func(key, v string, min, max int) (int, error) {
		n, err := strconv.Atoi(v)
		if err != nil || n < min || n > max {
			return 0, bad(key, fmt.Sprintf("应为 %d 到 %d 之间的整数", min, max))
		}
		return n, nil
	}
	for key, v := range kv {
		switch key {
		case "server.port":
			if c.Port, err = atoi(key, v, 1, 65535); err != nil {
				return nil, err
			}
		case "server.host":
			c.Host = v
		case "server.data_dir":
			if v != "" {
				c.DataDir = v
			}
		case "server.log_file":
			c.LogFile = v
		case "server.pid_file":
			c.PidFile = v
		case "server.user":
			c.User = v
		case "server.trust_proxy":
			switch strings.ToLower(v) {
			case "auto", "":
				c.TrustProxy = "auto"
			case "false", "no", "off", "0", "local":
				c.TrustProxy = "local"
			case "true", "yes", "on", "1", "all":
				c.TrustProxy = "all"
			default:
				return nil, bad(key, "应为 auto、true 或 false")
			}
		case "server.max_upload_mb":
			if c.MaxUploadMB, err = atoi(key, v, 1, 10240); err != nil {
				return nil, err
			}
		case "server.trash_days":
			if c.TrashDays, err = atoi(key, v, 0, 3650); err != nil {
				return nil, err
			}
		case "server.timezone":
			if v != "" {
				if _, err := time.LoadLocation(v); err != nil {
					return nil, bad(key, "未知时区 "+v)
				}
				c.Timezone = v
			}
		case "smtp.host":
			c.SMTP.Host = v
		case "smtp.port":
			if c.SMTP.Port, err = atoi(key, v, 1, 65535); err != nil {
				return nil, err
			}
		case "smtp.username":
			c.SMTP.Username = v
		case "smtp.password":
			rawPassword = v
		case "smtp.from":
			c.SMTP.From = v
		case "smtp.from_name":
			c.SMTP.FromName = v
		case "login.allowed_emails":
			for _, e := range strings.FieldsFunc(v, func(r rune) bool {
				return r == ',' || r == '，' || r == ';' || r == ' ' || r == '\t'
			}) {
				e = normalizeEmail(e)
				if !validEmail(e) {
					return nil, bad(key, "邮箱格式不正确："+e)
				}
				c.AllowedEmails = append(c.AllowedEmails, e)
			}
		case "login.code_ttl_minutes":
			n, err := atoi(key, v, 1, 60)
			if err != nil {
				return nil, err
			}
			c.CodeTTL = time.Duration(n) * time.Minute
		case "login.session_days":
			if c.SessionDays, err = atoi(key, v, 1, 365); err != nil {
				return nil, err
			}
		default:
			return nil, bad(key, "未知的配置项（拼写错了？）")
		}
	}
	if c.SMTP.From == "" {
		c.SMTP.From = c.SMTP.Username
	}
	if c.SMTP.From != "" && !validEmail(c.SMTP.From) {
		return nil, bad("smtp.from", "发信邮箱格式不正确")
	}
	if strings.ContainsAny(c.SMTP.FromName, "\r\n") {
		return nil, bad("smtp.from_name", "不能包含换行")
	}

	base := filepath.Dir(abs)
	resolve := func(p string) string {
		if p == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	c.DataDir = resolve(c.DataDir)
	c.LogFile = resolve(c.LogFile)
	c.PidFile = resolve(c.PidFile)
	if c.LogFile == "" {
		c.LogFile = filepath.Join(c.DataDir, "goblog.log")
	}
	if c.PidFile == "" {
		c.PidFile = filepath.Join(c.DataDir, "goblog.pid")
	}
	if err := c.decryptPassword(rawPassword); err != nil {
		return nil, err
	}
	if c.oldSessionDays {
		c.SessionDays = 7
	}
	return c, nil
}

// Validate 检查启动服务所必需的配置。
func (c *Config) Validate() error {
	var errs []string
	if c.SMTP.Host == "" {
		errs = append(errs, "[smtp] host 未填写")
	}
	if c.SMTP.From == "" {
		errs = append(errs, "[smtp] from 未填写")
	}
	if c.SMTP.Username != "" && c.SMTP.Password == "" {
		errs = append(errs, "[smtp] password 未填写")
	}
	if len(c.AllowedEmails) == 0 {
		errs = append(errs, "[login] allowed_emails 白名单为空，没有人能登录后台")
	}
	if len(errs) > 0 {
		return fmt.Errorf("配置文件 %s 不完整：\n  - %s", c.Path, strings.Join(errs, "\n  - "))
	}
	return nil
}

func (c *Config) Addr() string { return net.JoinHostPort(c.Host, strconv.Itoa(c.Port)) }

// LocalAddr 是本机连接服务用的地址（用于启动检测和健康检查）。
func (c *Config) LocalAddr() string {
	h := c.Host
	switch h {
	case "", "0.0.0.0":
		h = "127.0.0.1"
	case "::", "[::]":
		h = "::1"
	}
	return net.JoinHostPort(h, strconv.Itoa(c.Port))
}

func (c *Config) EmailAllowed(email string) bool {
	email = normalizeEmail(email)
	for _, a := range c.AllowedEmails {
		if a == email {
			return true
		}
	}
	return false
}

// findConfig 按顺序查找配置文件：-c 参数 → 环境变量 GOBLOG_CONFIG → 当前目录 → 程序所在目录 → /etc/goblog/。
// 都找不到时返回程序所在目录下的默认路径（exists=false）。
func findConfig(flagPath string) (path string, exists bool) {
	if flagPath != "" {
		_, err := os.Stat(flagPath)
		return flagPath, err == nil
	}
	if p := os.Getenv("GOBLOG_CONFIG"); p != "" {
		_, err := os.Stat(p)
		return p, err == nil
	}
	var candidates []string
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, defaultConfigName))
	}
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		exeDir = filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(exeDir, defaultConfigName))
	}
	candidates = append(candidates, "/etc/goblog/"+defaultConfigName)
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	if exeDir != "" {
		return filepath.Join(exeDir, defaultConfigName), false
	}
	return defaultConfigName, false
}

// writeConfigTemplate 生成一份带注释的配置文件模板（权限 600，因为里面有 SMTP 密码）。
func writeConfigTemplate(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("配置文件 %s 已存在，不会覆盖", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, []byte(configTemplate), 0o600)
}
