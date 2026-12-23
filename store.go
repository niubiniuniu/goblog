package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// renderVersion 变化时，启动时会用新的 Markdown 渲染器重新生成所有文章的 HTML。
const renderVersion = "5"

// Post 是一篇文章或一个独立页面。
type Post struct {
	ID      int
	Slug    string
	Title   string
	Content string // Markdown 原文
	HTML    string // 渲染好的 HTML（保存时生成）
	Summary string // 纯文本摘要（保存时生成）
	Tags    []string
	Draft   bool
	IsPage  bool
	// 分类：CategoryID 为 0 表示未分类
	CategoryID   int
	CategoryName string
	CreatedAt    time.Time // 发布时间（可在编辑页修改）
	UpdatedAt    time.Time // 最后保存时间
	EditedAt     time.Time // 发布后最后一次修改内容的时间；从未修改过为零值
	DeletedAt    time.Time // 移到回收站的时间；不在回收站为零值
	Private      bool      // 非公开：只有登录后才能看到
	CommentsOff  bool      // 关闭了这篇文章的评论
	CommentCount int       // 已通过的评论数
}

// Edited 表示文章发布后改过内容。
func (p Post) Edited() bool { return !p.EditedAt.IsZero() }

// Settings 是站点的公开设置。
type Settings struct {
	Title        string
	Subtitle     string
	Author       string
	BaseURL      string
	Footer       string
	PostsPerPage int
	Avatar       string // 头像图片地址（/uploads/avatar/...），为空时显示站名首字
	// 评论：off 关闭；review 审核后显示；open 直接显示
	CommentMode   string
	CommentNotify bool // 有新评论时发邮件给博主
}

var ErrNotFound = errors.New("not found")

// Store 基于 SQLite 存储所有数据（文章、标签、站点设置、会话密钥）。
type Store struct {
	custom   *CustomCode  // 自定义 CSS / JavaScript
	postsGen atomic.Int64 // 文章有变动就加一，用于刷新“仅非公开文章引用的附件”缓存
	db       *sql.DB
	path     string
	writeMu  sync.Mutex // 串行化写操作，避免 SQLITE_BUSY

	mu       sync.RWMutex
	settings Settings
}

