package main

import (
	"database/sql"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Attachment 是一个上传的附件（文件保存在 uploads/ 下，数据库记录原始文件名等信息）。
type Attachment struct {
	ID        int
	Path      string // 相对 uploads/ 的路径，例如 2026/11/3fa9c1d2e4b5a6f7.pdf
	Name      string // 上传时的原始文件名
	Size      int64
	Mime      string
	CreatedAt time.Time
	DeletedAt time.Time // 移到回收站的时间
	SHA256    string    // 文件内容的哈希（小写十六进制），旧文件在后台补算
	Private   bool      // 非公开：登录后才能打开
	Refs      int       // 引用它的文章数（不含回收站里的文章）
}

func (a Attachment) URL() string  { return "/uploads/" + a.Path }
func (a Attachment) Ext() string  { return fileExt(a.Path) }
func (a Attachment) Kind() string { return fileKind(a.Ext()) }

var ErrAttachmentNotFound = errors.New("附件不存在")

// ---------- 文件类型 ----------

func fileExt(name string) string {
	e := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	if len(e) > 10 || strings.IndexFunc(e, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }) >= 0 {
		return ""
	}
	return e
}

var kindByExt = func() map[string]string {
	m := map[string]string{}
	add := func(kind string, exts ...string) {
		for _, e := range exts {
			m[e] = kind
		}
	}
	add("pdf", "pdf")
	add("doc", "doc", "docx", "odt", "rtf", "wps", "pages")
	add("sheet", "xls", "xlsx", "csv", "ods", "et", "numbers", "tsv")
	add("slide", "ppt", "pptx", "odp", "key", "dps")
	add("archive", "zip", "rar", "7z", "tar", "gz", "tgz", "bz2", "xz", "zst", "lz", "cab")
	add("image", "jpg", "jpeg", "png", "gif", "webp", "avif", "bmp", "ico", "svg", "heic", "heif", "tif", "tiff", "psd")
	add("video", "mp4", "mov", "mkv", "webm", "avi", "m4v", "flv", "wmv", "ts", "3gp")
	add("audio", "mp3", "wav", "flac", "aac", "ogg", "m4a", "wma", "opus", "ape")
	add("code", "js", "ts", "go", "py", "java", "c", "h", "cpp", "hpp", "cs", "rs", "php", "rb", "sh", "bat", "ps1",
		"html", "htm", "css", "json", "xml", "yaml", "yml", "toml", "sql", "kt", "swift", "lua", "vue", "jsx", "tsx", "dart")
	add("text", "txt", "md", "log", "ini", "conf", "cfg", "env")
	add("book", "epub", "mobi", "azw3", "djvu")
	add("app", "apk", "ipa", "exe", "msi", "dmg", "deb", "rpm", "appimage", "pkg", "hap")
	add("disk", "iso", "img", "vhd", "vmdk", "qcow2")
	add("font", "ttf", "otf", "woff", "woff2")
	add("torrent", "torrent")
	return m
}()

var kindLabel = map[string]string{
	"pdf": "PDF 文档", "doc": "文档", "sheet": "表格", "slide": "演示文稿", "archive": "压缩包", "image": "图片",
	"video": "视频", "audio": "音频", "code": "代码", "text": "文本", "book": "电子书", "app": "安装包",
	"disk": "镜像", "font": "字体", "torrent": "种子", "other": "文件",
}

func fileKind(ext string) string {
	if k, ok := kindByExt[ext]; ok {
		return k
	}
	return "other"
}

func kindName(kind string) string { return kindLabel[kind] }

// 筛选用的大类
func fileGroup(kind string) string {
	switch kind {
	case "image":
		return "image"
	case "pdf", "doc", "sheet", "slide", "text", "book":
		return "doc"
	case "video", "audio":
		return "media"
	case "archive", "disk":
		return "archive"
	}
	return "other"
}

