package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ---------- PID 文件与进程检测 ----------

func readPID(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("PID 文件 %s 内容无效", path)
	}
	return pid, nil
}

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	// 僵尸进程视为已退出
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		if i := bytes.LastIndexByte(b, ')'); i > 0 && i+2 < len(b) && b[i+2] == 'Z' {
			return false
		}
	}
	return true
}

// isGoblogProcess 确认 PID 对应的确实是 goblog run 进程，防止 PID 被系统复用后误杀别的程序。
func isGoblogProcess(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return !errors.Is(err, os.ErrNotExist) // 没有 /proc 的系统上无法确认，按是处理
	}
	for _, arg := range strings.Split(string(b), "\x00") {
		if arg == "run" {
			return true
		}
	}
	return false
}

// runningPID 返回正在运行的 goblog 进程号；PID 文件过期时自动清理。
func runningPID(cfg *Config) (int, bool) {
	pid, err := readPID(cfg.PidFile)
	if err != nil {
		return 0, false
	}
	if processAlive(pid) && isGoblogProcess(pid) {
		return pid, true
	}
	_ = os.Remove(cfg.PidFile)
	return 0, false
}

func tailFile(path string, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > 64*1024 {
		_, _ = f.Seek(-64*1024, io.SeekEnd)
	}
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// ---------- 降权运行 ----------

func lookupUser(name string) (uid, gid int, err error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0, fmt.Errorf("找不到配置里的运行用户 %q（可以用 adduser -S -D -H %s 创建）", name, name)
	}
	uid, _ = strconv.Atoi(u.Uid)
	gid, _ = strconv.Atoi(u.Gid)
	return uid, gid, nil
}

func chownTree(root string, uid, gid int) error {
	return filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, gid)
	})
}

// prepareDirs 创建数据目录、日志和 PID 所在目录；以 root 运行且配置了 user 时把它们交给该用户。
func prepareDirs(cfg *Config) error {
	for _, d := range []string{cfg.DataDir, filepath.Dir(cfg.LogFile), filepath.Dir(cfg.PidFile)} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err
		}
	}
	if cfg.User == "" || os.Geteuid() != 0 {
		return nil
	}
	uid, gid, err := lookupUser(cfg.User)
	if err != nil || uid == 0 {
		return err
	}
	if err := chownTree(cfg.DataDir, uid, gid); err != nil {
		return fmt.Errorf("修改数据目录所有者失败: %w", err)
	}
	for _, p := range []string{cfg.LogFile, filepath.Dir(cfg.PidFile)} {
		if _, err := os.Stat(p); err == nil {
			_ = os.Lchown(p, uid, gid)
		}
	}
	// 让运行用户能读取配置文件（reload 时需要），文件所有者不变，其他用户仍不可读
	if st, err := os.Stat(cfg.Path); err == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != uid {
			_ = os.Chown(cfg.Path, int(sys.Uid), gid)
			_ = os.Chmod(cfg.Path, (st.Mode().Perm()|0o040)&^0o007)
		}
	}
	return nil
}

// dropPrivileges：以 root 运行且配置了 user 时，切换到该用户。
func dropPrivileges(cfg *Config) error {
	if cfg.User == "" || os.Geteuid() != 0 {
		return nil
	}
	if err := prepareDirs(cfg); err != nil {
		return err
	}
	uid, gid, err := lookupUser(cfg.User)
	if err != nil || uid == 0 {
		return err
	}
	if err := syscall.Setgroups([]int{gid}); err != nil {
		return fmt.Errorf("切换用户组失败: %w", err)
	}
	if err := syscall.Setgid(gid); err != nil {
		return fmt.Errorf("切换用户组失败: %w", err)
	}
	if err := syscall.Setuid(uid); err != nil {
		return fmt.Errorf("切换用户失败: %w", err)
	}
	return nil
}

// ---------- 命令 ----------

