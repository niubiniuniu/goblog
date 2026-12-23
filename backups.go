package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ============================================================
// 服务器上的备份：手动“立即备份”、定时自动备份、恢复前自动保存的数据库。
// 都放在 数据目录/backups 里，可以在后台的“备份”页面下载、恢复和删除。
// ============================================================

// 文件名：goblog-full-20261214-030000.tar.gz（手动·完整）、goblog-auto-db-….tar.gz（自动·仅数据库）、
// before-restore-20261214-030000.000.db（恢复前自动保存）、
// before-upgrade-20261214-030000.000.db（新版程序升级数据库前自动保存）。
var backupNameRe = regexp.MustCompile(`^(goblog-(auto-)?(full|db)-\d{8}-\d{6}\.tar\.gz|before-(restore|upgrade)-[0-9.-]+\.db)$`)

const (
	defaultBackupKeep = 7
	maxBackupKeep     = 365
)

// BackupFile 是备份列表里的一项。
type BackupFile struct {
	Name      string
	Kind      string // manual / auto / safety
	WithFiles bool
	Size      int64
	Time      time.Time
	Posts     int // 来自备份里的说明文件；读不到时为 -1
	Files     int
	Version   string
}

func (b BackupFile) KindText() string {
	switch b.Kind {
	case "auto":
		return "自动备份"
	case "safety":
		return "恢复前自动保存"
	case "upgrade":
		return "升级前自动保存"
	}
	return "手动备份"
}

func (b BackupFile) ContentText() string {
	if b.Kind == "safety" || b.Kind == "upgrade" {
		return "仅数据库"
	}
	if b.WithFiles {
		return "完整（含附件）"
	}
	return "仅数据库"
}

func (b BackupFile) SizeText() string { return humanSize(b.Size) }

func backupsDir(dataDir string) string { return filepath.Join(dataDir, "backups") }

// manifest 缓存：同一个文件（名字、大小、修改时间都没变）不重复解包读取。
var manifestCache = struct {
	sync.Mutex
	m map[string]cachedManifest
}{m: map[string]cachedManifest{}}

type cachedManifest struct {
	size int64
	mod  time.Time
	man  *backupManifest
}

// readManifest 只读 tar.gz 里的第一个文件 manifest.json，很快。
func readManifest(p string, size int64, mod time.Time) *backupManifest {
	manifestCache.Lock()
	if c, ok := manifestCache.m[p]; ok && c.size == size && c.mod.Equal(mod) {
		manifestCache.Unlock()
		return c.man
	}
	manifestCache.Unlock()
	var man *backupManifest
	if f, err := os.Open(p); err == nil {
		if gz, err := gzip.NewReader(f); err == nil {
			tr := tar.NewReader(gz)
			if h, err := tr.Next(); err == nil && h.Name == "manifest.json" {
				var m backupManifest
				if json.NewDecoder(io.LimitReader(tr, 64<<10)).Decode(&m) == nil {
					man = &m
				}
			}
			gz.Close()
		}
		f.Close()
	}
	manifestCache.Lock()
	manifestCache.m[p] = cachedManifest{size: size, mod: mod, man: man}
	manifestCache.Unlock()
	return man
}

