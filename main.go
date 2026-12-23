// GoBlog —— 一个单文件部署的博客系统。
package main

import (
	"embed"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "time/tzdata" // 内置时区数据，Alpine 不装 tzdata 也能用
)

// version 在编译时通过 -ldflags "-X main.version=..." 注入。
var version = "dev"

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

const usage = `GoBlog %s —— 单文件博客系统

用法:
  goblog [-c 配置文件] <命令> [参数]

命令:
  start              在后台启动
  stop               停止
  restart            重启（修改配置后执行）
  reload             重新加载 [smtp] 和 [login] 配置，不中断服务
  status             查看运行状态
  run                在前台运行（给 systemd / OpenRC / Docker 用，按 Ctrl+C 停止）
  init               生成配置文件模板
  test-mail 邮箱     发一封测试邮件，检查 SMTP 配置是否正确
  healthcheck        检查网站是否正常运行（给容器的健康检查用）
  backup [文件路径]  备份数据库和全部附件为 .tar.gz（加 --db-only 只备份数据库；
                     路径以 .db 结尾则只导出数据库文件）。运行中也可以安全执行
  restore 备份文件   从备份恢复（.tar.gz 或 .db），会先确认；加 -y 跳过确认
  files              管理上传的附件：files list / files delete ID... / files private ID... / files prune（执行 files help 查看）
  trash              回收站：trash list / trash restore p12 f5 / trash empty（执行 trash help 查看）
  version            显示版本号
  help               显示本帮助

配置文件查找顺序: -c 参数 → 环境变量 GOBLOG_CONFIG → 当前目录 → 程序所在目录 → /etc/goblog/
配置文件名: goblog.conf
`

func main() {
	log.SetFlags(log.LstdFlags)
	// 输出被 head 等提前关闭时不要让程序中途退出（例如 goblog restart | head -1）
	signal.Ignore(syscall.SIGPIPE)
	var cfgFlag, command string
	var rest []string
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-c" || a == "--config" || a == "-config":
			if i+1 >= len(args) {
				fatal("%s 后面需要跟配置文件路径", a)
			}
			cfgFlag = args[i+1]
			i++
		case strings.HasPrefix(a, "-c=") || strings.HasPrefix(a, "--config="):
			_, cfgFlag, _ = strings.Cut(a, "=")
		case a == "-h" || a == "--help" || a == "-help":
			command = "help"
		case a == "-v" || a == "--version" || a == "-version":
			command = "version"
		case command == "":
			command = a
		default:
			rest = append(rest, a)
		}
	}

	switch command {
	case "", "help":
		fmt.Printf(usage, version)
		return
	case "version":
		fmt.Println("goblog", version)
		return
	case "init":
		path, exists := findConfig(cfgFlag)
		if exists {
			fatal("配置文件 %s 已存在，不会覆盖", path)
		}
		if err := writeConfigTemplate(path); err != nil {
			fatal("生成配置文件失败: %v", err)
		}
		fmt.Printf("已生成配置文件: %s\n请修改其中的 [smtp] 和 [login] 部分，然后执行: %s start\n", path, selfName())
		return
	}

	cfg := mustLoadConfig(cfgFlag, command == "start" || command == "run")
	if sealed, err := cfg.SealPassword(); err != nil {
		fmt.Fprintf(os.Stderr, "提示：配置文件里的 SMTP 密码仍是明文，自动加密失败：%v\n（用配置文件的所有者或 root 执行任意命令即可完成加密）\n", err)
	} else if sealed {
		fmt.Printf("已把配置文件中的 SMTP 密码加密保存（密钥文件: %s，请勿外传）\n", cfg.KeyFile())
	}
	if done, err := cfg.MigrateSessionDays(); err == nil && done {
		fmt.Println("登录保持时间已从 30 天改为 7 天（期间有访问会自动续期），见配置文件 [login] session_days")
	}
	if loc, err := time.LoadLocation(cfg.Timezone); err == nil {
		time.Local = loc
	}

	var err error
	switch command {
	case "start":
		err = cmdStart(cfg)
	case "stop":
		err = cmdStop(cfg)
	case "restart":
		if err = cmdStop(cfg); err == nil {
			err = cmdStart(cfg)
		}
	case "reload":
		err = cmdReload(cfg)
	case "status":
		if !cmdStatus(cfg) {
			os.Exit(3)
		}
	case "run":
		err = cmdRun(cfg)
	case "healthcheck":
		err = cmdHealthcheck(cfg)
	case "test-mail":
		if len(rest) != 1 {
			fatal("用法: %s test-mail 收件邮箱", selfName())
		}
		err = cmdTestMail(cfg, rest[0])
	case "files", "attachments":
		err = cmdFiles(cfg, rest)
	case "backup":
		err = cmdBackup(cfg, rest)
	case "restore":
		err = cmdRestore(cfg, rest)
	case "trash":
		err = cmdTrash(cfg, rest)
	default:
		fatal("未知命令 %q，执行 %s help 查看用法", command, selfName())
	}
	if err != nil {
		fatal("%v", err)
	}
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "错误: "+format+"\n", a...)
	os.Exit(1)
}