func cmdStart(cfg *Config) error {
	if pid, ok := runningPID(cfg); ok {
		fmt.Printf("GoBlog 已经在运行（PID %d），地址 http://%s\n", pid, cfg.LocalAddr())
		return nil
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := prepareDirs(cfg); err != nil {
		return err
	}
	logf, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return fmt.Errorf("打开日志文件失败: %w", err)
	}
	defer logf.Close()
	if cfg.User != "" && os.Geteuid() == 0 {
		if uid, gid, err := lookupUser(cfg.User); err == nil {
			_ = logf.Chown(uid, gid)
		}
	}
	logStart, _ := logf.Seek(0, io.SeekEnd)

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "-c", cfg.Path, "run")
	cmd.Stdin = nil
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动失败: %w", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			return fmt.Errorf("启动失败，日志如下（%s）:\n%s", cfg.LogFile, newLogLines(cfg.LogFile, logStart))
		case <-time.After(150 * time.Millisecond):
		}
		pid, _ := readPID(cfg.PidFile)
		if pid != cmd.Process.Pid {
			continue
		}
		if c, err := net.DialTimeout("tcp", cfg.LocalAddr(), 500*time.Millisecond); err == nil {
			c.Close()
			_ = cmd.Process.Release()
			fmt.Printf("GoBlog 已启动（PID %d）\n  网站地址: http://%s\n  后台登录: http://%s/login\n  日志文件: %s\n",
				pid, cfg.LocalAddr(), cfg.LocalAddr(), cfg.LogFile)
			return nil
		}
	}
	_ = cmd.Process.Kill()
	return fmt.Errorf("启动超时，日志如下（%s）:\n%s", cfg.LogFile, newLogLines(cfg.LogFile, logStart))
}

func newLogLines(path string, from int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	_, _ = f.Seek(from, io.SeekStart)
	b, _ := io.ReadAll(io.LimitReader(f, 16*1024))
	if s := strings.TrimSpace(string(b)); s != "" {
		return s
	}
	return tailFile(path, 20)
}

func cmdStop(cfg *Config) error {
	pid, ok := runningPID(cfg)
	if !ok {
		fmt.Println("GoBlog 没有在运行")
		return nil
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.EPERM) {
			return fmt.Errorf("没有权限停止 PID %d（试试用 root 或启动它的用户执行）", pid)
		}
		return err
	}
	for i := 0; i < 150; i++ {
		if !processAlive(pid) {
			_ = os.Remove(cfg.PidFile)
			fmt.Printf("GoBlog 已停止（PID %d）\n", pid)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	time.Sleep(300 * time.Millisecond)
	_ = os.Remove(cfg.PidFile)
	fmt.Printf("GoBlog 未能在 15 秒内正常退出，已强制结束（PID %d）\n", pid)
	return nil
}

func cmdReload(cfg *Config) error {
	pid, ok := runningPID(cfg)
	if !ok {
		return errors.New("GoBlog 没有在运行")
	}
	if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
		return err
	}
	fmt.Printf("已通知 GoBlog（PID %d）重新加载配置，结果见日志 %s\n", pid, cfg.LogFile)
	fmt.Println("注意：[server] 部分（端口、数据目录等）的修改需要 restart 才能生效。")
	return nil
}

func cmdStatus(cfg *Config) bool {
	pid, ok := runningPID(cfg)
	if !ok {
		fmt.Println("状态: 未运行")
		fmt.Println("配置文件:", cfg.Path)
		return false
	}
	fmt.Printf("状态: 运行中（PID %d）\n", pid)
	if st, err := os.Stat(cfg.PidFile); err == nil {
		up := time.Since(st.ModTime()).Round(time.Second)
		fmt.Printf("启动时间: %s（已运行 %s）\n", st.ModTime().Format("2006-01-02 15:04:05"), up)
	}
	fmt.Printf("网站地址: http://%s\n", cfg.LocalAddr())
	client := &http.Client{Timeout: 3 * time.Second}
	if resp, err := client.Get("http://" + cfg.LocalAddr() + "/healthz"); err == nil {
		resp.Body.Close()
		if resp.StatusCode == 200 {
			fmt.Println("健康检查: 正常")
		} else {
			fmt.Printf("健康检查: 异常（HTTP %d）\n", resp.StatusCode)
		}
	} else {
		fmt.Printf("健康检查: 无法连接（%v）\n", err)
	}
	fmt.Println("配置文件:", cfg.Path)
	fmt.Println("数据目录:", cfg.DataDir)
	fmt.Println("日志文件:", cfg.LogFile)
	return true
}