// 浏览器里可以直接打开查看的类型；其他一律作为下载（防止上传的 HTML/SVG 在本站执行脚本）
var inlineExts = map[string]bool{
	"jpg": true, "jpeg": true, "png": true, "gif": true, "webp": true, "avif": true, "bmp": true, "ico": true,
	"mp4": true, "webm": true, "mov": true, "m4v": true, "mp3": true, "wav": true, "ogg": true, "m4a": true,
	"flac": true, "aac": true, "opus": true, "pdf": true, "txt": true,
}

// 在文章里以 <img> 显示的图片类型（svg 放在 <img> 里不会执行脚本，是安全的）
var imageExts = map[string]bool{"jpg": true, "jpeg": true, "png": true, "gif": true, "webp": true, "avif": true, "bmp": true, "svg": true, "ico": true}

func isImageExt(ext string) bool { return imageExts[ext] }

func mimeOf(ext string) string {
	if ext == "" {
		return "application/octet-stream"
	}
	if t := mime.TypeByExtension("." + ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

// humanSize 把字节数转成 12.3 MB 这样的形式。
func humanSize(n int64) string {
	const k = 1024
	switch {
	case n < k:
		return strconv.FormatInt(n, 10) + " B"
	case n < k*k:
		return fmt.Sprintf("%.1f KB", float64(n)/k)
	case n < k*k*k:
		return fmt.Sprintf("%.1f MB", float64(n)/(k*k))
	}
	return fmt.Sprintf("%.2f GB", float64(n)/(k*k*k))
}

// cleanFileName 去掉路径、控制字符，限制长度，作为下载时显示的文件名。
func cleanFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '"' || r == '/' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		name = "file"
	}
	if utf8.RuneCountInString(name) > 120 {
		ext := path.Ext(name)
		if utf8.RuneCountInString(ext) > 12 {
			ext = ""
		}
		base := []rune(strings.TrimSuffix(name, ext))
		name = string(base[:120-utf8.RuneCountInString(ext)]) + ext
	}
	return name
}

// ---------- 文件图标（内联 SVG：带折角的文件 + 彩色标签 + 类型小图案） ----------

var kindGlyph = map[string]string{
	"pdf":     `<path class="fi-g" d="M12 15h16M12 20h16M12 25h10"/>`,
	"doc":     `<path class="fi-g" d="M12 15h16M12 20h16M12 25h16M12 30h9"/>`,
	"text":    `<path class="fi-g" d="M12 15h16M12 20h12M12 25h16"/>`,
	"sheet":   `<path class="fi-g" d="M11 14h18v16H11zM11 19.5h18M11 25h18M17 14v16M23 14v16"/>`,
	"slide":   `<path class="fi-g" d="M11 14h18v12H11zM16 22v-3M20 22v-5M24 22v-2M20 26v4"/>`,
	"archive": `<path class="fi-g" d="M20 4v4M17 8h3M20 10h3M17 12h3M20 14h3M17 16h3"/><rect class="fi-g" x="16.5" y="19" width="7" height="9" rx="1.5"/>`,
	"image":   `<path class="fi-g" d="M11 30l6-8 4 5 3-3 5 6zM25 17.5a2 2 0 1 0 0.01 0"/>`,
	"video":   `<path class="fi-f" d="M16 15v14l11-7z"/>`,
	"audio":   `<path class="fi-g" d="M18 28V15l9-2v12"/><circle class="fi-f" cx="15.5" cy="28" r="2.6"/><circle class="fi-f" cx="24.5" cy="25.5" r="2.6"/>`,
	"code":    `<path class="fi-g" d="M16 17l-4 5 4 5M24 17l4 5-4 5M21.5 15.5l-3 13"/>`,
	"book":    `<path class="fi-g" d="M12 15c3-1.5 6-1.5 8 0 2-1.5 5-1.5 8 0v14c-3-1.5-6-1.5-8 0-2-1.5-5-1.5-8 0zM20 15v14"/>`,
	"app":     `<rect class="fi-g" x="12" y="14" width="16" height="16" rx="4"/><path class="fi-g" d="M20 18v7M17 22.5l3 3 3-3"/>`,
	"disk":    `<circle class="fi-g" cx="20" cy="22" r="8"/><circle class="fi-f" cx="20" cy="22" r="2"/>`,
	"font":    `<text class="fi-t" x="20" y="27.5" text-anchor="middle">Aa</text>`,
	"torrent": `<path class="fi-g" d="M20 13v10M15.5 19l4.5 4.5 4.5-4.5M14 29h12"/>`,
	"other":   ``,
}