func selfName() string {
	if len(os.Args) > 0 {
		if strings.ContainsRune(os.Args[0], '/') {
			return os.Args[0]
		}
		return filepath.Base(os.Args[0])
	}
	return "goblog"
}

// mustLoadConfig 读取配置；启动类命令在找不到配置文件时自动生成模板并提示用户修改。
func mustLoadConfig(flagPath string, createIfMissing bool) *Config {
	path, exists := findConfig(flagPath)
	if !exists {
		if !createIfMissing {
			fatal("找不到配置文件 %s（先执行 %s init 生成）", path, selfName())
		}
		if err := writeConfigTemplate(path); err != nil {
			fatal("找不到配置文件，自动生成 %s 也失败了: %v", path, err)
		}
		// 容器里：用环境变量（GOBLOG_SMTP_HOST 等）填好配置，齐全的话直接启动
		n, ready, err := seedConfigFromEnv(path)
		if err != nil {
			fatal("%v", err)
		}
		if !ready {
			if n > 0 {
				fmt.Printf("首次运行，已根据环境变量生成配置文件: %s\n", path)
			} else {
				fmt.Printf("首次运行，已生成配置文件: %s\n", path)
			}
			fmt.Printf("还缺少发信服务器或登录白名单：请修改其中的 [smtp] 和 [login] 部分，然后再执行: %s %s\n", selfName(), map[bool]string{true: "start", false: "run"}[os.Getenv("GOBLOG_IN_CONTAINER") == ""])
			fmt.Println("（容器里也可以设置环境变量 GOBLOG_SMTP_HOST、GOBLOG_SMTP_USERNAME、GOBLOG_SMTP_PASSWORD、GOBLOG_ADMIN_EMAILS 后重新创建容器）")
			os.Exit(1)
		}
		fmt.Printf("首次运行，已根据环境变量生成配置文件: %s（之后修改请直接编辑这个文件）\n", path)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			fatal("没有权限读取配置文件 %s", path)
		}
		fatal("%v", err)
	}
	return cfg
}

func cmdTestMail(cfg *Config, to string) error {
	to = normalizeEmail(to)
	if !validEmail(to) {
		return fmt.Errorf("邮箱格式不正确: %s", to)
	}
	if cfg.SMTP.Host == "" || cfg.SMTP.From == "" {
		return errors.New("配置文件里的 [smtp] host 和 from 还没有填写")
	}
	smtpCfg := cfg.SMTP
	if smtpCfg.FromName == "" {
		smtpCfg.FromName = "GoBlog"
	}
	fmt.Printf("正在通过 %s:%d 发送测试邮件到 %s …\n", smtpCfg.Host, smtpCfg.Port, to)
	body := fmt.Sprintf("这是一封来自 GoBlog 的测试邮件。\n\n收到这封邮件说明 SMTP 配置正确，登录验证码可以正常发送。\n\n时间：%s\n",
		time.Now().Format("2006-01-02 15:04:05"))
	if err := NewMailer(smtpCfg).Send(to, "GoBlog 测试邮件", body); err != nil {
		return err
	}
	fmt.Println("发送成功！请检查收件箱（也看看垃圾邮件箱）。")
	if !cfg.EmailAllowed(to) {
		fmt.Printf("提示：%s 不在 [login] allowed_emails 白名单里，无法用它登录后台。\n", to)
	}
	return nil
}