// cmdRun 在前台运行服务（start 也是在后台调用它）。
func cmdRun(cfg *Config) error {
	if pid, ok := runningPID(cfg); ok && pid != os.Getpid() {
		return fmt.Errorf("GoBlog 已经在运行（PID %d）", pid)
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := prepareDirs(cfg); err != nil {
		return err
	}
	// 先监听端口（以 root 启动时可以用 80 等低端口），再降权
	ln, err := net.Listen("tcp", cfg.Addr())
	if err != nil {
		return fmt.Errorf("监听 %s 失败（端口被占用？）: %w", cfg.Addr(), err)
	}
	if err := dropPrivileges(cfg); err != nil {
		ln.Close()
		return err
	}
	store, err := OpenStore(cfg.DataDir)
	if err != nil {
		ln.Close()
		return fmt.Errorf("打开数据失败: %w", err)
	}
	defer store.Close()
	app, err := NewApp(store, cfg)
	if err != nil {
		ln.Close()
		return err
	}
	if err := os.WriteFile(cfg.PidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		ln.Close()
		return fmt.Errorf("写入 PID 文件失败: %w", err)
	}
	defer func() {
		if pid, _ := readPID(cfg.PidFile); pid == os.Getpid() {
			_ = os.Remove(cfg.PidFile)
		}
	}()

	srv := &http.Server{
		Handler:           app.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	log.Printf("GoBlog %s 已启动：监听 %s，数据目录 %s，PID %d", version, cfg.Addr(), cfg.DataDir, os.Getpid())
	log.Printf("后台登录白名单: %s；SMTP: %s:%d", strings.Join(cfg.AllowedEmails, ", "), cfg.SMTP.Host, cfg.SMTP.Port)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGUSR1)
	srv.RegisterOnShutdown(app.files.close) // 关闭时结束实时推送连接
	// 回收站：启动时和之后每小时清理一次过期内容
	go func() {
		for {
			app.purgeExpiredTrash()
			time.Sleep(time.Hour)
		}
	}()
	go app.backupLoop() // 定时自动备份
	cleanTempFiles(cfg.DataDir, time.Now().Add(-24*time.Hour))
	if ownsLog(cfg.LogFile) {
		go func() {
			for {
				if err := trimLog(cfg.LogFile, maxLogSize, keepLogSize); err != nil {
					log.Printf("清理日志失败: %v", err)
				}
				time.Sleep(10 * time.Minute)
			}
		}()
	}
	for {
		select {
		case err := <-serveErr:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case s := <-sig:
			if s == syscall.SIGHUP {
				reloadConfig(app, cfg)
				continue
			}
			if s == syscall.SIGUSR1 { // 命令行修改了附件或恢复了备份：重新读取设置，通知网页刷新
				if err := app.store.loadSettings(); err != nil {
					log.Printf("重新读取站点设置失败: %v", err)
				}
				app.files.notify()
				continue
			}
			log.Printf("收到 %s 信号，正在停止…", s)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = srv.Shutdown(ctx)
			cancel()
			log.Println("GoBlog 已停止")
			return nil
		}
	}
}

func reloadConfig(app *App, started *Config) {
	nc, err := LoadConfig(started.Path)
	if err == nil {
		err = nc.Validate()
	}
	if err != nil {
		log.Printf("重新加载配置失败，继续使用原配置: %v", err)
		return
	}
	if sealed, err := nc.SealPassword(); err != nil {
		log.Printf("提示：新填写的 SMTP 密码暂时无法加密（%v），下次执行 restart 时会自动加密", err)
	} else if sealed {
		log.Printf("已把配置文件中新填写的 SMTP 密码加密保存")
	}
	_, _ = nc.MigrateSessionDays()
	if nc.Addr() != started.Addr() || nc.DataDir != started.DataDir || nc.User != started.User ||
		nc.LogFile != started.LogFile || nc.PidFile != started.PidFile || nc.Timezone != started.Timezone {
		log.Printf("提示：[server] 部分的端口/目录/用户/时区修改需要 restart 才能生效，本次只重新加载了其他配置")
	}
	// [server] 中只有这几项可以热更新
	merged := *nc
	merged.Host, merged.Port, merged.DataDir = started.Host, started.Port, started.DataDir
	merged.User, merged.LogFile, merged.PidFile = started.User, started.LogFile, started.PidFile
	merged.Timezone = started.Timezone // 时区在启动时设置，修改需要 restart
	app.SetConfig(&merged)
	log.Printf("配置已重新加载。白名单: %s；SMTP: %s:%d", strings.Join(merged.AllowedEmails, ", "), merged.SMTP.Host, merged.SMTP.Port)
}
