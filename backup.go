package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 备份文件格式（.tar.gz）：
//
//	manifest.json   说明信息（程序版本、数据库版本、文章数等）
//	blog.db         数据库快照
//	uploads/...     上传的附件和头像（“仅数据库”备份没有这部分）
//
// 也兼容只有 blog.db 的旧备份，以及 goblog backup xxx.db 生成的单个数据库文件。

type backupManifest struct {
	App       string    `json:"app"`
	Version   string    `json:"version"`
	Schema    int       `json:"schema"`
	Created   time.Time `json:"created"`
	Posts     int       `json:"posts"`
	Files     int       `json:"files"`
	WithFiles bool      `json:"with_files"`
}

const (
	maxRestoreBytes   = 8 << 30  // 上传的备份文件最大 8 GB
	maxExtractedBytes = 32 << 30 // 解压后最大 32 GB，防止压缩炸弹
	maxRestoreEntries = 500000
	keepSafetyBackups = 5

	safetyPrefix  = "before-restore-" // 恢复前自动保存的数据库
	upgradePrefix = "before-upgrade-" // 升级数据库前自动保存的
)

// writeBackup 把数据库快照和（可选）附件写成 tar.gz。
func writeBackup(w io.Writer, store *Store, dataDir, uploadDir string, withFiles bool) error {
	tmp := filepath.Join(dataDir, ".backup-"+randomHex(6)+".db")
	defer os.Remove(tmp)
	if err := store.BackupTo(tmp); err != nil {
		return fmt.Errorf("生成数据库快照: %w", err)
	}
	states, err := store.attachmentStates()
	if err != nil {
		return fmt.Errorf("读取附件列表: %w", err)
	}
	posts, drafts, pages, _ := store.Stats()
	files, _ := store.Attachments()
	m := backupManifest{App: "goblog", Version: version, Schema: len(migrations), Created: time.Now(),
		Posts: posts + drafts + pages, Files: len(files), WithFiles: withFiles}
	mj, _ := json.MarshalIndent(m, "", "  ")

	gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed) // 图片本来就压缩过，用快速档
	tw := tar.NewWriter(gz)
	now := time.Now()
	if err := tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o644, Size: int64(len(mj)), ModTime: now, Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := tw.Write(mj); err != nil {
		return err
	}
	add := func(src, name string) error {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: fi.Size(), ModTime: fi.ModTime(), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		// 只取登记的大小：文件正好在变大时也不会写坏备份包
		if n, err := io.Copy(tw, io.LimitReader(f, fi.Size())); err != nil {
			return err
		} else if n < fi.Size() {
			return fmt.Errorf("读取 %s 时文件变短了", name)
		}
		return nil
	}
	if err := add(tmp, "blog.db"); err != nil {
		return err
	}
	if withFiles {
		// uploads/ 是正在使用的附件，trash/uploads/ 是回收站里的附件。
		// 备份进行时附件可能被删除或恢复（在两个目录之间移动），所以按数据库快照里的状态决定放哪边，
		// 移走的到另一边找，彻底删除了的跳过，不让整个备份失败。
		trashDir := filepath.Join(dataDir, "trash")
		done := map[string]bool{}
		addFile := func(rel, fallback string) error {
			if done[rel] {
				return nil
			}
			prefix := fallback
			if trashed, ok := states[rel]; ok {
				prefix = "uploads/"
				if trashed {
					prefix = "trash/uploads/"
				}
			}
			for _, src := range []string{filepath.Join(uploadDir, filepath.FromSlash(rel)), trashPath(trashDir, rel)} {
				err := add(src, prefix+rel)
				if err == nil {
					done[rel] = true
				}
				if !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			return nil
		}
		for _, d := range []struct{ dir, prefix string }{
			{uploadDir, "uploads/"},
			{filepath.Join(dataDir, "trash", "uploads"), "trash/uploads/"},
		} {
			err := filepath.WalkDir(d.dir, func(p string, de fs.DirEntry, err error) error {
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						return nil
					}
					return err
				}
				if !de.Type().IsRegular() || strings.HasPrefix(de.Name(), ".") {
					return nil
				}
				rel, err := filepath.Rel(d.dir, p)
				if err != nil {
					return err
				}
				return addFile(filepath.ToSlash(rel), d.prefix)
			})
			if err != nil {
				return err
			}
		}
		for rel := range states { // 遍历时正好在移动、两边都没碰到的
			if err := addFile(rel, "uploads/"); err != nil {
				return err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// RestoreResult 是恢复的结果，用于提示。
type RestoreResult struct {
	Posts        int    `json:"posts"`
	Categories   int    `json:"categories"`
	Files        int    `json:"files"`         // 恢复后附件总数
	FilesWritten int    `json:"files_written"` // 从备份里写出的文件数
	WithFiles    bool   `json:"with_files"`
	SafetyBackup string `json:"safety_backup"` // 恢复前自动保存的当前数据库
	BackupDate   string `json:"backup_date,omitempty"`
}

var errNotBackup = errors.New("这不是 GoBlog 的备份文件（应为 .tar.gz 备份包或 .db 数据库文件）")

// restoreBackup 从备份文件恢复。步骤：解包到临时目录 → 检查并升级数据库 →
// 自动备份当前数据库 → 在一个事务里替换文章、分类、附件记录和站点设置 → 放回附件文件。
// 当前的登录会话不受影响。
func restoreBackup(store *Store, src, dataDir, uploadDir string) (*RestoreResult, error) {
	f, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return restoreBackupFile(store, f, dataDir, uploadDir)
}

// restoreBackupFile 同 restoreBackup，接收已打开的文件（命令行降权前先打开）。
func restoreBackupFile(store *Store, f *os.File, dataDir, uploadDir string) (*RestoreResult, error) {
	head := make([]byte, 16)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	work, err := os.MkdirTemp(dataDir, ".restore-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	dbPath := filepath.Join(work, "blog.db")
	res := &RestoreResult{}

	switch {
	case bytes.HasPrefix(head, []byte("SQLite format 3\x00")):
		if err := copyFile(f, dbPath); err != nil {
			return nil, err
		}
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		m, err := extractBackup(f, work)
		if err != nil {
			return nil, err
		}
		if m != nil && !m.Created.IsZero() {
			res.BackupDate = m.Created.Local().Format("2006-01-02 15:04")
		}
	default:
		return nil, errNotBackup
	}
	if _, err := os.Stat(dbPath); err != nil {
		return nil, errors.New("备份包里没有数据库文件 blog.db")
	}
	if err := checkBackupDB(dbPath); err != nil {
		return nil, err
	}
	// 用正常的打开流程把备份升级到当前的数据库版本
	tmpStore, err := openStore(work, false)
	if err != nil {
		return nil, fmt.Errorf("备份里的数据库无法使用: %w", err)
	}
	tmpStore.Close()

	// 恢复前自动备份当前数据库
	safetyDir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(safetyDir, 0o750); err != nil {
		return nil, err
	}
	safety := filepath.Join(safetyDir, safetyPrefix+time.Now().Format("20060102-150405.000")+".db")
	if err := store.BackupTo(safety); err != nil {
		return nil, fmt.Errorf("恢复前备份当前数据失败，已取消恢复: %w", err)
	}
	res.SafetyBackup = safety
	pruneSafetyBackups(safetyDir, safetyPrefix)

	if err := store.RestoreFrom(dbPath); err != nil {
		return nil, fmt.Errorf("恢复数据库失败（当前数据没有改动）: %w", err)
	}

	// 放回附件（包括回收站里的）：已存在且大小相同的跳过，现有的其他文件保留
	for _, pair := range [][2]string{
		{filepath.Join(work, "uploads"), uploadDir},
		{filepath.Join(work, "trash", "uploads"), filepath.Join(dataDir, "trash", "uploads")},
	} {
		staged, target := pair[0], pair[1]
		fi, err := os.Stat(staged)
		if err != nil || !fi.IsDir() {
			continue
		}
		res.WithFiles = true
		err = filepath.WalkDir(staged, func(p string, de fs.DirEntry, err error) error {
			if err != nil || !de.Type().IsRegular() {
				return err
			}
			rel, _ := filepath.Rel(staged, p)
			dst := filepath.Join(target, rel)
			if fi, err := os.Stat(dst); err == nil {
				if sfi, err := de.Info(); err == nil && sfi.Size() == fi.Size() {
					return nil
				}
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			if err := os.Rename(p, dst); err != nil {
				// 不在同一个分区时退回到复制
				in, err := os.Open(p)
				if err != nil {
					return err
				}
				err = copyFile(in, dst)
				in.Close()
				if err != nil {
					return err
				}
			}
			res.FilesWritten++
			return nil
		})
		if err != nil {
			return res, fmt.Errorf("数据库已恢复，但写入附件时出错: %w", err)
		}
	}
	if err := store.reconcileTrash(uploadDir, filepath.Join(dataDir, "trash")); err != nil {
		return res, fmt.Errorf("数据库已恢复，但整理回收站时出错: %w", err)
	}
	if _, _, err := store.SyncAttachments(uploadDir); err != nil {
		return res, fmt.Errorf("数据库已恢复，但整理附件列表时出错: %w", err)
	}
	posts, drafts, pages, _ := store.Stats()
	res.Posts = posts + drafts + pages
	cats, _ := store.Categories()
	res.Categories = len(cats)
	files, _ := store.Attachments()
	res.Files = len(files)
	return res, nil
}

func copyFile(r io.Reader, dst string) error {
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// extractBackup 解开 tar.gz：只取 manifest.json、blog.db 和 uploads/ 下的普通文件，
// 拒绝绝对路径和 ..，限制总大小和文件数。
func extractBackup(r io.Reader, work string) (*backupManifest, error) {
	gz, err := gzip.NewReader(bufio.NewReaderSize(r, 1<<20))
	if err != nil {
		return nil, errNotBackup
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var m *backupManifest
	var total int64
	entries := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if entries == 0 {
				return nil, errNotBackup
			}
			return nil, fmt.Errorf("备份文件已损坏或不完整: %w", err)
		}
		entries++
		if entries > maxRestoreEntries {
			return nil, errors.New("备份里的文件太多")
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue // 目录、链接等一律忽略
		}
		name := path.Clean(strings.ReplaceAll(hdr.Name, "\\", "/"))
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			continue // 不允许写到解包目录以外
		}
		total += hdr.Size
		if total > maxExtractedBytes {
			return nil, errors.New("备份解压后太大")
		}
		var dst string
		switch {
		case name == "manifest.json":
			var mm backupManifest
			if err := json.NewDecoder(io.LimitReader(tr, 1<<20)).Decode(&mm); err == nil {
				if mm.App != "" && mm.App != "goblog" {
					return nil, errNotBackup
				}
				m = &mm
			}
			continue
		case name == "blog.db":
			dst = filepath.Join(work, "blog.db")
		case strings.HasPrefix(name, "uploads/") && len(name) > len("uploads/"),
			strings.HasPrefix(name, "trash/uploads/") && len(name) > len("trash/uploads/"):
			if strings.HasPrefix(path.Base(name), ".") {
				continue
			}
			dst = filepath.Join(work, filepath.FromSlash(name))
			if !strings.HasPrefix(dst, work+string(filepath.Separator)) {
				continue
			}
		default:
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if err := copyFile(io.LimitReader(tr, hdr.Size), dst); err != nil {
			return nil, err
		}
	}
	if entries == 0 {
		return nil, errNotBackup
	}
	return m, nil
}

// checkBackupDB 恢复前检查：是完整的 SQLite 数据库、是 GoBlog 的表结构、版本不比当前程序新。
// copyDatabase 复制一个没有在使用的数据库（包括还没合并进去的 -wal 内容）。
func copyDatabase(src, dst string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(src)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`VACUUM INTO ?`, dst); err != nil {
		return err
	}
	return os.Chmod(dst, 0o600)
}

func checkBackupDB(p string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(p)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	var ok string
	if err := db.QueryRow(`PRAGMA quick_check`).Scan(&ok); err != nil {
		return errors.New("备份里的数据库已损坏，无法读取")
	}
	if ok != "ok" {
		return fmt.Errorf("备份里的数据库已损坏（%s）", clip(ok, 60))
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN ('posts', 'settings')`).Scan(&n); err != nil || n != 2 {
		return errors.New("这个数据库不是 GoBlog 的数据库")
	}
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v > len(migrations) {
		return errors.New("这个备份来自更新版本的 GoBlog，请先升级程序再恢复")
	}
	return nil
}

func pruneSafetyBackups(dir, prefix string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), ".db") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for len(names) > keepSafetyBackups {
		os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}

// 恢复时保留当前值、不从备份覆盖的设置项。
// 自动备份的设置也保留（恢复旧备份不应该把定时备份关掉）。
var restoreKeepSettings = append([]string{"session_secret", "files_version", "files_last_change", "files_last_source"}, backupSettingKeys...)

// RestoreFrom 在一个事务里用另一个（已升级到当前版本的）数据库替换内容。
// 会话表不动，所以当前登录保持有效。
func (s *Store) RestoreFrom(p string) error {
	s.writeMu.Lock()
	err := s.restoreLocked(p)
	s.writeMu.Unlock()
	s.postsGen.Add(1)
	if err != nil {
		return err
	}
	return s.loadSettings()
}

func (s *Store) restoreLocked(p string) error {
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS bk`, p); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, `DETACH DATABASE bk`)

	cols := func(schema, table string) ([]string, error) {
		rows, err := conn.QueryContext(ctx, `SELECT name FROM `+schema+`.pragma_table_info(?)`, table)
		if err != nil {
			// 旧版 SQLite 不支持带库名的 pragma 函数
			rows, err = conn.QueryContext(ctx, `PRAGMA `+schema+`.table_info(`+table+`)`)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			var out []string
			for rows.Next() {
				var cid, notnull, pk int
				var name, typ string
				var def sql.NullString
				if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
					return nil, err
				}
				out = append(out, name)
			}
			return out, rows.Err()
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, err
			}
			out = append(out, name)
		}
		return out, rows.Err()
	}
	common := func(table string) (string, error) {
		a, err := cols("main", table)
		if err != nil {
			return "", err
		}
		b, err := cols("bk", table)
		if err != nil {
			return "", err
		}
		in := map[string]bool{}
		for _, c := range b {
			in[c] = true
		}
		var out []string
		for _, c := range a {
			if in[c] {
				out = append(out, `"`+c+`"`)
			}
		}
		if len(out) == 0 {
			return "", fmt.Errorf("备份里的 %s 表结构不对", table)
		}
		return strings.Join(out, ", "), nil
	}

	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()
	keep := `'` + strings.Join(restoreKeepSettings, `','`) + `'`
	stmts := []string{
		`PRAGMA defer_foreign_keys = ON`,
		`DELETE FROM main.comments`,
		`DELETE FROM main.revisions`,
		`DELETE FROM main.post_tags`,
		`DELETE FROM main.posts`,
		`DELETE FROM main.categories`,
		`DELETE FROM main.attachments`,
		`DELETE FROM main.settings WHERE key NOT IN (` + keep + `)`,
	}
	for _, t := range []string{"categories", "posts", "post_tags", "attachments", "comments", "revisions"} {
		c, err := common(t)
		if err != nil {
			return err
		}
		stmts = append(stmts, `INSERT INTO main.`+t+` (`+c+`) SELECT `+c+` FROM bk.`+t)
	}
	stmts = append(stmts,
		`INSERT INTO main.settings (key, value) SELECT key, value FROM bk.settings WHERE key NOT IN (`+keep+`)`,
		`DELETE FROM main.sqlite_sequence WHERE name IN ('posts', 'categories', 'attachments', 'comments', 'revisions')`,
		`INSERT INTO main.sqlite_sequence (name, seq) SELECT name, seq FROM bk.sqlite_sequence WHERE name IN ('posts', 'categories', 'attachments', 'comments', 'revisions')`,
	)
	for _, q := range stmts {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", strings.Fields(q)[0], err)
		}
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return err
	}
	done = true
	return nil
}