// listBackups 列出备份目录里的备份，新的在前。
func listBackups(dataDir string) ([]BackupFile, error) {
	dir := backupsDir(dataDir)
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []BackupFile
	for _, e := range ents {
		name := e.Name()
		if !e.Type().IsRegular() || !backupNameRe.MatchString(name) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		b := BackupFile{Name: name, Size: fi.Size(), Time: fi.ModTime(), Posts: -1, Files: -1}
		switch {
		case strings.HasPrefix(name, safetyPrefix):
			b.Kind = "safety"
		case strings.HasPrefix(name, upgradePrefix):
			b.Kind = "upgrade"
		case strings.HasPrefix(name, "goblog-auto-"):
			b.Kind = "auto"
		default:
			b.Kind = "manual"
		}
		b.WithFiles = strings.Contains(name, "-full-")
		if b.Kind != "safety" && b.Kind != "upgrade" {
			if m := readManifest(filepath.Join(dir, name), fi.Size(), fi.ModTime()); m != nil {
				b.Posts, b.Files, b.Version, b.WithFiles = m.Posts, m.Files, m.Version, m.WithFiles
				if !m.Created.IsZero() {
					b.Time = m.Created
				}
			}
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

// backupPath 校验文件名并返回完整路径；不是备份文件、或者不存在时返回错误。
func backupPath(dataDir, name string) (string, error) {
	if !backupNameRe.MatchString(name) {
		return "", os.ErrNotExist
	}
	p := filepath.Join(backupsDir(dataDir), name)
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", os.ErrNotExist
	}
	return p, nil
}

// createBackup 在服务器上生成一份备份。先写到临时文件，写完再改名，列表里不会出现写了一半的文件。
func (a *App) createBackup(withFiles, auto bool) (BackupFile, error) {
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	dir := backupsDir(a.dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return BackupFile{}, err
	}
	kind := "db"
	if withFiles {
		kind = "full"
	}
	prefix := "goblog-"
	if auto {
		prefix += "auto-"
	}
	var name string
	for i := 0; ; i++ { // 同一秒里连点两次：等到下一秒，避免重名
		name = prefix + kind + "-" + time.Now().Format("20060102-150405") + ".tar.gz"
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) || i > 3 {
			break
		}
		time.Sleep(time.Second)
	}
	f, err := os.CreateTemp(dir, ".tmp-backup-")
	if err != nil {
		return BackupFile{}, err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err := writeBackup(f, a.store, a.dataDir, a.uploadDir, withFiles); err != nil {
		return BackupFile{}, err
	}
	if err := f.Sync(); err != nil {
		return BackupFile{}, err
	}
	if err := f.Close(); err != nil {
		return BackupFile{}, err
	}
	_ = os.Chmod(tmp, 0o600)
	final := filepath.Join(dir, name)
	if err := os.Rename(tmp, final); err != nil {
		return BackupFile{}, err
	}
	ok = true
	if auto {
		pruneAutoBackups(dir, a.store.BackupSchedule().Keep)
	}
	fi, _ := os.Stat(final)
	b := BackupFile{Name: name, Kind: "manual", WithFiles: withFiles, Time: time.Now()}
	if auto {
		b.Kind = "auto"
	}
	if fi != nil {
		b.Size = fi.Size()
	}
	return b, nil
}

// pruneAutoBackups 自动备份只保留最近 keep 份；手动备份和恢复前保存的不动。
func pruneAutoBackups(dir string, keep int) {
	if keep <= 0 {
		keep = defaultBackupKeep
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "goblog-auto-") && backupNameRe.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	// 文件名里的时间是 年月日-时分秒，去掉类型前缀后按时间排序
	stamp := func(n string) string { return n[strings.LastIndex(n[:len(n)-len(".tar.gz")], "-")-8:] }
	sort.Slice(names, func(i, j int) bool { return stamp(names[i]) < stamp(names[j]) })
	for len(names) > keep {
		if err := os.Remove(filepath.Join(dir, names[0])); err == nil {
			log.Printf("自动备份只保留最近 %d 份，删除了 %s", keep, names[0])
		}
		names = names[1:]
	}
}

// ---------- 自动备份的设置 ----------

// BackupSchedule 自动备份的设置，保存在数据库的 settings 表里（恢复备份时保留当前值）。
type BackupSchedule struct {
	Mode    string // off / daily / weekly
	Hour    int    // 0–23，服务器本地时间
	Weekday int    // 0 = 星期日（只对 weekly 有效）
	Files   bool   // true：完整备份（含附件）；false：仅数据库
	Keep    int    // 自动备份保留几份

	LastRun   time.Time // 上次自动备份的时间
	LastError string    // 上次自动备份失败的原因
}

var backupSettingKeys = []string{"backup_mode", "backup_hour", "backup_weekday", "backup_files", "backup_keep", "backup_last_run", "backup_last_error"}

func (s *Store) BackupSchedule() BackupSchedule {
	b := BackupSchedule{Mode: "off", Hour: 3, Weekday: 1, Files: true, Keep: defaultBackupKeep}
	get := func(k string) string { v, _ := getSetting(s.db, k); return v }
	if v := get("backup_mode"); v == "daily" || v == "weekly" {
		b.Mode = v
	}
	if v, err := strconv.Atoi(get("backup_hour")); err == nil && v >= 0 && v <= 23 {
		b.Hour = v
	}
	if v, err := strconv.Atoi(get("backup_weekday")); err == nil && v >= 0 && v <= 6 {
		b.Weekday = v
	}
	if v := get("backup_files"); v != "" {
		b.Files = v == "1"
	}
	if v, err := strconv.Atoi(get("backup_keep")); err == nil && v >= 1 && v <= maxBackupKeep {
		b.Keep = v
	}
	if v, err := strconv.ParseInt(get("backup_last_run"), 10, 64); err == nil && v > 0 {
		b.LastRun = time.Unix(v, 0)
	}
	b.LastError = get("backup_last_error")
	return b
}

func (s *Store) SetBackupSchedule(b BackupSchedule) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	vals := map[string]string{
		"backup_mode": b.Mode, "backup_hour": strconv.Itoa(b.Hour), "backup_weekday": strconv.Itoa(b.Weekday),
		"backup_files": boolStr(b.Files), "backup_keep": strconv.Itoa(b.Keep),
	}
	if !b.LastRun.IsZero() {
		vals["backup_last_run"] = strconv.FormatInt(b.LastRun.Unix(), 10)
	}
	for k, v := range vals {
		if err := setSetting(s.db, k, v); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) recordBackupRun(at time.Time, errMsg string) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = setSetting(s.db, "backup_last_run", strconv.FormatInt(at.Unix(), 10))
	_ = setSetting(s.db, "backup_last_error", errMsg)
}

// lastSlot 返回 now 之前（含）最近一个应该自动备份的时刻。
func (b BackupSchedule) lastSlot(now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), b.Hour, 0, 0, 0, now.Location())
	if t.After(now) {
		t = t.AddDate(0, 0, -1)
	}
	if b.Mode == "weekly" {
		for int(t.Weekday()) != b.Weekday {
			t = t.AddDate(0, 0, -1)
		}
	}
	return t
}