// fileIconSVG 返回某种后缀的文件图标。
func fileIconSVG(ext string) string {
	kind := fileKind(ext)
	label := strings.ToUpper(ext)
	if label == "" {
		label = "FILE"
	}
	if len(label) > 4 {
		label = label[:4]
	}
	fs := "9"
	if len(label) == 4 {
		fs = "7.5"
	}
	return `<svg class="ficon" data-k="` + kind + `" viewBox="0 0 40 48" width="40" height="48" aria-hidden="true">` +
		`<path class="fi-page" d="M7 1.5h19l11 11V44a2.5 2.5 0 0 1-2.5 2.5h-27A2.5 2.5 0 0 1 5 44V4a2.5 2.5 0 0 1 2-2.5z"/>` +
		`<path class="fi-fold" d="M26 1.5V10a2.5 2.5 0 0 0 2.5 2.5H37"/>` +
		kindGlyph[kind] +
		`<rect class="fi-band" x="5" y="34" width="32" height="12.5" rx="0"/>` +
		`<text class="fi-label" x="21" y="43.3" text-anchor="middle" font-size="` + fs + `">` + html.EscapeString(label) + `</text></svg>`
}

// ---------- 数据库 ----------

const attCols = `a.id, a.path, a.name, a.size, a.mime, a.created_at, a.deleted_at, a.sha256, a.private`

func scanAttachment(sc interface{ Scan(...any) error }, withRefs bool) (Attachment, error) {
	var a Attachment
	var created, deleted int64
	dest := []any{&a.ID, &a.Path, &a.Name, &a.Size, &a.Mime, &created, &deleted, &a.SHA256, &a.Private}
	if withRefs {
		dest = append(dest, &a.Refs)
	}
	err := sc.Scan(dest...)
	a.CreatedAt = time.Unix(created, 0)
	if deleted > 0 {
		a.DeletedAt = time.Unix(deleted, 0)
	}
	return a, err
}

// 引用数：正文里出现了这个附件地址的文章数
const attRefs = `(SELECT COUNT(*) FROM posts p WHERE p.deleted_at = 0 AND instr(p.content, '/uploads/' || a.path) > 0)`

func (s *Store) AddAttachment(a Attachment) (Attachment, error) {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(`INSERT INTO attachments (path, name, size, mime, created_at, sha256) VALUES (?, ?, ?, ?, ?, ?)`,
		a.Path, a.Name, a.Size, a.Mime, a.CreatedAt.Unix(), a.SHA256)
	if err != nil {
		return a, err
	}
	id, _ := res.LastInsertId()
	a.ID = int(id)
	return a, nil
}

// Attachments 返回所有附件，新上传的在前。
func (s *Store) Attachments() ([]Attachment, error) {
	// 引用数一次算好：对每个附件都去搜一遍全部正文的话，文章多了会很慢
	refs, err := s.uploadRefCounts()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT ` + attCols + ` FROM attachments a WHERE a.deleted_at = 0 ORDER BY a.created_at DESC, a.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attachment
	for rows.Next() {
		a, err := scanAttachment(rows, false)
		if err != nil {
			return nil, err
		}
		a.Refs = refs[a.Path]
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) attachmentWhere(where string, arg any) (Attachment, error) {
	a, err := scanAttachment(s.db.QueryRow(`SELECT `+attCols+`, `+attRefs+` FROM attachments a WHERE `+where, arg), true)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrAttachmentNotFound
	}
	return a, err
}

func (s *Store) AttachmentByID(id int) (Attachment, error) {
	return s.attachmentWhere("a.id = ? AND a.deleted_at = 0", id)
}
func (s *Store) AttachmentByPath(p string) (Attachment, error) {
	return s.attachmentWhere("a.path = ? AND a.deleted_at = 0", strings.TrimPrefix(p, "/uploads/"))
}