func defaultSettings() Settings {
	return Settings{Title: "我的博客", Subtitle: "记录与分享", Author: "博主", PostsPerPage: 10, CommentMode: "review", CommentNotify: true}
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func sqliteDSN(path string) string {
	p := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(filepath.ToSlash(path))
	return "file:" + p + "?" + strings.Join([]string{
		"_pragma=busy_timeout(10000)",
		"_pragma=journal_mode(WAL)",
		"_pragma=synchronous(NORMAL)",
		"_pragma=foreign_keys(1)",
		"_txlock=immediate",
	}, "&")
}

// OpenStore 打开（必要时创建）数据目录下的 blog.db。
// 如果发现旧版本留下的 blog.json，会自动导入。
func OpenStore(dir string) (*Store, error) { return openStore(dir, true) }

// openStore 的 keepOld 表示升级旧数据库之前先留一份备份。
func openStore(dir string, keepOld bool) (*Store, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "blog.db")
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	db.SetConnMaxIdleTime(10 * time.Minute)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("打开数据库 %s 失败: %w", path, err)
	}
	// 里面有登录会话和非公开文章，只允许运行博客的用户读
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if fi, err := os.Stat(path + suffix); err == nil && fi.Mode().Perm()&0o077 != 0 {
			_ = os.Chmod(path+suffix, 0o600)
		}
	}
	s := &Store{db: db, path: path}
	if err := s.checkSchema(dir); err != nil {
		db.Close()
		return nil, err
	}
	if keepOld {
		if err := s.backupBeforeUpgrade(dir); err != nil {
			db.Close()
			return nil, fmt.Errorf("升级数据库前自动备份失败，没有升级（请检查磁盘空间和目录权限）: %w", err)
		}
	}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化数据库失败: %w", err)
	}
	if err := s.importLegacyJSON(dir); err != nil {
		db.Close()
		return nil, fmt.Errorf("导入旧数据 blog.json 失败: %w", err)
	}
	if err := s.loadSettings(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.rerenderIfNeeded(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// ---------- 建表与迁移 ----------

var migrations = []string{
	// v1
	`CREATE TABLE settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	CREATE TABLE posts (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		slug       TEXT    NOT NULL UNIQUE,
		title      TEXT    NOT NULL,
		content    TEXT    NOT NULL DEFAULT '',
		html       TEXT    NOT NULL DEFAULT '',
		summary    TEXT    NOT NULL DEFAULT '',
		draft      INTEGER NOT NULL DEFAULT 0,
		is_page    INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX idx_posts_list ON posts (draft, is_page, created_at DESC, id DESC);
	CREATE TABLE post_tags (
		post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
		tag     TEXT    NOT NULL,
		pos     INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (post_id, tag)
	);
	CREATE INDEX idx_post_tags_tag ON post_tags (tag);`,
	// v2：文章分类、服务端会话（登录设备管理）
	`CREATE TABLE categories (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		name       TEXT    NOT NULL UNIQUE COLLATE NOCASE,
		created_at INTEGER NOT NULL
	);
	ALTER TABLE posts ADD COLUMN category_id INTEGER REFERENCES categories(id) ON DELETE SET NULL;
	CREATE INDEX idx_posts_category ON posts (category_id);
	CREATE TABLE sessions (
		id         TEXT    PRIMARY KEY,
		email      TEXT    NOT NULL,
		persistent INTEGER NOT NULL DEFAULT 1,
		created_at INTEGER NOT NULL,
		last_seen  INTEGER NOT NULL,
		expires    INTEGER NOT NULL,
		ip         TEXT    NOT NULL DEFAULT '',
		user_agent TEXT    NOT NULL DEFAULT ''
	);
	CREATE INDEX idx_sessions_email ON sessions (email);
	CREATE INDEX idx_sessions_expires ON sessions (expires);`,
	// v3：附件管理
	`CREATE TABLE attachments (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		path       TEXT    NOT NULL UNIQUE,
		name       TEXT    NOT NULL,
		size       INTEGER NOT NULL,
		mime       TEXT    NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL
	);
	CREATE INDEX idx_attachments_created ON attachments (created_at);`,
	// v4：编辑时间。旧数据按“保存时间比发布时间晚 10 分钟以上”估算为改过。
	`ALTER TABLE posts ADD COLUMN edited_at INTEGER NOT NULL DEFAULT 0;
	UPDATE posts SET edited_at = updated_at WHERE draft = 0 AND updated_at - created_at > 600;`,
	// v5：回收站
	`ALTER TABLE posts ADD COLUMN deleted_at INTEGER NOT NULL DEFAULT 0;
	CREATE INDEX idx_posts_deleted ON posts (deleted_at);
	ALTER TABLE attachments ADD COLUMN deleted_at INTEGER NOT NULL DEFAULT 0;
	CREATE INDEX idx_attachments_deleted ON attachments (deleted_at);`,
	// v6：非公开文章
	`ALTER TABLE posts ADD COLUMN private INTEGER NOT NULL DEFAULT 0;`,
	// v7：评论
	`ALTER TABLE posts ADD COLUMN allow_comments INTEGER NOT NULL DEFAULT 1;
	CREATE TABLE comments (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		post_id    INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
		parent_id  INTEGER NOT NULL DEFAULT 0,
		reply_to   TEXT NOT NULL DEFAULT '',
		name       TEXT NOT NULL,
		email      TEXT NOT NULL DEFAULT '',
		url        TEXT NOT NULL DEFAULT '',
		content    TEXT NOT NULL,
		status     INTEGER NOT NULL DEFAULT 0,
		is_admin   INTEGER NOT NULL DEFAULT 0,
		ip         TEXT NOT NULL DEFAULT '',
		ua         TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL
	);
	CREATE INDEX idx_comments_post ON comments (post_id, status, created_at);
	CREATE INDEX idx_comments_status ON comments (status, created_at);`,
	// v8：附件内容的 SHA-256，用来识别重复文件（秒传）
	`ALTER TABLE attachments ADD COLUMN sha256 TEXT NOT NULL DEFAULT '';
	CREATE INDEX idx_attachments_sha ON attachments (sha256, size);`,
	// v9：附件可以单独设为非公开（登录后才能打开）
	`ALTER TABLE attachments ADD COLUMN private INTEGER NOT NULL DEFAULT 0;`,
	// v10：文章历史记录
	`CREATE TABLE revisions (
		id       INTEGER PRIMARY KEY AUTOINCREMENT,
		post_id  INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
		seq      INTEGER NOT NULL,
		title    TEXT    NOT NULL,
		content  TEXT    NOT NULL,
		tags     TEXT    NOT NULL DEFAULT '',
		saved_at INTEGER NOT NULL,
		added    INTEGER NOT NULL DEFAULT 0,
		removed  INTEGER NOT NULL DEFAULT 0,
		from_seq INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX idx_revisions_post ON revisions (post_id, id);`,
	// v11：通行密钥
	`CREATE TABLE passkeys (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		cred_id     BLOB    NOT NULL UNIQUE,
		email       TEXT    NOT NULL,
		user_handle BLOB    NOT NULL,
		rp_id       TEXT    NOT NULL,
		public_key  BLOB    NOT NULL,
		sign_count  INTEGER NOT NULL DEFAULT 0,
		name        TEXT    NOT NULL,
		synced      INTEGER NOT NULL DEFAULT 0,
		transports  TEXT    NOT NULL DEFAULT '',
		created_at  INTEGER NOT NULL,
		last_used   INTEGER NOT NULL DEFAULT 0
	);`,
}

// backupBeforeUpgrade 新版程序第一次打开旧数据库时，先把旧数据库存一份到 backups/，
// 升级出了问题可以恢复回来。新建的数据库、不需要升级的都跳过。
func (s *Store) backupBeforeUpgrade(dir string) error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v == 0 || v >= len(migrations) {
		return nil
	}
	bdir := backupsDir(dir)
	if err := os.MkdirAll(bdir, 0o750); err != nil {
		return err
	}
	dst := filepath.Join(bdir, upgradePrefix+time.Now().Format("20060102-150405.000")+".db")
	if err := s.BackupTo(dst); err != nil {
		os.Remove(dst)
		return err
	}
	pruneSafetyBackups(bdir, upgradePrefix)
	log.Printf("数据库需要从 v%d 升级到 v%d，已先备份到 %s", v, len(migrations), dst)
	return nil
}

func (s *Store) migrate() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for v < len(migrations) {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("迁移到 v%d: %w", v+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		v++
	}
	return nil
}

// ---------- 设置（键值表） ----------

func getSetting(q interface {
	QueryRow(string, ...any) *sql.Row
}, key string) (string, error) {
	var v string
	err := q.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func setSetting(e interface {
	Exec(string, ...any) (sql.Result, error)
}, key, value string) error {
	_, err := e.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Store) loadSettings() error {
	rows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		m[k] = v
	}
	if err := rows.Err(); err != nil {
		return err
	}
	st := defaultSettings()
	if _, ok := m["title"]; ok {
		st.Title, st.Subtitle, st.Author = m["title"], m["subtitle"], m["author"]
		st.BaseURL, st.Footer = m["base_url"], m["footer"]
		st.PostsPerPage, _ = strconv.Atoi(m["posts_per_page"])
	}
	st.Avatar = m["avatar"]
	if v := m["comment_mode"]; v == "off" || v == "review" || v == "open" {
		st.CommentMode = v
	}
	if v, ok := m["comment_notify"]; ok {
		st.CommentNotify = v == "1"
	}
	if st.PostsPerPage <= 0 || st.PostsPerPage > 100 {
		st.PostsPerPage = 10
	}
	custom := parseCustomCode(m["custom_css"], m["custom_js"])
	s.mu.Lock()
	s.settings = st
	s.custom = custom
	s.mu.Unlock()
	if m["session_secret"] == "" {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		return setSetting(s.db, "session_secret", randomHex(32))
	}
	return nil
}

func (s *Store) Settings() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

func (s *Store) UpdateSettings(st Settings) error {
	if st.PostsPerPage <= 0 || st.PostsPerPage > 100 {
		st.PostsPerPage = 10
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range map[string]string{
		"title": st.Title, "subtitle": st.Subtitle, "author": st.Author,
		"base_url": st.BaseURL, "footer": st.Footer, "posts_per_page": strconv.Itoa(st.PostsPerPage),
		"avatar": st.Avatar, "comment_mode": st.CommentMode, "comment_notify": boolStr(st.CommentNotify),
	} {
		if err := setSetting(tx, k, v); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.mu.Lock()
	s.settings = st
	s.mu.Unlock()
	return nil
}

// ---------- 会话密钥 ----------

// RotateSessionSecret 更换会话密钥，让所有已登录的设备下线。
func (s *Store) RotateSessionSecret() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return setSetting(s.db, "session_secret", randomHex(32))
}

// SessionSecret 返回会话签名密钥；读取失败时返回 nil，调用方必须视为未登录。
func (s *Store) SessionSecret() []byte {
	v, err := getSetting(s.db, "session_secret")
	if err != nil || len(v) < 32 {
		return nil
	}
	return []byte(v)
}

// ---------- 文章查询 ----------

// Kind 表示查询的内容类型。
type Kind int

const (
	KindPosts Kind = iota // 只要普通文章
	KindPages             // 只要独立页面
	KindAll               // 全部
)

// ListQuery 描述一次文章列表查询。
type ListQuery struct {
	Kind        Kind
	Drafts      bool   // 是否包含草稿
	Tag         string // 按标签筛选
	Search      string // 标题/正文关键字
	CategoryID  int    // 按分类筛选（0 表示不筛选）
	ShowPrivate bool   // 是否包含非公开文章（登录后才为 true）
	Limit       int    // 0 表示不限
	Offset      int
	WithContent bool // 是否读取正文和 HTML（列表页不需要，省内存）
}

// 文章查询都带上分类名（posts 表别名 p，categories 表别名 c）
const postCols = `p.id, p.slug, p.title, p.summary, p.draft, p.is_page, p.created_at, p.updated_at, p.edited_at, p.deleted_at, p.private, p.allow_comments,
	(SELECT COUNT(*) FROM comments cm WHERE cm.post_id = p.id AND cm.status = 1),
	COALESCE(p.category_id, 0), COALESCE(c.name, '')`
const postFrom = ` FROM posts p LEFT JOIN categories c ON c.id = p.category_id`

func scanPost(sc interface{ Scan(...any) error }, withContent bool) (Post, error) {
	var p Post
	var created, updated, edited, deleted int64
	var allowComments bool
	dest := []any{&p.ID, &p.Slug, &p.Title, &p.Summary, &p.Draft, &p.IsPage, &created, &updated, &edited, &deleted, &p.Private, &allowComments, &p.CommentCount, &p.CategoryID, &p.CategoryName}
	if withContent {
		dest = append(dest, &p.Content, &p.HTML)
	}
	if err := sc.Scan(dest...); err != nil {
		return p, err
	}
	p.CreatedAt = time.Unix(created, 0)
	p.UpdatedAt = time.Unix(updated, 0)
	if edited > 0 {
		p.EditedAt = time.Unix(edited, 0)
	}
	if deleted > 0 {
		p.DeletedAt = time.Unix(deleted, 0)
	}
	p.CommentsOff = !allowComments
	return p, nil
}

func (q ListQuery) where() (string, []any) {
	conds := []string{"p.deleted_at = 0"} // 回收站里的不列出
	if !q.ShowPrivate {
		conds = append(conds, "p.private = 0")
	}
	var args []any
	switch q.Kind {
	case KindPosts:
		conds = append(conds, "p.is_page = 0")
	case KindPages:
		conds = append(conds, "p.is_page = 1")
	}
	if !q.Drafts {
		conds = append(conds, "p.draft = 0")
	}
	if q.Tag != "" {
		conds = append(conds, "p.id IN (SELECT post_id FROM post_tags WHERE tag = ?)")
		args = append(args, q.Tag)
	}
	if q.CategoryID > 0 {
		conds = append(conds, "p.category_id = ?")
		args = append(args, q.CategoryID)
	}
	if q.Search != "" {
		// lower() 只处理 ASCII，正好满足英文不区分大小写、中文原样匹配
		conds = append(conds, "(instr(lower(p.title), ?) > 0 OR instr(lower(p.content), ?) > 0)")
		kw := strings.ToLower(q.Search)
		args = append(args, kw, kw)
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// List 按发布时间从新到旧返回文章，以及满足条件的总数。
func (s *Store) List(q ListQuery) ([]Post, int, error) {
	where, args := q.where()
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM posts p`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	cols := postCols
	if q.WithContent {
		cols += ", p.content, p.html"
	}
	query := `SELECT ` + cols + postFrom + where + ` ORDER BY p.created_at DESC, p.id DESC`
	if q.Limit > 0 {
		query += fmt.Sprintf(" LIMIT %d OFFSET %d", q.Limit, q.Offset)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	var posts []Post
	for rows.Next() {
		p, err := scanPost(rows, q.WithContent)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		posts = append(posts, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return posts, total, s.attachTags(posts)
}

func (s *Store) attachTags(posts []Post) error {
	if len(posts) == 0 {
		return nil
	}
	idx := make(map[int]int, len(posts))
	ph := make([]string, len(posts))
	args := make([]any, len(posts))
	for i, p := range posts {
		idx[p.ID] = i
		ph[i] = "?"
		args[i] = p.ID
	}
	rows, err := s.db.Query(`SELECT post_id, tag FROM post_tags WHERE post_id IN (`+strings.Join(ph, ",")+`) ORDER BY post_id, pos`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var tag string
		if err := rows.Scan(&id, &tag); err != nil {
			return err
		}
		if i, ok := idx[id]; ok {
			posts[i].Tags = append(posts[i].Tags, tag)
		}
	}
	return rows.Err()
}

func (s *Store) getOne(where string, args ...any) (Post, error) {
	row := s.db.QueryRow(`SELECT `+postCols+`, p.content, p.html`+postFrom+` WHERE `+where, args...)
	p, err := scanPost(row, true)
	if errors.Is(err, sql.ErrNoRows) {
		return Post{}, ErrNotFound
	}
	if err != nil {
		return Post{}, err
	}
	one := []Post{p}
	err = s.attachTags(one)
	return one[0], err
}

func (s *Store) PostBySlug(slug string) (Post, error) {
	return s.getOne(`p.slug = ? AND p.deleted_at = 0`, slug)
}
func (s *Store) PostByID(id int) (Post, error) { return s.getOne(`p.id = ? AND p.deleted_at = 0`, id) }

// Neighbors 返回已发布文章中，比 p 更早（older）和更新（newer）的相邻文章。
func (s *Store) Neighbors(p Post, showPrivate bool) (older, newer *Post, err error) {
	t := p.CreatedAt.Unix()
	priv := " AND p.private = 0"
	if showPrivate {
		priv = ""
	}
	one := func(cond, order string) (*Post, error) {
		row := s.db.QueryRow(`SELECT `+postCols+postFrom+` WHERE p.draft = 0 AND p.is_page = 0 AND p.deleted_at = 0`+priv+` AND `+cond+` ORDER BY `+order+` LIMIT 1`, t, t, p.ID)
		n, err := scanPost(row, false)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &n, nil
	}
	if older, err = one(`(p.created_at < ? OR (p.created_at = ? AND p.id < ?))`, `p.created_at DESC, p.id DESC`); err != nil {
		return
	}
	newer, err = one(`(p.created_at > ? OR (p.created_at = ? AND p.id > ?))`, `p.created_at ASC, p.id ASC`)
	return
}

// TagCount 是一个标签及其已发布文章数。
type TagCount struct {
	Name  string
	Count int
}

func (s *Store) TagCounts(showPrivate bool) ([]TagCount, error) {
	priv := " AND p.private = 0"
	if showPrivate {
		priv = ""
	}
	rows, err := s.db.Query(`SELECT t.tag, COUNT(*) AS n FROM post_tags t
		JOIN posts p ON p.id = t.post_id
		WHERE p.draft = 0 AND p.is_page = 0 AND p.deleted_at = 0` + priv + `
		GROUP BY t.tag ORDER BY n DESC, t.tag`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TagCount
	for rows.Next() {
		var t TagCount
		if err := rows.Scan(&t.Name, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Stats 返回已发布文章、草稿、独立页面的数量。
func (s *Store) Stats() (posts, drafts, pages int, err error) {
	err = s.db.QueryRow(`SELECT
		COALESCE(SUM(CASE WHEN draft = 0 AND is_page = 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN draft = 1 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN draft = 0 AND is_page = 1 THEN 1 ELSE 0 END), 0)
		FROM posts WHERE deleted_at = 0`).Scan(&posts, &drafts, &pages)
	return
}

// ---------- 文章写入 ----------

func renderPost(content string) (htmlStr, summary string) {
	htmlStr = RenderMarkdown(content)
	return htmlStr, plainSummary(htmlStr, 160)
}

func uniqueSlug(tx *sql.Tx, base string, id int) (string, error) {
	slug := base
	for n := 2; ; n++ {
		var x int
		err := tx.QueryRow(`SELECT 1 FROM posts WHERE slug = ? AND id <> ?`, slug, id).Scan(&x)
		if errors.Is(err, sql.ErrNoRows) {
			return slug, nil
		}
		if err != nil {
			return "", err
		}
		slug = fmt.Sprintf("%s-%d", base, n)
	}
}

// SavePost 新建（ID 为 0）或更新文章，返回保存后的结果。
func (s *Store) SavePost(in Post) (Post, error) { return s.savePost(in, 0, "") }

// SavePostIf 只在文章还是 baseRev 那个样子时保存，否则返回 *ConflictError。baseRev 为空时不检查。
func (s *Store) SavePostIf(in Post, baseRev string) (Post, error) { return s.savePost(in, 0, baseRev) }

// savePost 保存文章并记录历史版本。fromSeq 大于 0 表示内容是从第几版恢复来的。
func (s *Store) savePost(in Post, fromSeq int, baseRev string) (Post, error) {
	defer s.postsGen.Add(1)
	htmlStr, summary := renderPost(in.Content)
	now := time.Now()

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if in.ID > 0 && baseRev != "" {
		cur, err := s.PostByID(in.ID)
		if err != nil {
			return Post{}, err
		}
		want := in
		if want.CreatedAt.IsZero() {
			want.CreatedAt = cur.CreatedAt
		}
		// 现在的内容和要保存的一样（比如连点了两次保存）不算冲突
		if r := cur.rev(); r != baseRev && r != want.rev() {
			return Post{}, &ConflictError{Current: cur}
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Post{}, err
	}
	defer tx.Rollback()

	var old struct {
		slug, title, content, tags string
		draft, isPage              bool
		category                   int
		edited, updated            int64
	}
	existing := false
	if in.ID == 0 {
		if in.CreatedAt.IsZero() {
			in.CreatedAt = now
		}
		s.postsGen.Add(1)
		res, err := tx.Exec(`INSERT INTO posts (slug, title, created_at, updated_at) VALUES (?, ?, ?, ?)`,
			"tmp-"+randomHex(8), in.Title, in.CreatedAt.Unix(), now.Unix())
		if err != nil {
			return Post{}, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return Post{}, err
		}
		in.ID = int(id)
	} else {
		var created int64
		err := tx.QueryRow(`SELECT created_at, slug, title, content, draft, is_page, COALESCE(category_id, 0), edited_at, updated_at,
			COALESCE((SELECT group_concat(tag, char(10)) FROM (SELECT tag FROM post_tags WHERE post_id = ? ORDER BY pos)), '')
			FROM posts WHERE id = ?`, in.ID, in.ID).Scan(&created, &old.slug, &old.title, &old.content, &old.draft, &old.isPage, &old.category, &old.edited, &old.updated, &old.tags)
		if errors.Is(err, sql.ErrNoRows) {
			return Post{}, ErrNotFound
		}
		if err != nil {
			return Post{}, err
		}
		existing = true
		if in.CreatedAt.IsZero() {
			in.CreatedAt = time.Unix(created, 0)
		}
	}

	base := slugify(in.Slug)
	if base == "" {
		base = slugify(in.Title)
	}
	if base == "" {
		base = strconv.Itoa(in.ID)
	}
	if in.Slug, err = uniqueSlug(tx, base, in.ID); err != nil {
		return Post{}, err
	}

	var category any // 0 存成 NULL（未分类）
	if in.CategoryID > 0 {
		category = in.CategoryID
		if err := tx.QueryRow(`SELECT name FROM categories WHERE id = ?`, in.CategoryID).Scan(&in.CategoryName); errors.Is(err, sql.ErrNoRows) {
			return Post{}, ErrCategoryNotFound
		} else if err != nil {
			return Post{}, err
		}
	} else {
		in.CategoryID, in.CategoryName = 0, ""
	}
	// 编辑时间：已发布的文章内容有变化才更新；草稿阶段的修改不算
	edited := old.edited
	if existing && !old.draft && !in.Draft && (old.title != in.Title || old.content != in.Content ||
		old.slug != in.Slug || old.isPage != in.IsPage || old.category != in.CategoryID || old.tags != strings.Join(in.Tags, "\n")) {
		edited = now.Unix()
	}
	if _, err := tx.Exec(`UPDATE posts SET slug = ?, title = ?, content = ?, html = ?, summary = ?,
		draft = ?, is_page = ?, created_at = ?, updated_at = ?, edited_at = ?, category_id = ?, private = ?, allow_comments = ? WHERE id = ?`,
		in.Slug, in.Title, in.Content, htmlStr, summary, in.Draft, in.IsPage,
		in.CreatedAt.Unix(), now.Unix(), edited, category, in.Private, !in.CommentsOff, in.ID); err != nil {
		return Post{}, err
	}
	if err := writeTags(tx, in.ID, in.Tags); err != nil {
		return Post{}, err
	}
	var before *Revision
	if existing {
		before = &Revision{Title: old.title, Content: old.content, tagsText: old.tags, SavedAt: time.Unix(old.updated, 0)}
	}
	if err := recordRevision(tx, in.ID, before, Revision{Title: in.Title, Content: in.Content,
		tagsText: strings.Join(in.Tags, "\n"), SavedAt: now, FromSeq: fromSeq}); err != nil {
		return Post{}, err
	}
	if err := tx.Commit(); err != nil {
		return Post{}, err
	}
	in.HTML, in.Summary = htmlStr, summary
	in.CreatedAt = time.Unix(in.CreatedAt.Unix(), 0)
	in.UpdatedAt = time.Unix(now.Unix(), 0)
	in.EditedAt = time.Time{}
	if edited > 0 {
		in.EditedAt = time.Unix(edited, 0)
	}
	return in, nil
}

func writeTags(tx *sql.Tx, id int, tags []string) error {
	if _, err := tx.Exec(`DELETE FROM post_tags WHERE post_id = ?`, id); err != nil {
		return err
	}
	for i, t := range tags {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO post_tags (post_id, tag, pos) VALUES (?, ?, ?)`, id, t, i); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeletePost(id int) error {
	s.postsGen.Add(1)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM post_tags WHERE post_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM posts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// rerenderIfNeeded 在 Markdown 渲染器升级后重新生成所有文章的 HTML 和摘要。
func (s *Store) rerenderIfNeeded() error {
	v, err := getSetting(s.db, "render_version")
	if err != nil || v == renderVersion {
		return err
	}
	type item struct {
		id      int
		content string
	}
	rows, err := s.db.Query(`SELECT id, content FROM posts`)
	if err != nil {
		return err
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.content); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, it := range items {
		h, sum := renderPost(it.content)
		if _, err := tx.Exec(`UPDATE posts SET html = ?, summary = ? WHERE id = ?`, h, sum, it.id); err != nil {
			return err
		}
	}
	if err := setSetting(tx, "render_version", renderVersion); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------- 备份 ----------

// BackupTo 生成一份一致的数据库快照（服务运行中也可以安全执行）。
func (s *Store) BackupTo(dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("目标文件 %s 已存在", dst)
	}
	if _, err := s.db.Exec(`VACUUM INTO ?`, dst); err != nil {
		return err
	}
	_ = os.Chmod(dst, 0o600) // 里面有登录会话等信息
	return nil
}

// ---------- 工具函数 ----------

// slugify 把标题转成 URL 友好的别名，保留中文等字母字符。
func slugify(s string) string {
	var b strings.Builder
	dash := false
	n := 0
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if n >= 80 {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
			n++
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
			n++
		}
	}
	return strings.Trim(b.String(), "-")
}

// parseTags 解析逗号（中英文）或顿号分隔的标签。
func parseTags(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；'
	})
	seen := map[string]bool{}
	var out []string
	for _, f := range fields {
		f = strings.Map(func(r rune) rune {
			if r == '/' || r == '#' || r == '?' || r == '\\' || unicode.IsControl(r) {
				return -1
			}
			return r
		}, strings.TrimSpace(f))
		f = strings.TrimSpace(f)
		if f == "" || seen[f] || len([]rune(f)) > 30 {
			continue
		}
		seen[f] = true
		out = append(out, f)
		if len(out) >= 20 {
			break
		}
	}
	return out
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