func cmdBackup(cfg *Config, args []string) error {
	withFiles := true
	var dst string
	for _, a := range args {
		switch a {
		case "--db-only", "-db":
			withFiles = false
		default:
			if dst != "" {
				return fmt.Errorf("用法: %s backup [备份文件路径] [--db-only]", selfName())
			}
			dst = a
		}
	}
	if dst == "" {
		dst = "goblog-backup-" + time.Now().Format("20060102-150405") + ".tar.gz"
	}
	dst, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("目标文件 %s 已存在", dst)
	}
	// 以 .db 结尾：只导出数据库文件（兼容旧用法）
	dbOnlyFile := strings.HasSuffix(strings.ToLower(dst), ".db")
	var f *os.File
	if !dbOnlyFile {
		// 先用当前身份创建目标文件，这样降权运行后也能写到当前目录
		if f, err = os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err != nil {
			return err
		}
	}
	if err := dropPrivileges(cfg); err != nil {
		if f != nil {
			f.Close()
			os.Remove(dst)
		}
		return err
	}
	store, err := OpenStore(cfg.DataDir)
	if err != nil {
		if f != nil {
			f.Close()
			os.Remove(dst)
		}
		return err
	}
	defer store.Close()
	if dbOnlyFile {
		if err := store.BackupTo(dst); err != nil {
			return fmt.Errorf("备份失败: %w", err)
		}
		fmt.Println("数据库已备份到", dst)
		return nil
	}
	err = writeBackup(f, store, cfg.DataDir, filepath.Join(cfg.DataDir, "uploads"), withFiles)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
		return fmt.Errorf("备份失败: %w", err)
	}
	fi, _ := os.Stat(dst)
	what := "数据库和全部附件"
	if !withFiles {
		what = "数据库"
	}
	fmt.Printf("已把%s备份到 %s（%s）\n", what, dst, humanSize(fi.Size()))
	return nil
}

func cmdRestore(cfg *Config, args []string) error {
	yes := false
	var src string
	for _, a := range args {
		if a == "-y" || a == "--yes" {
			yes = true
		} else if src == "" {
			src = a
		}
	}
	if src == "" {
		return fmt.Errorf("用法: %s restore 备份文件 [-y]", selfName())
	}
	src, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("找不到备份文件 %s", src)
	}
	if !yes && !confirm("将用备份里的内容替换现在的文章、分类、附件记录和站点设置（现有附件文件不会删除，恢复前会自动备份当前数据库）。确定恢复？[y/N] ") {
		return errors.New("已取消")
	}
	// 先用当前身份打开备份文件，降权后可能就读不了了
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := dropPrivileges(cfg); err != nil {
		return err
	}
	store, undo, err := openForRestore(cfg)
	if err != nil {
		return err
	}
	defer store.Close()
	fmt.Println("正在恢复…")
	res, err := restoreBackupFile(store, in, cfg.DataDir, filepath.Join(cfg.DataDir, "uploads"))
	if res != nil && res.SafetyBackup != "" {
		fmt.Println("恢复前的数据库已保存到", res.SafetyBackup)
	}
	if err != nil {
		if res == nil { // 数据库没有恢复成功
			store.Close()
			err = errors.Join(err, undo())
		}
		return err
	}
	fmt.Printf("恢复完成：%d 篇文章，%d 个分类，%d 个附件", res.Posts, res.Categories, res.Files)
	if res.WithFiles {
		fmt.Printf("（写入了 %d 个附件文件）\n", res.FilesWritten)
	} else {
		fmt.Println("（这个备份只有数据库，不含附件文件）")
	}
	notifyFilesChanged(cfg, store, "命令行从备份恢复了数据")
	return nil
}