// NextRun 下一次自动备份的时间；关闭时返回零值。
func (b BackupSchedule) NextRun(now time.Time) time.Time {
	if b.Mode == "off" {
		return time.Time{}
	}
	t := b.lastSlot(now)
	step := 1
	if b.Mode == "weekly" {
		step = 7
	}
	t = t.AddDate(0, 0, step)
	// 上一个时刻还没备份过（比如服务器当时关着），会在一分钟内补上
	if b.LastRun.Before(b.lastSlot(now)) && now.Sub(b.lastSlot(now)) < 7*24*time.Hour {
		return now
	}
	return t
}

func (b BackupSchedule) Text() string {
	week := []string{"日", "一", "二", "三", "四", "五", "六"}
	what := "完整备份"
	if !b.Files {
		what = "备份数据库"
	}
	switch b.Mode {
	case "daily":
		return fmt.Sprintf("每天 %02d:00 %s，保留最近 %d 份", b.Hour, what, b.Keep)
	case "weekly":
		return fmt.Sprintf("每周%s %02d:00 %s，保留最近 %d 份", week[b.Weekday], b.Hour, what, b.Keep)
	}
	return "已关闭"
}

// runScheduledBackup 每分钟检查一次：到点了、而且这个时刻还没备份过，就备份一次。
func (a *App) runScheduledBackup(now time.Time) bool {
	b := a.store.BackupSchedule()
	if b.Mode == "off" {
		return false
	}
	slot := b.lastSlot(now)
	if !b.LastRun.Before(slot) || now.Sub(slot) > 7*24*time.Hour {
		return false
	}
	start := time.Now()
	f, err := a.createBackup(b.Files, true)
	if err != nil {
		log.Printf("自动备份失败: %v", err)
		a.store.recordBackupRun(now, err.Error())
		return true
	}
	a.store.recordBackupRun(now, "")
	log.Printf("自动备份完成：%s（%s，用时 %v）", f.Name, humanSize(f.Size), time.Since(start).Round(time.Millisecond))
	return true
}

func (a *App) backupLoop() {
	time.Sleep(20 * time.Second) // 启动时先让网站起来
	for {
		a.runScheduledBackup(time.Now())
		time.Sleep(time.Minute)
	}
}

// ============================================================
// 页面和操作
// ============================================================