// attachmentName 返回附件的原始文件名。每次打开附件都会用到，所以不统计引用数。
func (s *Store) attachmentName(p string) (string, error) {
	var name string
	err := s.db.QueryRow(`SELECT name FROM attachments WHERE path = ? AND deleted_at = 0`, p).Scan(&name)
	return name, err
}

// attachmentStates 返回所有附件的路径，以及是不是在回收站里。
func (s *Store) attachmentStates() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT path, deleted_at > 0 FROM attachments`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var p string
		var trashed bool
		if err := rows.Scan(&p, &trashed); err != nil {
			return nil, err
		}
		out[p] = trashed
	}
	return out, rows.Err()
}

// DeleteAttachment 删除附件的记录和文件。
func (s *Store) DeleteAttachment(uploadDir string, id int) (Attachment, error) {
	a, err := s.AttachmentByID(id)
	if err != nil {
		return a, err
	}
	s.writeMu.Lock()
	_, err = s.db.Exec(`DELETE FROM attachments WHERE id = ?`, id)
	s.writeMu.Unlock()
	if err != nil {
		return a, err
	}
	if err := os.Remove(filepath.Join(uploadDir, filepath.FromSlash(a.Path))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return a, fmt.Errorf("记录已删除，但删除文件失败: %w", err)
	}
	return a, nil
}

// SyncAttachments 让数据库和 uploads 目录保持一致：登记目录里还没有记录的文件
// （例如旧版本上传的图片），删除文件已经不存在的记录。头像目录不算附件。
func (s *Store) SyncAttachments(uploadDir string) (added, removed int, err error) {
	known := map[string]int{}
	rows, err := s.db.Query(`SELECT id, path, deleted_at FROM attachments`)
	if err != nil {
		return 0, 0, err
	}
	trashed := map[string]bool{}
	for rows.Next() {
		var id int
		var p string
		var del int64
		if err := rows.Scan(&id, &p, &del); err != nil {
			rows.Close()
			return 0, 0, err
		}
		known[p] = id
		trashed[p] = del > 0
	}
	rows.Close()

	seen := map[string]bool{}
	err = filepath.WalkDir(uploadDir, func(fp string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, _ := filepath.Rel(uploadDir, fp)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "avatar" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		seen[rel] = true
		if _, ok := known[rel]; ok {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if _, err := s.AddAttachment(Attachment{Path: rel, Name: d.Name(), Size: info.Size(),
			Mime: mimeOf(fileExt(rel)), CreatedAt: info.ModTime()}); err != nil {
			return err
		}
		added++
		return nil
	})
	if err != nil {
		return added, 0, err
	}
	for p, id := range known {
		if !seen[p] && !trashed[p] { // 回收站里的文件不在 uploads 目录，不算丢失
			s.writeMu.Lock()
			_, err := s.db.Exec(`DELETE FROM attachments WHERE id = ?`, id)
			s.writeMu.Unlock()
			if err != nil {
				return added, removed, err
			}
			removed++
		}
	}
	return added, removed, nil
}

// ---------- 变更通知（命令行修改后，网页端据此实时刷新） ----------

// FilesVersion 返回附件列表的版本号和最近一次变更说明。
func (s *Store) FilesVersion() (int, string, string) {
	v, _ := getSetting(s.db, "files_version")
	msg, _ := getSetting(s.db, "files_last_change")
	src, _ := getSetting(s.db, "files_last_source")
	n, _ := strconv.Atoi(v)
	return n, msg, src
}

// BumpFiles 记录一次附件变更（source 为 web 或 cli）。
func (s *Store) BumpFiles(source, msg string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO settings (key, value) VALUES ('files_version', '1')
		ON CONFLICT(key) DO UPDATE SET value = CAST(CAST(value AS INTEGER) + 1 AS TEXT)`); err != nil {
		return err
	}
	if err := setSetting(tx, "files_last_change", msg); err != nil {
		return err
	}
	if err := setSetting(tx, "files_last_source", source); err != nil {
		return err
	}
	return tx.Commit()
}