type BackupPage struct {
	List        []BackupFile
	Schedule    BackupSchedule
	NextRun     time.Time
	TotalSize   string
	DBSize      string
	UploadsSize string
	Dir         string
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

func (a *App) handleBackupsPage(w http.ResponseWriter, r *http.Request) {
	d := a.adminBase(r)
	d.Title = "备份与恢复"
	list, err := listBackups(a.dataDir)
	if err != nil {
		log.Printf("读取备份列表失败: %v", err)
	}
	var total int64
	for _, b := range list {
		total += b.Size
	}
	sched := a.store.BackupSchedule()
	var dbSize int64
	if fi, err := os.Stat(filepath.Join(a.dataDir, "blog.db")); err == nil {
		dbSize = fi.Size()
	}
	d.Backups = &BackupPage{
		List: list, Schedule: sched, NextRun: sched.NextRun(time.Now()),
		TotalSize: humanSize(total), DBSize: humanSize(dbSize),
		UploadsSize: humanSize(dirSize(a.uploadDir) + dirSize(filepath.Join(a.dataDir, "trash", "uploads"))),
		Dir:         backupsDir(a.dataDir),
	}
	if n := r.URL.Query().Get("name"); n != "" && backupNameRe.MatchString(n) {
		d.BackupHighlight = n
	}
	a.render(w, http.StatusOK, "backups.html", d)
}

// POST /admin/backups/create  files=1|0
func (a *App) handleBackupCreate(w http.ResponseWriter, r *http.Request) {
	withFiles := r.FormValue("files") != "0"
	extendDeadline(w, 30*time.Minute)
	start := time.Now()
	b, err := a.createBackup(withFiles, false)
	if err != nil {
		log.Printf("备份失败: %v", err)
		a.errorPage(w, r, http.StatusInternalServerError, "备份失败："+err.Error())
		return
	}
	log.Printf("手动备份完成：%s（%s，用时 %v）", b.Name, humanSize(b.Size), time.Since(start).Round(time.Millisecond))
	http.Redirect(w, r, "/admin/backups?ok=backup_created&name="+b.Name+"#b-"+b.Name, http.StatusSeeOther)
}

// GET /admin/backups/file/{name}  下载
func (a *App) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	p, err := backupPath(a.dataDir, name)
	if err != nil {
		a.notFound(w, r)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		a.notFound(w, r)
		return
	}
	defer f.Close()
	fi, _ := f.Stat()
	extendDeadline(w, 2*time.Hour)
	ct := "application/gzip"
	if strings.HasSuffix(name, ".db") {
		ct = "application/vnd.sqlite3"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// POST /admin/backups/file/{name}/delete
func (a *App) handleBackupDelete(w http.ResponseWriter, r *http.Request) {
	p, err := backupPath(a.dataDir, r.PathValue("name"))
	if err != nil {
		http.Redirect(w, r, "/admin/backups", http.StatusSeeOther)
		return
	}
	a.backupMu.Lock()
	err = os.Remove(p)
	a.backupMu.Unlock()
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	log.Printf("删除了备份 %s", filepath.Base(p))
	http.Redirect(w, r, "/admin/backups?ok=backup_deleted", http.StatusSeeOther)
}

// POST /admin/backups/file/{name}/restore  用服务器上的备份恢复
func (a *App) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	p, err := backupPath(a.dataDir, r.PathValue("name"))
	if err != nil {
		a.errorPage(w, r, http.StatusNotFound, "这个备份已经不在了，可能刚被删除。")
		return
	}
	if !a.restoreMu.TryLock() {
		a.errorPage(w, r, http.StatusConflict, "已经有一个恢复任务在进行，请稍后再试。")
		return
	}
	defer a.restoreMu.Unlock()
	extendDeadline(w, 30*time.Minute)
	start := time.Now()
	res, err := restoreBackup(a.store, p, a.dataDir, a.uploadDir)
	a.backfillHashes()
	if err != nil {
		log.Printf("从备份 %s 恢复失败: %v", filepath.Base(p), err)
		if res != nil {
			a.filesChanged("web", "从备份恢复了数据")
		}
		a.errorPage(w, r, http.StatusBadRequest, "恢复失败："+err.Error())
		return
	}
	a.filesChanged("web", "从备份恢复了数据")
	log.Printf("已从服务器上的备份 %s 恢复：%d 篇文章，%d 个分类，%d 个附件，用时 %v；恢复前的数据库保存在 %s",
		filepath.Base(p), res.Posts, res.Categories, res.Files, time.Since(start).Round(time.Millisecond), res.SafetyBackup)
	http.Redirect(w, r, "/admin/backups?ok=restored", http.StatusSeeOther)
}

// POST /admin/backups/schedule
func (a *App) handleBackupSchedule(w http.ResponseWriter, r *http.Request) {
	old := a.store.BackupSchedule()
	b := old
	switch v := r.FormValue("mode"); v {
	case "off", "daily", "weekly":
		b.Mode = v
	default:
		a.errorPage(w, r, http.StatusBadRequest, "备份频率不对。")
		return
	}
	if v, err := strconv.Atoi(r.FormValue("hour")); err == nil && v >= 0 && v <= 23 {
		b.Hour = v
	}
	if v, err := strconv.Atoi(r.FormValue("weekday")); err == nil && v >= 0 && v <= 6 {
		b.Weekday = v
	}
	b.Files = r.FormValue("files") != "0"
	if v, err := strconv.Atoi(r.FormValue("keep")); err == nil {
		b.Keep = min(max(v, 1), maxBackupKeep)
	}
	// 刚打开或改了时间：从下一个时刻开始，不要因为“今天的时刻已经过了”马上备份一次
	if b.Mode != "off" && (old.Mode != b.Mode || old.Hour != b.Hour || old.Weekday != b.Weekday || old.LastRun.IsZero()) {
		b.LastRun = time.Now()
	}
	if err := a.store.SetBackupSchedule(b); err != nil {
		a.serverError(w, r, err)
		return
	}
	if b.Mode != "off" {
		pruneAutoBackups(backupsDir(a.dataDir), b.Keep)
	}
	log.Printf("自动备份设置：%s", b.Text())
	http.Redirect(w, r, "/admin/backups?ok=backup_schedule", http.StatusSeeOther)
}

// extendDeadline 大文件的生成和下载可能超过服务器默认的 2 分钟写超时。
func extendDeadline(w http.ResponseWriter, d time.Duration) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d))
}
