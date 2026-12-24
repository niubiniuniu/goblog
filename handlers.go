package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

type App struct {
	store      *Store
	dataDir    string
	uploadDir  string
	trashDir   string // 回收站里的附件文件
	comments   commentLimiter
	guard      uploadGuard
	pages      map[string]*template.Template
	exportTpl  *template.Template // 导出 PDF 用的独立页面（不套站点布局）
	limiter    *loginLimiter
	otp        *otpManager
	files      *fileHub
	assetVer   string
	challenges usedChallenges // 用过的通行密钥挑战值
	restoreMu  sync.Mutex     // 同一时间只允许一个恢复任务
	uploadMu   sync.Mutex     // 比对重复文件和登记新附件时串行，避免同一个文件被存两份
	hashing    atomic.Bool    // 正在后台补算附件哈希
	backupMu   sync.Mutex     // 生成 / 删除服务器上的备份时串行
	config     atomic.Pointer[Config]

	// sendMail 默认通过 SMTP 发信（测试时可以替换）
	sendMail func(cfg *Config, to, subject, body string) error
	// background 在后台执行（测试时换成同步执行）
	background func(func())
}

func (a *App) cfg() *Config { return a.config.Load() }

// SetConfig 替换运行中的配置（用于 reload）。
func (a *App) SetConfig(c *Config) { a.config.Store(c) }

func (a *App) trustProxy() string { return a.cfg().TrustProxy }

type PostView struct {
	Post
	URL     string
	HTML    template.HTML
	Words   int // 正文字数（只在文章页计算）
	Minutes int // 预计阅读分钟数
}

type NavLink struct{ Title, URL string }

type ArchiveGroup struct {
	Label string
	Posts []PostView
}

type PostForm struct {
	ID                                  int
	Title, Slug, Content, Tags, Date    string
	Draft, IsPage, Private, CommentsOff bool
	CategoryID                          int
	Versions                            int    // 历史版本数
	Link                                string // 带域名的完整地址（编辑页“更多设置”里显示）
	ViewURL                             string
	JustSaved                           bool   // 刚刚保存成功跳转过来的：浏览器里的草稿可以删掉了
	Rev                                 string // 打开时文章内容的指纹；保存时对不上，说明在别处改过
	DraftBase                           string // 浏览器里的草稿是基于哪个指纹写的，为空表示和 Rev 一样
}

// DeviceView 是“登录设备”列表里的一行。
type DeviceView struct {
	ID         string
	Email      string
	Browser    string
	System     string
	Mobile     bool
	IP         string
	Persistent bool
	Current    bool
	CreatedAt  time.Time
	LastSeen   time.Time
	Expires    time.Time
}

type PageData struct {
	Site         Settings
	NavPages     []NavLink
	Title        string
	Description  string
	Heading      string
	LoggedIn     bool
	Admin        bool
	CSRF         string
	AssetVer     string
	Version      string
	Error        string
	Notice       string
	Query        string
	Next         string
	Email        string
	Step         string
	UserEmail    string
	Path         string
	Posts        []PostView
	Post         *PostView
	Older        *PostView
	Newer        *PostView
	Tags         []TagCount
	Archive      []ArchiveGroup
	Page         int
	TotalPages   int
	PrevURL      string
	NextURL      string
	Form         *PostForm
	Status       int
	Conflict     *EditConflict // 保存时发现文章在别处改过
	LoginNext    string        // 需要登录才能看的页面：登录后回到这里
	LoginText    string        // 登录按钮上的字，留空为“登录后查看”
	Message      string
	StatPosts    int
	StatDrafts   int
	StatPages    int
	Categories   []Category
	CategoryID   int
	Category     *Category
	Devices      []DeviceView
	Passkeys     []Passkey
	PasskeyRP    string // 当前域名；为空表示用 IP 访问，不能用通行密钥
	HasPasskeys  bool   // 登录页是否显示“用通行密钥登录”
	Temp         bool
	Session      *Session
	EditCatID    int
	EditCatName  string
	Files        []FileView
	FilesSize    int64
	FilesVersion int
	MaxUploadMB  int

	// 回收站
	TrashCount      int // 写作台标签上显示的数量
	TrashItems      []TrashItem
	TrashKind       string // 筛选：空 / post / file
	TrashPosts      int
	TrashFiles      int
	TrashDays       int
	Backups         *BackupPage
	History         *HistoryPage
	BackupHighlight string
	SessionDays     int
	Undo            *UndoAction // 刚删除的内容，提示里带“撤销”
	Custom          *CustomCode // 自定义代码：前台页面输出，设置页编辑
	InjectCustom    bool        // 当前页面是否加载自定义代码（写作台、登录页不加载）

	// 评论
	Comments        []Comment
	CommentTotal    int
	CommentsOpen    bool
	HideComments    bool // 关闭了评论且一条评论都没有：整块不显示
	CommentTS       int64
	CommentToken    string
	CommentForm     *CommentForm
	CommentNotice   string
	CommentCounts   [3]int // 待审核、已通过、垃圾
	CommentFilter   string
	AdminComments   []Comment
	PendingComments int // 写作台标签上的待审核数量
}

// UndoAction 是删除后提示条里的“撤销”按钮。
type UndoAction struct {
	Text   string
	Action string
	Back   string
	Keys   []string // 批量撤销：回收站条目编号
}

// 跳转后在页面上显示的成功提示（?ok=代码）
var flashMessages = map[string]string{
	"passkey_added":   "通行密钥已添加，下次可以直接用它登录。",
	"passkey_renamed": "已改名。",
	"passkey_deleted": "通行密钥已删除，不能再用它登录。",
	"saved":           "已保存。",
	"files_private":   "已设为非公开：访客打不开，登录后才能查看。",
	"files_public":    "已设为公开：任何人都能通过链接打开。",
	"settings":        "设置已保存。",
	"deleted":         "已删除。",
	"cat_created":     "分类已创建。",
	"cat_renamed":     "分类已改名。",
	"cat_deleted":     "分类已删除，其中的文章已变为未分类。",
	"avatar":          "头像已更新。",
	"avatar_removed":  "已改回默认头像。",
	"restored":        "已从备份恢复。恢复前的数据库已自动保存，在下面的列表里（“恢复前自动保存”），需要时可以再恢复回去。",
	"rev_restored":    "已恢复到旧版本。恢复前的内容还在“历史记录”里，需要时可以再恢复回来。",
	"rev_cleared":     "旧版本已清除，只保留了当前内容。",
	"backup_created":  "备份完成，已保存在服务器上，可以在下面的列表里下载。",
	"backup_deleted":  "备份已删除。",
	"backup_schedule": "自动备份设置已保存。",
	"revoked":         "该设备已退出登录。",
	"revoked_others":  "其他设备已全部退出登录。",
	"file_deleted":    "附件已删除。",
	"post_restored":   "已恢复，文章回到了原来的位置。",
	"file_restored":   "已恢复，附件原来的链接可以继续使用。",
	"purged":          "已彻底删除。",
	"trash_emptied":   "回收站已清空。",
	"custom_code":     "自定义代码已保存，前台页面刷新后生效。",
}

func NewApp(store *Store, cfg *Config) (*App, error) {
	a := &App{
		store:      store,
		dataDir:    cfg.DataDir,
		uploadDir:  filepath.Join(cfg.DataDir, "uploads"),
		trashDir:   filepath.Join(cfg.DataDir, "trash"),
		limiter:    newLoginLimiter(),
		otp:        newOTPManager(),
		assetVer:   version,
		background: func(f func()) { go f() },
		sendMail: func(c *Config, to, subject, body string) error {
			return NewMailer(c.SMTP).Send(to, subject, body)
		},
	}
	a.config.Store(cfg)
	a.files = newFileHub(store)
	if version == "dev" {
		a.assetVer = strconv.FormatInt(time.Now().Unix(), 36)
	}
	if err := os.MkdirAll(a.uploadDir, 0o755); err != nil {
		return nil, err
	}
	// 登记旧版本上传的文件、清理文件已不存在的记录
	if added, removed, err := store.SyncAttachments(a.uploadDir); err != nil {
		log.Printf("整理附件列表失败: %v", err)
	} else if added+removed > 0 {
		log.Printf("附件列表已整理：新登记 %d 个文件，移除 %d 条失效记录", added, removed)
	}
	a.backfillHashes()
	return a, a.loadTemplates()
}

func tagURL(t string) string { return "/tag/" + url.PathEscape(t) }

// postURL 文章和页面的地址一律用数字 ID：/post/12。旧的 /post/别名 链接会 301 跳转过来。
func postURL(p Post) string     { return "/post/" + strconv.Itoa(p.ID) }
func categoryURL(id int) string { return "/category/" + strconv.Itoa(id) }

func (a *App) loadTemplates() error {
	funcs := template.FuncMap{
		"date":        func(t time.Time) string { return t.Local().Format("2006-01-02") },
		"datetime":    func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
		"iso":         func(t time.Time) string { return t.Format(time.RFC3339) },
		"tagURL":      tagURL,
		"year":        func() int { return time.Now().Year() },
		"add":         func(a, b int) int { return a + b },
		"cndate":      func(t time.Time) string { return t.Local().Format("2006年1月2日") },
		"commentHTML": commentHTML,
		"withc":       func(d *PageData, c Comment) map[string]any { return map[string]any{"D": d, "C": c} },
		"avatarHue":   avatarHue,
		"firstRune":   firstRune,
		"cndatetime":  func(t time.Time) string { return t.Local().Format("2006年1月2日 15:04") },
		"hours":       func() []int { return make([]int, 24) },
		// shortdt：今年的省略年份
		"shortdt": func(t time.Time) string {
			if t.Local().Year() == time.Now().Year() {
				return t.Local().Format("1月2日 15:04")
			}
			return t.Local().Format("2006年1月2日 15:04")
		},
		"monthday": func(t time.Time) string { return t.Local().Format("1月2日") },
		"runes":    splitRunes,
		"logo":     logoChar,
		"favicon":  faviconURI,
		"prefix":   strings.HasPrefix,
		"num":      thousands,
		"catURL":   categoryURL,
		"size":     humanSize,
		"safeSVG":  func(s string) template.HTML { return template.HTML(s) }, // 仅用于程序生成的文件图标
		"fileIcon": func(ext string) template.HTML { return template.HTML(fileIconSVG(ext)) },
		"device":   func(d DeviceView) string { return d.Browser + "（" + d.System + "）" },
	}
	a.pages = map[string]*template.Template{}
	names := []string{"index.html", "post.html", "tags.html", "archive.html", "login.html",
		"admin.html", "edit.html", "settings.html", "error.html", "categories.html",
		"admin_categories.html", "devices.html", "files.html", "trash.html", "comments.html", "backups.html", "history.html"}
	for _, n := range names {
		t, err := template.New(n).Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/"+n)
		if err != nil {
			return fmt.Errorf("加载模板 %s: %w", n, err)
		}
		a.pages[n] = t
	}
	t, err := template.New("export.html").Funcs(exportFuncs(funcs)).ParseFS(templateFS, "templates/export.html")
	if err != nil {
		return fmt.Errorf("加载模板 export.html: %w", err)
	}
	a.exportTpl = t
	return nil
}

func (a *App) render(w http.ResponseWriter, status int, name string, d *PageData) {
	var buf bytes.Buffer
	if err := a.pages[name].ExecuteTemplate(&buf, "layout", d); err != nil {
		log.Printf("渲染模板 %s 出错: %v", name, err)
		http.Error(w, "页面渲染出错", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Add("Vary", "Cookie") // 同一个地址，登录前后看到的不一样
	if h.Get("Cache-Control") == "" {
		if d.LoggedIn { // 可能含有非公开内容，浏览器和 CDN 都不要留
			h.Set("Cache-Control", "private, no-store")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
	}
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func (a *App) base(r *http.Request) *PageData {
	d := &PageData{Site: a.store.Settings(), AssetVer: a.assetVer, Version: version, Path: r.URL.Path,
		Custom: a.store.CustomCode(), InjectCustom: customAllowed(r.URL.Path)}
	if sess, ok := a.session(r); ok {
		d.LoggedIn = true
		d.Session = sess
		d.UserEmail = sess.Email
		d.CSRF = a.csrfToken(sess)
	}
	if n, _ := strconv.Atoi(r.URL.Query().Get("n")); commentNotice(r.URL.Query().Get("ok"), n) != "" {
		d.Notice = commentNotice(r.URL.Query().Get("ok"), n)
	}
	if msg, ok := flashMessages[r.URL.Query().Get("ok")]; ok {
		d.Notice = msg
	}
	if pages, _, err := a.store.List(ListQuery{Kind: KindPages, ShowPrivate: d.LoggedIn}); err == nil {
		for _, p := range pages {
			d.NavPages = append(d.NavPages, NavLink{Title: p.Title, URL: postURL(p)})
		}
	} else {
		log.Printf("读取导航页面失败: %v", err)
	}
	return d
}

// serverError 记录错误并显示 500 页面。
func (a *App) serverError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("内部错误 %s %s: %v", r.Method, r.URL.Path, err)
	a.errorPage(w, r, http.StatusInternalServerError, "服务器出错了，请稍后再试。")
}

func (a *App) errorPage(w http.ResponseWriter, r *http.Request, status int, msg string) {
	d := a.base(r)
	d.Status = status
	d.Title = http.StatusText(status)
	d.Message = msg
	a.render(w, status, "error.html", d)
}

func (a *App) notFound(w http.ResponseWriter, r *http.Request) {
	a.errorPage(w, r, http.StatusNotFound, "你要找的页面不存在，可能已经被删除或移动了。")
}

// ---------- 文章展示 ----------

var (
	tagRe      = regexp.MustCompile(`<[^>]*>`)
	blockTagRe = regexp.MustCompile(`(?i)</?(p|h[1-6]|li|ul|ol|blockquote|pre|tr|td|th|table|thead|tbody|div|hr|br)\b[^>]*>`)
	// 摘要和字数里不要附件卡片的图标文字和“点击下载”说明
	svgRe      = regexp.MustCompile(`(?is)<svg\b.*?</svg>`)
	fileKindRe = regexp.MustCompile(`(?is)<span class="file-link-kind">.*?</span>`)
)

// htmlToText 把 HTML 转成纯文本：块级标签之间留空格，行内标签（加粗、链接等）直接去掉，避免中文里多出空格。
func htmlToText(h string) string {
	h = fileKindRe.ReplaceAllString(svgRe.ReplaceAllString(h, ""), "")
	return html.UnescapeString(tagRe.ReplaceAllString(blockTagRe.ReplaceAllString(h, " "), ""))
}

func plainSummary(htmlStr string, n int) string {
	text := htmlToText(htmlStr)
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n]) + "…"
}

func view(p Post) PostView {
	v := PostView{Post: p, URL: postURL(p), HTML: template.HTML(p.HTML)}
	if p.HTML != "" {
		v.Words = countWords(htmlToText(p.HTML))
		v.Minutes = max(1, (v.Words+399)/400) // 按每分钟约 400 字估算
	}
	return v
}

// countWords 统计字数：每个汉字（及其他非拉丁文字）算 1 个字，连续的字母数字算 1 个词。
func countWords(s string) int {
	n, inWord := 0, false
	for _, r := range s {
		switch {
		case r < 0x80 && (r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '\''):
			if !inWord {
				n++
				inWord = true
			}
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			n++
			inWord = false
		default:
			inWord = false
		}
	}
	return n
}

// splitRunes 把字符串拆成单个字符，用于把站名写进稿纸方格。
func splitRunes(s string) []string {
	var out []string
	for _, r := range strings.TrimSpace(s) {
		out = append(out, string(r))
	}
	return out
}

// logoChar 取站名的第一个字作为 Logo（英文转大写）。
func logoChar(title string) string {
	for _, r := range strings.TrimSpace(title) {
		return strings.ToUpper(string(r))
	}
	return "B"
}

// faviconURI 用站名首字生成一个 SVG 网站图标（蓝色圆角方块 + 白字）。
func faviconURI(title string) template.URL {
	svg := `<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><rect width='64' height='64' rx='16' fill='#3366ff'/>` +
		`<text x='32' y='45' font-size='36' font-weight='700' text-anchor='middle' font-family='sans-serif' fill='#fff'>` +
		html.EscapeString(logoChar(title)) + `</text></svg>`
	return template.URL("data:image/svg+xml," + url.PathEscape(svg))
}

func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func views(ps []Post) []PostView {
	out := make([]PostView, len(ps))
	for i, p := range ps {
		out[i] = view(p)
	}
	return out
}

// ---------- 前台 ----------

// listPage 用 SQL 分页查询并渲染文章列表。返回 false 表示没有任何结果（由调用方决定是否 404）。
func (a *App) listPage(w http.ResponseWriter, r *http.Request, d *PageData, q ListQuery, pageURL func(int) string) bool {
	per := d.Site.PostsPerPage
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	q.Limit, q.Offset = per, (page-1)*per
	posts, total, err := a.store.List(q)
	if err != nil {
		a.serverError(w, r, err)
		return true
	}
	pages := max((total+per-1)/per, 1)
	if page > pages {
		a.notFound(w, r)
		return true
	}
	if total == 0 && q.Tag != "" {
		return false
	}
	d.Posts = views(posts)
	d.Page, d.TotalPages = page, pages
	if page > 1 {
		d.PrevURL = pageURL(page - 1)
	}
	if page < pages {
		d.NextURL = pageURL(page + 1)
	}
	a.render(w, http.StatusOK, "index.html", d)
	return true
}

func (a *App) handleIndex(w http.ResponseWriter, r *http.Request) {
	d := a.base(r)
	d.Description = d.Site.Subtitle
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(q)) > 100 {
		q = string([]rune(q)[:100])
	}
	if q != "" {
		d.Query = q
		d.Title = "搜索：" + q
		d.Heading = fmt.Sprintf("“%s” 的搜索结果", q)
	}
	if cats, err := a.store.Categories(); err == nil {
		d.Categories = visibleCounts(cats, d.LoggedIn)
	}
	a.listPage(w, r, d, ListQuery{Kind: KindPosts, Search: q, ShowPrivate: d.LoggedIn}, func(n int) string {
		v := url.Values{}
		if q != "" {
			v.Set("q", q)
		}
		if n > 1 {
			v.Set("page", strconv.Itoa(n))
		}
		if len(v) == 0 {
			return "/"
		}
		return "/?" + v.Encode()
	})
}

func (a *App) handleTag(w http.ResponseWriter, r *http.Request) {
	tag := r.PathValue("tag")
	d := a.base(r)
	d.Title = "标签：" + tag
	d.Heading = "#" + tag
	ok := a.listPage(w, r, d, ListQuery{Kind: KindPosts, Tag: tag, ShowPrivate: d.LoggedIn}, func(n int) string {
		if n == 1 {
			return tagURL(tag)
		}
		return tagURL(tag) + "?page=" + strconv.Itoa(n)
	})
	if !ok {
		a.notFound(w, r)
	}
}

func (a *App) handleCategory(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	cat, err := a.store.CategoryByID(id)
	if errors.Is(err, ErrCategoryNotFound) {
		a.notFound(w, r)
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}
	d := a.base(r)
	if !d.LoggedIn {
		cat.Published = cat.Public
	}
	d.Title = "分类：" + cat.Name
	d.Heading = cat.Name
	d.Category = &cat
	d.CategoryID = cat.ID
	if cats, err := a.store.Categories(); err == nil {
		d.Categories = visibleCounts(cats, d.LoggedIn)
	}
	a.listPage(w, r, d, ListQuery{Kind: KindPosts, CategoryID: cat.ID, ShowPrivate: d.LoggedIn}, func(n int) string {
		if n == 1 {
			return categoryURL(cat.ID)
		}
		return categoryURL(cat.ID) + "?page=" + strconv.Itoa(n)
	})
}

// visibleCounts 未登录时分类的文章数只算公开的文章。
func visibleCounts(cats []Category, loggedIn bool) []Category {
	if !loggedIn {
		for i := range cats {
			cats[i].Published = cats[i].Public
		}
	}
	return cats
}

func (a *App) loggedIn(r *http.Request) bool {
	_, ok := a.session(r)
	return ok
}

func (a *App) handleCategories(w http.ResponseWriter, r *http.Request) {
	cats, err := a.store.Categories()
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	d := a.base(r)
	d.Title = "分类"
	d.Categories = visibleCounts(cats, d.LoggedIn)
	a.render(w, http.StatusOK, "categories.html", d)
}

func (a *App) handlePost(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("slug")
	var p Post
	var err error
	byID := false
	if id, e := strconv.Atoi(key); e == nil && id > 0 && strconv.Itoa(id) == key {
		p, err = a.store.PostByID(id)
		byID = err == nil
	}
	if !byID { // 旧链接 /post/别名（或者标题恰好是数字的旧文章）
		p, err = a.store.PostBySlug(key)
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		a.serverError(w, r, err)
		return
	}
	d := a.base(r)
	if err != nil || (p.Draft && !d.LoggedIn) {
		a.notFound(w, r)
		return
	}
	if !byID {
		target := postURL(p)
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}
	if p.Private && !d.LoggedIn {
		a.privateNotice(w, r)
		return
	}
	if p.Private {
		w.Header().Set("X-Robots-Tag", "noindex")
	}
	v := view(p)
	d.Post = &v
	d.Title = p.Title
	d.Description = p.Summary
	if err := a.fillComments(d, p, nil); err != nil {
		a.serverError(w, r, err)
		return
	}
	if rid, _ := strconv.Atoi(r.URL.Query().Get("reply")); rid > 0 && d.CommentsOpen { // 不用 JS 时的“回复”
		if pc, err := a.store.CommentByID(rid); err == nil && pc.PostID == p.ID && (pc.Status == CommentOK || d.LoggedIn) {
			d.CommentForm.ParentID, d.CommentForm.ReplyName = pc.ID, pc.Name
		}
	}
	if r.URL.Query().Get("comment") == "pending" {
		d.CommentNotice = "评论已提交，博主审核通过后就会显示。谢谢你的留言！"
	}
	if !p.IsPage && !p.Draft {
		older, newer, err := a.store.Neighbors(p, d.LoggedIn)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		if older != nil {
			o := view(*older)
			d.Older = &o
		}
		if newer != nil {
			n := view(*newer)
			d.Newer = &n
		}
	}
	a.render(w, http.StatusOK, "post.html", d)
}

func (a *App) handleTags(w http.ResponseWriter, r *http.Request) {
	tags, err := a.store.TagCounts(a.loggedIn(r))
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	d := a.base(r)
	d.Title = "标签"
	d.Tags = tags
	a.render(w, http.StatusOK, "tags.html", d)
}

func (a *App) handleArchive(w http.ResponseWriter, r *http.Request) {
	posts, _, err := a.store.List(ListQuery{Kind: KindPosts, ShowPrivate: a.loggedIn(r)})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	d := a.base(r)
	d.Title = "归档"
	for _, p := range posts {
		label := p.CreatedAt.Local().Format("2006 年 01 月")
		if n := len(d.Archive); n == 0 || d.Archive[n-1].Label != label {
			d.Archive = append(d.Archive, ArchiveGroup{Label: label})
		}
		g := &d.Archive[len(d.Archive)-1]
		g.Posts = append(g.Posts, view(p))
	}
	a.render(w, http.StatusOK, "archive.html", d)
}

func (a *App) baseURL(r *http.Request) string {
	if b := strings.TrimRight(a.store.Settings().BaseURL, "/"); b != "" {
		return b
	}
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

type rssFeed struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title         string    `xml:"title"`
	Link          string    `xml:"link"`
	Description   string    `xml:"description"`
	Language      string    `xml:"language"`
	LastBuildDate string    `xml:"lastBuildDate,omitempty"`
	Items         []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string   `xml:"title"`
	Link        string   `xml:"link"`
	GUID        string   `xml:"guid"`
	PubDate     string   `xml:"pubDate"`
	Categories  []string `xml:"category"`
	Description string   `xml:"description"`
}

func (a *App) handleFeed(w http.ResponseWriter, r *http.Request) {
	st := a.store.Settings()
	base := a.baseURL(r)
	posts, _, err := a.store.List(ListQuery{Kind: KindPosts, Limit: 20, WithContent: true})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	feed := rssFeed{Version: "2.0", Channel: rssChannel{
		Title: st.Title, Link: base + "/", Description: st.Subtitle, Language: "zh-CN",
	}}
	if len(posts) > 0 {
		feed.Channel.LastBuildDate = posts[0].UpdatedAt.Format(time.RFC1123Z)
	}
	for _, p := range posts {
		link := base + postURL(p)
		feed.Channel.Items = append(feed.Channel.Items, rssItem{
			Title: p.Title, Link: link, GUID: link,
			PubDate:     p.CreatedAt.Format(time.RFC1123Z),
			Categories:  p.Tags,
			Description: absoluteURLs(p.HTML, base),
		})
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	_, _ = io.WriteString(w, xml.Header)
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	_ = enc.Encode(feed)
}

var rootURLRe = regexp.MustCompile(`( (?:src|href|poster)=")/([^/"])`)

// absoluteURLs 给正文里的站内地址（/uploads/…、/post/…）补上域名：RSS 阅读器不认识相对地址。
func absoluteURLs(html, base string) string {
	return rootURLRe.ReplaceAllString(html, "${1}"+strings.ReplaceAll(base, "$", "$$")+"/${2}")
}

func (a *App) handleSitemap(w http.ResponseWriter, r *http.Request) {
	base := a.baseURL(r)
	posts, _, err := a.store.List(ListQuery{Kind: KindAll})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	var b strings.Builder
	b.WriteString(xml.Header + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	b.WriteString("  <url><loc>" + html.EscapeString(base+"/") + "</loc></url>\n")
	for _, p := range posts {
		fmt.Fprintf(&b, "  <url><loc>%s</loc><lastmod>%s</lastmod></url>\n",
			html.EscapeString(base+postURL(p)), p.UpdatedAt.Format("2006-01-02"))
	}
	b.WriteString("</urlset>\n")
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = io.WriteString(w, b.String())
}

func (a *App) handleRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "User-agent: *\nDisallow: /admin\nDisallow: /login\n\nSitemap: %s/sitemap.xml\n", a.baseURL(r))
}

// ---------- 邮箱验证码登录 ----------

// safeNext 只允许跳转到本站的地址。浏览器会忽略网址里的制表符和换行，并把 \ 当成 /，
// 所以 "/<制表符>/evil.com" 这种也要挡住。
func safeNext(next string) string {
	bad := strings.ContainsFunc(next, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '\\' })
	if bad || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		return "/admin"
	}
	return next
}

func (a *App) loginPage(r *http.Request) *PageData {
	d := a.base(r)
	d.Title = "登录"
	d.Step = "email"
	d.Next = safeNext(r.FormValue("next"))
	d.Temp = r.FormValue("temp") != ""
	d.HasPasskeys = a.hasPasskeys(r)
	return d
}

func (a *App) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.session(r); ok {
		http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	d := a.loginPage(r)
	if err := a.cfg().Validate(); err != nil {
		d.Error = "后台登录尚未配置：请在配置文件里填写 SMTP 发信信息和邮箱白名单，然后重启。"
	}
	a.render(w, http.StatusOK, "login.html", d)
}

func codeMailBody(site, code string, ttl time.Duration, ip string) string {
	return fmt.Sprintf("你好！\n\n你正在登录「%s」的后台，验证码是：\n\n    %s\n\n"+
		"验证码 %d 分钟内有效，只能使用一次。\n如果不是你本人操作，请忽略这封邮件，你的账号是安全的。\n\n"+
		"请求时间：%s\n请求 IP：%s\n",
		site, code, int(ttl.Minutes()), time.Now().Format("2006-01-02 15:04:05"), ip)
}

// handleSendCode 发送验证码。为了不暴露白名单，无论邮箱是否在白名单中，页面提示都一样。
func (a *App) handleSendCode(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	d := a.loginPage(r)
	cfg := a.cfg()
	email := normalizeEmail(r.FormValue("email"))
	d.Email = email
	ip := a.clientIP(r)

	if !validEmail(email) {
		d.Error = "邮箱格式不正确。"
		a.render(w, http.StatusBadRequest, "login.html", d)
		return
	}
	if err := cfg.Validate(); err != nil {
		d.Error = "后台登录尚未配置：请在配置文件里填写 SMTP 发信信息和邮箱白名单，然后重启。"
		a.render(w, http.StatusServiceUnavailable, "login.html", d)
		return
	}
	client := a.loginClient(r, email)
	if blocked, wait := a.limiter.blocked(client.source); blocked {
		d.Error = fmt.Sprintf("验证码错误次数过多，请 %d 分钟后再试。", int(wait.Minutes())+1)
		a.render(w, http.StatusTooManyRequests, "login.html", d)
		return
	}
	if !a.otp.allowIP(client.source) {
		d.Error = "请求太频繁，请过几分钟再试。"
		a.render(w, http.StatusTooManyRequests, "login.html", d)
		return
	}
	if client.token == "" {
		client.token = randomHex(16)
	}
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Value: client.token, Path: "/login", MaxAge: int(cfg.CodeTTL.Seconds()) + 60,
		HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode})
	client.show, client.ip, client.ua = cfg.EmailAllowed(email), ip, r.UserAgent()
	code, wait, err := a.otp.issue(email, client, cfg.CodeTTL)
	if errors.Is(err, errOTPTooSoon) {
		d.Step = "code"
		d.Error = fmt.Sprintf("发送太频繁，请 %d 秒后再重新发送；之前收到的验证码仍然有效。", int(wait.Seconds())+1)
		if wait > otpResendInterval {
			d.Error = fmt.Sprintf("这个邮箱请求验证码的次数太多，请 %d 分钟后再试；如果有登录过的设备，可以用它登录。", int(wait.Minutes())+1)
		}
		a.render(w, http.StatusTooManyRequests, "login.html", d)
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}

	if cfg.EmailAllowed(email) {
		site := a.store.Settings().Title
		cfgCopy := *cfg
		if cfgCopy.SMTP.FromName == "" {
			cfgCopy.SMTP.FromName = site
		}
		subject := fmt.Sprintf("【%s】登录验证码 %s", site, code)
		body := codeMailBody(site, code, cfg.CodeTTL, ip)
		// 在后台发信、页面立即返回：否则白名单里的邮箱会明显慢几秒，等于告诉别人哪个是管理员邮箱
		a.background(func() {
			if err := a.sendMail(&cfgCopy, email, subject, body); err != nil {
				a.otp.mailFailed(email, client, code)
				log.Printf("发送验证码到 %s 失败: %v", email, err)
				return
			}
			log.Printf("已发送登录验证码到 %s（IP %s）", email, ip)
		})
	} else {
		log.Printf("非白名单邮箱请求验证码，已忽略: %s（IP %s）", email, ip)
	}
	d.Step = "code"
	d.Notice = fmt.Sprintf("如果该邮箱在白名单中，验证码已经发出，请查收（%d 分钟内有效，也看看垃圾邮件箱）。在其他保持登录的设备上打开写作台，也能直接看到验证码。", int(cfg.CodeTTL.Minutes()))
	a.render(w, http.StatusOK, "login.html", d)
}

func (a *App) handleVerifyCode(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	d := a.loginPage(r)
	d.Step = "code"
	email := normalizeEmail(r.FormValue("email"))
	d.Email = email
	ip := a.clientIP(r)
	client := a.loginClient(r, email)
	if blocked, wait := a.limiter.blocked(client.source); blocked {
		d.Error = fmt.Sprintf("验证码错误次数过多，请 %d 分钟后再试。", int(wait.Minutes())+1)
		a.render(w, http.StatusTooManyRequests, "login.html", d)
		return
	}
	if !a.cfg().EmailAllowed(email) || !a.otp.verify(email, client, r.FormValue("code")) {
		a.limiter.fail(client.source)
		log.Printf("验证码校验失败: %s（IP %s）", email, ip)
		d.Error = "验证码错误或已过期，请重新输入或重新发送。验证码只能在请求它的这个浏览器里使用。"
		a.render(w, http.StatusUnauthorized, "login.html", d)
		return
	}
	a.limiter.reset(client.source)
	if err := a.setSession(w, r, email, !d.Temp); err != nil {
		a.serverError(w, r, err)
		return
	}
	kind := "保持登录"
	if d.Temp {
		kind = "临时登录"
	}
	log.Printf("登录成功: %s（%s，IP %s）", email, kind, ip)
	http.Redirect(w, r, d.Next, http.StatusSeeOther)
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if sess, ok := a.session(r); ok {
		_ = a.store.DeleteSession(sess.ID)
	}
	a.clearSession(w, r)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---------- 登录设备 ----------

func (a *App) handleDevices(w http.ResponseWriter, r *http.Request) {
	list, err := a.store.Sessions()
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	d := a.adminBase(r)
	d.SessionDays = a.cfg().SessionDays
	d.Title = "登录设备"
	cfg := a.cfg()
	for _, ss := range list {
		if !cfg.EmailAllowed(ss.Email) {
			continue
		}
		b, sys := deviceName(ss.UserAgent)
		d.Devices = append(d.Devices, DeviceView{
			ID: ss.ID, Email: ss.Email, Browser: b, System: sys, Mobile: isMobileUA(ss.UserAgent),
			IP: ss.IP, Persistent: ss.Persistent, Current: d.Session != nil && ss.ID == d.Session.ID,
			CreatedAt: ss.CreatedAt, LastSeen: ss.LastSeen, Expires: ss.Expires,
		})
	}
	keys, err := a.store.Passkeys()
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	d.PasskeyRP = a.passkeyRP(r)
	for _, k := range keys {
		if cfg.EmailAllowed(k.Email) {
			d.Passkeys = append(d.Passkeys, k)
		}
	}
	a.render(w, http.StatusOK, "devices.html", d)
}

func (a *App) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cur, _ := a.session(r)
	if err := a.store.DeleteSession(id); err != nil {
		a.serverError(w, r, err)
		return
	}
	if cur != nil && cur.ID == id { // 退出的是当前这台设备
		a.clearSession(w, r)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin/devices?ok=revoked", http.StatusSeeOther)
}

func (a *App) handleRevokeOthers(w http.ResponseWriter, r *http.Request) {
	cur, _ := a.session(r)
	if _, err := a.store.DeleteOtherSessions(cur.ID); err != nil {
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/devices?ok=revoked_others", http.StatusSeeOther)
}

// ---------- 后台 ----------

// admin 包装需要登录的路由，并对 POST 请求做 CSRF 校验。
func (a *App) admin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, ok := a.session(r)
		if !ok {
			if r.Method == http.MethodGet {
				http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
				return
			}
			a.expiredPage(w, r, http.StatusUnauthorized, "登录已过期", "未登录或登录已过期，请重新登录。")
			return
		}
		if r.Method == http.MethodPost {
			limit := int64(12 << 20)
			switch r.URL.Path {
			case "/admin/upload":
				limit = a.maxUpload() + 1<<20
			case "/admin/restore":
				limit = maxRestoreBytes + 1<<20
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			tok := r.Header.Get("X-CSRF-Token")
			if tok == "" && r.URL.Path == "/admin/restore" {
				h(w, r) // 大文件不能整个解析表单，由 handleRestore 从第一个字段读取校验
				return
			}
			if tok == "" {
				tok = r.FormValue("csrf")
			}
			want := a.csrfToken(sess)
			if want == "" || !hmac.Equal([]byte(tok), []byte(want)) {
				a.expiredPage(w, r, http.StatusForbidden, "页面已过期", "安全校验失败（CSRF），请刷新页面后重试。")
				return
			}
		}
		h(w, r)
	}
}

// expiredPage 提交时登录已经失效（或者重新登录过，旧页面作废了）。
// 在页面上提交的给一个能继续的页面；脚本发的请求只回一行文字。
func (a *App) expiredPage(w http.ResponseWriter, r *http.Request, code int, title, msg string) {
	if !isNavigation(r) {
		http.Error(w, msg, code)
		return
	}
	d := a.base(r)
	d.Title = title
	d.Status = code
	d.Message = msg
	d.LoginNext, d.LoginText = "/admin", "重新登录"
	if r.URL.Path == "/admin/new" || strings.HasPrefix(r.URL.Path, "/admin/edit/") {
		d.LoginNext = r.URL.Path
		d.Message = "刚才的内容没有提交到服务器，不过已经自动保存在这个浏览器里，回到编辑页会自动恢复。"
	}
	if d.LoggedIn {
		d.LoginText = "返回继续"
	}
	a.render(w, code, "error.html", d)
}

func (a *App) adminBase(r *http.Request) *PageData {
	d := a.base(r)
	d.Admin = true
	p, f := a.store.TrashCount()
	d.TrashCount = p + f
	d.TrashDays = a.cfg().TrashDays
	d.PendingComments, _, _ = a.store.CommentCounts()
	if msg := a.bulkNotice(r); msg != "" {
		d.Notice = msg
	}
	// 批量删除后的“撤销”：?undo=p12.13.14（文章）或 f3.4.5（附件）
	if u := r.URL.Query().Get("undo"); (strings.HasPrefix(u, "p") || strings.HasPrefix(u, "f")) && strings.Contains(u, ".") && r.URL.Query().Get("ok") == "trashed" {
		var keys []string
		for _, s := range strings.Split(u[1:], ".") {
			if id, err := strconv.Atoi(s); err == nil {
				var err error
				if u[0] == 'p' {
					_, err = a.store.TrashedPost(id)
				} else {
					_, err = a.store.TrashedAttachment(id)
				}
				if err == nil {
					keys = append(keys, u[:1]+s)
				}
			}
			if len(keys) >= maxBulk {
				break
			}
		}
		if len(keys) > 0 {
			unit := " 篇"
			if u[0] == 'f' {
				unit = " 个附件"
			}
			d.Undo = &UndoAction{Text: "已把 " + strconv.Itoa(len(keys)) + unit + "移到回收站。", Action: "/admin/trash/bulk", Back: r.URL.Path, Keys: keys}
		}
	} else if u := r.URL.Query().Get("undo"); len(u) > 1 && r.URL.Query().Get("ok") == "trashed" { // 单个：?undo=p12 或 f5
		id, _ := strconv.Atoi(u[1:])
		back := r.URL.Path
		switch u[0] {
		case 'p':
			if post, err := a.store.TrashedPost(id); err == nil {
				d.Undo = &UndoAction{Text: "已把《" + post.Title + "》移到回收站。", Action: "/admin/trash/posts/" + strconv.Itoa(id) + "/restore", Back: back}
			}
		case 'f':
			if at, err := a.store.TrashedAttachment(id); err == nil {
				d.Undo = &UndoAction{Text: "已把“" + at.Name + "”移到回收站。", Action: "/admin/trash/files/" + strconv.Itoa(id) + "/restore", Back: back}
			}
		}
	}
	return d
}

func (a *App) handleAdmin(w http.ResponseWriter, r *http.Request) {
	posts, _, err := a.store.List(ListQuery{Kind: KindAll, Drafts: true, ShowPrivate: true})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	d := a.adminBase(r)
	d.Title = "后台管理"
	d.Posts = views(posts)
	d.Categories, _ = a.store.Categories()
	if d.StatPosts, d.StatDrafts, d.StatPages, err = a.store.Stats(); err != nil {
		a.serverError(w, r, err)
		return
	}
	a.render(w, http.StatusOK, "admin.html", d)
}

func (a *App) handleNewForm(w http.ResponseWriter, r *http.Request) {
	d := a.adminBase(r)
	d.Title = "写文章"
	d.Form = &PostForm{Date: time.Now().Format("2006-01-02T15:04")}
	d.Categories, _ = a.store.Categories()
	if c, _ := strconv.Atoi(r.URL.Query().Get("category")); c > 0 {
		d.Form.CategoryID = c
	}
	if r.URL.Query().Get("page") == "1" {
		d.Form.IsPage = true
		d.Title = "新建页面"
	}
	a.render(w, http.StatusOK, "edit.html", d)
}

func formFromPost(p Post) *PostForm {
	return &PostForm{
		ID: p.ID, Title: p.Title, Slug: p.Slug, Content: p.Content, Rev: p.rev(),
		Tags: strings.Join(p.Tags, ", "), Date: p.CreatedAt.Local().Format("2006-01-02T15:04"),
		Draft: p.Draft, IsPage: p.IsPage, Private: p.Private, CommentsOff: p.CommentsOff, CategoryID: p.CategoryID, ViewURL: postURL(p),
	}
}

func (a *App) handleEditForm(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	p, err := a.store.PostByID(id)
	if errors.Is(err, ErrNotFound) {
		a.notFound(w, r)
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}
	d := a.adminBase(r)
	d.Title = "编辑：" + p.Title
	d.Form = formFromPost(p)
	d.Form.Link = a.baseURL(r) + postURL(p)
	d.Form.Versions = a.store.RevisionCount(p.ID)
	d.Form.JustSaved = r.URL.Query().Get("ok") == "saved"
	d.Categories, _ = a.store.Categories()
	a.render(w, http.StatusOK, "edit.html", d)
}

func (a *App) handleSave(w http.ResponseWriter, r *http.Request) {
	id := 0
	var old Post
	if s := r.PathValue("id"); s != "" {
		var err error
		id, _ = strconv.Atoi(s)
		if old, err = a.store.PostByID(id); err != nil {
			a.notFound(w, r)
			return
		}
	}
	f := &PostForm{
		ID:          id,
		Title:       strings.TrimSpace(r.FormValue("title")),
		Slug:        strings.TrimSpace(r.FormValue("slug")),
		Content:     r.FormValue("content"),
		Tags:        r.FormValue("tags"),
		Date:        r.FormValue("date"),
		Draft:       r.FormValue("draft") != "",
		Private:     r.FormValue("private") != "",
		CommentsOff: r.FormValue("comments_on") == "" && r.FormValue("has_comments_field") != "",
		IsPage:      r.FormValue("is_page") != "",
		Rev:         r.FormValue("base_rev"),
	}
	f.CategoryID, _ = strconv.Atoi(r.FormValue("category"))
	showForm := func(code int, msg string, conflict *EditConflict) {
		d := a.adminBase(r)
		d.Conflict = conflict
		d.Title = "编辑"
		d.Form = f
		if id > 0 {
			f.ViewURL, f.Link = postURL(old), a.baseURL(r)+postURL(old)
			f.Versions = a.store.RevisionCount(id)
		}
		d.Categories, _ = a.store.Categories()
		d.Error = msg
		a.render(w, code, "edit.html", d)
	}
	editErr := func(msg string) { showForm(http.StatusBadRequest, msg, nil) }
	if f.Title == "" {
		editErr("标题不能为空。")
		return
	}
	p := Post{ID: id, Title: f.Title, Slug: f.Slug, Content: f.Content,
		Tags: parseTags(f.Tags), Draft: f.Draft, IsPage: f.IsPage, CategoryID: f.CategoryID, Private: f.Private, CommentsOff: f.CommentsOff}
	if f.Date != "" {
		if t, err := time.ParseInLocation("2006-01-02T15:04", f.Date, time.Local); err == nil {
			p.CreatedAt = t
		}
	}
	saved, err := a.store.SavePostIf(p, f.Rev)
	var ce *ConflictError
	if errors.As(err, &ce) {
		// 不保存，把两边的不同列出来让用户选；再点一次保存就是用这里的内容覆盖
		c := newEditConflict(ce.Current, p, a.categoryNames())
		f.DraftBase, f.Rev = f.Rev, ce.Current.rev()
		showForm(http.StatusConflict, "", c)
		return
	} else if errors.Is(err, ErrNotFound) {
		a.notFound(w, r)
		return
	} else if errors.Is(err, ErrCategoryNotFound) {
		editErr("选择的分类已经不存在了，请重新选择。")
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/admin/edit/%d?ok=saved", saved.ID), http.StatusSeeOther)
}

// handleDelete 删除文章：移到回收站。
func (a *App) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	if _, err := a.store.TrashPost(id); err != nil {
		if errors.Is(err, ErrNotFound) {
			http.Redirect(w, r, "/admin", http.StatusSeeOther)
			return
		}
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin?ok=trashed&undo=p"+strconv.Itoa(id), http.StatusSeeOther)
}

func (a *App) handlePreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, RenderMarkdown(r.FormValue("content")))
}

var imageTypes = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

var errBadImage = errors.New("只支持 JPG、PNG、GIF、WebP 图片")

// saveImage 检查文件内容确实是图片，保存到 uploads/子目录 下，返回访问地址。
func (a *App) saveImage(r io.Reader, sub string) (string, error) {
	head := make([]byte, 512)
	n, _ := io.ReadFull(r, head)
	ext, ok := imageTypes[http.DetectContentType(head[:n])]
	if !ok {
		return "", errBadImage
	}
	dir := filepath.Join(a.uploadDir, filepath.FromSlash(sub))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := randomHex(8) + ext
	path := filepath.Join(dir, name)
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, io.MultiReader(bytes.NewReader(head[:n]), r))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return "", err
	}
	return "/uploads/" + sub + "/" + name, nil
}

// ---------- 头像 ----------

func (a *App) removeAvatarFile(u string) {
	if !strings.HasPrefix(u, "/uploads/avatar/") || strings.Contains(u, "..") {
		return
	}
	_ = os.Remove(filepath.Join(a.uploadDir, filepath.FromSlash(strings.TrimPrefix(u, "/uploads/"))))
}

func (a *App) settingsError(w http.ResponseWriter, r *http.Request, msg string) {
	d := a.adminBase(r)
	d.Title = "站点设置"
	d.Error = msg
	a.render(w, http.StatusBadRequest, "settings.html", d)
}

func (a *App) handleAvatar(w http.ResponseWriter, r *http.Request) {
	file, _, err := r.FormFile("avatar")
	if err != nil {
		a.settingsError(w, r, "请先选择一张图片（JPG、PNG、GIF、WebP，最大 10MB）。")
		return
	}
	defer file.Close()
	u, err := a.saveImage(file, "avatar")
	if errors.Is(err, errBadImage) {
		a.settingsError(w, r, err.Error()+"。")
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}
	st := a.store.Settings()
	old := st.Avatar
	st.Avatar = u
	if err := a.store.UpdateSettings(st); err != nil {
		a.serverError(w, r, err)
		return
	}
	a.removeAvatarFile(old)
	http.Redirect(w, r, "/admin/settings?ok=avatar", http.StatusSeeOther)
}

func (a *App) handleAvatarRemove(w http.ResponseWriter, r *http.Request) {
	st := a.store.Settings()
	old := st.Avatar
	st.Avatar = ""
	if err := a.store.UpdateSettings(st); err != nil {
		a.serverError(w, r, err)
		return
	}
	a.removeAvatarFile(old)
	http.Redirect(w, r, "/admin/settings?ok=avatar_removed", http.StatusSeeOther)
}

// ---------- 分类管理 ----------

func (a *App) categoryPage(w http.ResponseWriter, r *http.Request, status int, errMsg string, editID int, editName string) {
	cats, err := a.store.Categories()
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	d := a.adminBase(r)
	d.Title = "分类管理"
	d.Categories = cats
	d.Error = errMsg
	d.EditCatID, d.EditCatName = editID, editName
	a.render(w, status, "admin_categories.html", d)
}

func (a *App) handleAdminCategories(w http.ResponseWriter, r *http.Request) {
	a.categoryPage(w, r, http.StatusOK, "", 0, "")
}

func categoryErrMsg(err error) string {
	if errors.Is(err, ErrCategoryDuplicate) || errors.Is(err, ErrCategoryName) || errors.Is(err, ErrCategoryNotFound) {
		return err.Error() + "。"
	}
	return ""
}

func (a *App) handleCreateCategory(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("name")
	if _, err := a.store.CreateCategory(name); err != nil {
		if msg := categoryErrMsg(err); msg != "" {
			a.categoryPage(w, r, http.StatusBadRequest, msg, 0, name)
			return
		}
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/categories?ok=cat_created", http.StatusSeeOther)
}

func (a *App) handleRenameCategory(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	name := r.FormValue("name")
	if err := a.store.RenameCategory(id, name); err != nil {
		if msg := categoryErrMsg(err); msg != "" {
			a.categoryPage(w, r, http.StatusBadRequest, msg, id, name)
			return
		}
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/categories?ok=cat_renamed", http.StatusSeeOther)
}

func (a *App) handleDeleteCategory(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	if _, err := a.store.DeleteCategory(id); err != nil && !errors.Is(err, ErrCategoryNotFound) {
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/categories?ok=cat_deleted", http.StatusSeeOther)
}

// handleBackup 下载备份：数据库快照 +（默认）所有附件，打包成 tar.gz。
func (a *App) handleBackup(w http.ResponseWriter, r *http.Request) {
	withFiles := r.FormValue("files") != "0"
	name := "goblog-backup-" + time.Now().Format("20060102-150405") + ".tar.gz"
	if !withFiles {
		name = "goblog-db-" + time.Now().Format("20060102-150405") + ".tar.gz"
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	extendDeadline(w, 2*time.Hour)
	cw := &countWriter{w: w}
	if err := writeBackup(cw, a.store, a.dataDir, a.uploadDir, withFiles); err != nil {
		log.Printf("生成备份失败: %v", err)
		if cw.n > 0 {
			// 已经发出去一部分：直接断开连接，让浏览器显示下载失败，而不是留下一个残缺的备份
			panic(http.ErrAbortHandler)
		}
		w.Header().Del("Content-Disposition")
		a.errorPage(w, r, http.StatusInternalServerError, "生成备份失败，请查看服务器日志。")
	}
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// handleRestore 上传备份文件并恢复。上传是流式写到磁盘的，不占内存。
func (a *App) handleRestore(w http.ResponseWriter, r *http.Request) {
	wantJSON := strings.Contains(r.Header.Get("Accept"), "application/json")
	fail := func(code int, msg string) {
		if wantJSON {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
			return
		}
		a.errorPage(w, r, code, msg)
	}
	if !a.restoreMu.TryLock() {
		fail(http.StatusConflict, "已经有一个恢复任务在进行，请稍后再试。")
		return
	}
	defer a.restoreMu.Unlock()
	// 备份文件可能有几个 GB，不能受默认 2 分钟的读写时限限制
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(2 * time.Hour))
	extendDeadline(w, 3*time.Hour)

	sess, _ := a.session(r)
	want := a.csrfToken(sess)
	csrfOK := r.Header.Get("X-CSRF-Token") != "" // 带请求头的已经在 admin() 里校验过
	mr, err := r.MultipartReader()
	if err != nil {
		fail(http.StatusBadRequest, "请选择备份文件。")
		return
	}
	var tmpPath string
	defer func() {
		if tmpPath != "" {
			os.Remove(tmpPath)
		}
	}()
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				fail(http.StatusRequestEntityTooLarge, "备份文件太大（最大 8 GB）。")
			} else {
				fail(http.StatusBadRequest, "上传中断，请重试。")
			}
			return
		}
		switch part.FormName() {
		case "csrf":
			if !csrfOK {
				b, _ := io.ReadAll(io.LimitReader(part, 256))
				csrfOK = want != "" && hmac.Equal(b, []byte(want))
			}
		case "backup":
			if !csrfOK {
				part.Close()
				fail(http.StatusForbidden, "安全校验失败（CSRF），请刷新页面后重试。")
				return
			}
			if part.FileName() == "" || tmpPath != "" {
				break
			}
			f, err := os.CreateTemp(a.dataDir, ".upload-restore-")
			if err != nil {
				part.Close()
				a.serverError(w, r, err)
				return
			}
			tmpPath = f.Name()
			_, err = io.Copy(f, part)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				part.Close()
				var mbe *http.MaxBytesError
				if errors.As(err, &mbe) {
					fail(http.StatusRequestEntityTooLarge, "备份文件太大（最大 8 GB）。")
				} else {
					fail(http.StatusBadRequest, "上传中断，请重试。")
				}
				return
			}
		}
		part.Close()
	}
	if !csrfOK {
		fail(http.StatusForbidden, "安全校验失败（CSRF），请刷新页面后重试。")
		return
	}
	if tmpPath == "" {
		fail(http.StatusBadRequest, "请选择备份文件。")
		return
	}
	start := time.Now()
	res, err := restoreBackup(a.store, tmpPath, a.dataDir, a.uploadDir)
	a.backfillHashes()
	if err != nil {
		log.Printf("从备份恢复失败: %v", err)
		if res != nil { // 数据库已经恢复，只是附件有问题
			a.filesChanged("web", "从备份恢复了数据")
		}
		fail(http.StatusBadRequest, err.Error())
		return
	}
	a.filesChanged("web", "从备份恢复了数据")
	log.Printf("已从备份恢复：%d 篇文章，%d 个分类，%d 个附件（写入 %d 个文件），用时 %v；恢复前的数据库保存在 %s",
		res.Posts, res.Categories, res.Files, res.FilesWritten, time.Since(start).Round(time.Millisecond), res.SafetyBackup)
	if !wantJSON {
		http.Redirect(w, r, "/admin/backups?ok=restored", http.StatusSeeOther)
		return
	}
	msg := fmt.Sprintf("已恢复 %d 篇文章、%d 个分类、%d 个附件。", res.Posts, res.Categories, res.Files)
	if !res.WithFiles {
		msg += "这个备份只有数据库，不含附件文件。"
	}
	rel, _ := filepath.Rel(a.dataDir, res.SafetyBackup)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "message": msg, "safety": filepath.ToSlash(rel), "result": res})
}

func (a *App) handleSettingsForm(w http.ResponseWriter, r *http.Request) {
	d := a.adminBase(r)
	d.Title = "站点设置"
	a.render(w, http.StatusOK, "settings.html", d)
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request) {
	d := a.adminBase(r)
	d.Title = "站点设置"
	per, _ := strconv.Atoi(r.FormValue("posts_per_page"))
	st := Settings{
		Title:        strings.TrimSpace(r.FormValue("title")),
		Subtitle:     strings.TrimSpace(r.FormValue("subtitle")),
		Author:       strings.TrimSpace(r.FormValue("author")),
		BaseURL:      strings.TrimRight(strings.TrimSpace(r.FormValue("base_url")), "/"),
		Footer:       strings.TrimSpace(r.FormValue("footer")),
		PostsPerPage: per,
		Avatar:       a.store.Settings().Avatar, // 头像单独上传，这里保留原值
		// 评论设置在单独的表单里改，这里保留原值
		CommentMode:   a.store.Settings().CommentMode,
		CommentNotify: a.store.Settings().CommentNotify,
	}
	fail := func(msg string) {
		d.Site = st
		d.Error = msg
		a.render(w, http.StatusBadRequest, "settings.html", d)
	}
	if st.Title == "" {
		fail("站点标题不能为空。")
		return
	}
	if st.BaseURL != "" && !strings.HasPrefix(st.BaseURL, "http://") && !strings.HasPrefix(st.BaseURL, "https://") {
		fail("站点地址需要以 http:// 或 https:// 开头。")
		return
	}
	if err := a.store.UpdateSettings(st); err != nil {
		fail("保存失败：" + err.Error())
		return
	}
	http.Redirect(w, r, "/admin/settings?ok=settings", http.StatusSeeOther)
}

// ---------- 路由与中间件 ----------

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()

	static, _ := fs.Sub(staticFS, "static")
	staticHandler := http.StripPrefix("/static/", http.FileServerFS(static))
	mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=604800")
		staticHandler.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /uploads/", a.handleUploads)

	mux.HandleFunc("GET /{$}", a.handleIndex)
	mux.HandleFunc("GET /post/{slug}", a.handlePost)
	mux.HandleFunc("GET /tag/{tag}", a.handleTag)
	mux.HandleFunc("GET /category/{id}", a.handleCategory)
	mux.HandleFunc("GET /categories", a.handleCategories)
	mux.HandleFunc("GET /tags", a.handleTags)
	mux.HandleFunc("GET /archive", a.handleArchive)
	mux.HandleFunc("GET /feed.xml", a.handleFeed)
	mux.HandleFunc("GET /sitemap.xml", a.handleSitemap)
	mux.HandleFunc("GET /robots.txt", a.handleRobots)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := a.store.Ping(ctx); err != nil {
			http.Error(w, "database error", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok")
	})

	mux.HandleFunc("GET /login", a.handleLoginForm)
	mux.HandleFunc("POST /login/code", a.handleSendCode)
	mux.HandleFunc("POST /login/verify", a.handleVerifyCode)
	mux.HandleFunc("POST /logout", a.admin(a.handleLogout))
	mux.HandleFunc("POST /login/passkey/options", a.handlePasskeyLoginOptions)
	mux.HandleFunc("POST /login/passkey", a.handlePasskeyLogin)
	mux.HandleFunc("POST /admin/passkeys/options", a.admin(a.handlePasskeyNew))
	mux.HandleFunc("POST /admin/passkeys", a.admin(a.handlePasskeyAdd))
	mux.HandleFunc("POST /admin/passkeys/{id}/rename", a.admin(a.handlePasskeyRename))
	mux.HandleFunc("POST /admin/passkeys/{id}/delete", a.admin(a.handlePasskeyDelete))
	mux.HandleFunc("GET /admin/codes/events", a.admin(a.handleCodeEvents))
	mux.HandleFunc("GET /admin/devices", a.admin(a.handleDevices))
	mux.HandleFunc("POST /admin/devices/others/revoke", a.admin(a.handleRevokeOthers))
	mux.HandleFunc("POST /admin/devices/{id}/revoke", a.admin(a.handleRevokeDevice))
	mux.HandleFunc("GET /admin/categories", a.admin(a.handleAdminCategories))
	mux.HandleFunc("POST /admin/categories", a.admin(a.handleCreateCategory))
	mux.HandleFunc("POST /admin/categories/{id}/rename", a.admin(a.handleRenameCategory))
	mux.HandleFunc("POST /admin/categories/{id}/delete", a.admin(a.handleDeleteCategory))
	mux.HandleFunc("GET /admin/files", a.admin(a.handleFiles))
	mux.HandleFunc("GET /admin/files/events", a.admin(a.handleFileEvents))
	mux.HandleFunc("GET /admin/files.json", a.admin(a.handleFilesJSON))
	mux.HandleFunc("GET /admin/export", a.admin(a.handleExport))
	mux.HandleFunc("GET /admin/export.pdf", a.admin(a.handleExportPDF))
	mux.HandleFunc("POST /admin/files/{id}/delete", a.admin(a.handleDeleteFile))
	mux.HandleFunc("POST /admin/files/bulk", a.admin(a.handleFilesBulk))
	mux.HandleFunc("GET /admin/trash", a.admin(a.handleTrash))
	mux.HandleFunc("POST /admin/trash/posts/{id}/restore", a.admin(a.handleRestorePost))
	mux.HandleFunc("POST /admin/trash/posts/{id}/delete", a.admin(a.handlePurgePost))
	mux.HandleFunc("POST /admin/trash/files/{id}/restore", a.admin(a.handleRestoreFile))
	mux.HandleFunc("POST /admin/trash/files/{id}/delete", a.admin(a.handlePurgeFile))
	mux.HandleFunc("POST /admin/trash/empty", a.admin(a.handleEmptyTrash))
	mux.HandleFunc("POST /admin/trash/bulk", a.admin(a.handleTrashBulk))
	mux.HandleFunc("POST /admin/bulk", a.admin(a.handleBulk))
	mux.HandleFunc("POST /comments", a.handleComment)
	mux.HandleFunc("GET /admin/comments", a.admin(a.handleAdminComments))
	mux.HandleFunc("POST /admin/comments/bulk", a.admin(a.handleCommentsBulk))
	mux.HandleFunc("POST /admin/comments/{id}/reply", a.admin(a.handleCommentReply))
	mux.HandleFunc("POST /admin/settings/comments", a.admin(a.handleCommentSettings))
	mux.HandleFunc("POST /admin/avatar", a.admin(a.handleAvatar))
	mux.HandleFunc("POST /admin/avatar/remove", a.admin(a.handleAvatarRemove))

	mux.HandleFunc("GET /admin", a.admin(a.handleAdmin))
	mux.HandleFunc("GET /admin/new", a.admin(a.handleNewForm))
	mux.HandleFunc("POST /admin/new", a.admin(a.handleSave))
	mux.HandleFunc("GET /admin/edit/{id}", a.admin(a.handleEditForm))
	mux.HandleFunc("POST /admin/edit/{id}", a.admin(a.handleSave))
	mux.HandleFunc("POST /admin/delete/{id}", a.admin(a.handleDelete))
	mux.HandleFunc("POST /admin/preview", a.admin(a.handlePreview))
	mux.HandleFunc("POST /admin/upload", a.admin(a.handleUpload))
	mux.HandleFunc("POST /admin/upload/check", a.admin(a.handleUploadCheck))
	mux.HandleFunc("GET /custom.css", a.serveCustom("css"))
	mux.HandleFunc("GET /custom.js", a.serveCustom("js"))
	mux.HandleFunc("POST /admin/settings/code", a.admin(a.handleCustomCode))
	mux.HandleFunc("GET /admin/settings", a.admin(a.handleSettingsForm))
	mux.HandleFunc("POST /admin/settings", a.admin(a.handleSettings))
	mux.HandleFunc("POST /admin/backup", a.admin(a.handleBackup))
	mux.HandleFunc("GET /admin/history/{id}", a.admin(a.handleHistory))
	mux.HandleFunc("POST /admin/history/{id}/clear", a.admin(a.handleHistoryClear))
	mux.HandleFunc("POST /admin/history/{id}/{rev}/restore", a.admin(a.handleHistoryRestore))
	mux.HandleFunc("GET /admin/backups", a.admin(a.handleBackupsPage))
	mux.HandleFunc("POST /admin/backups/create", a.admin(a.handleBackupCreate))
	mux.HandleFunc("POST /admin/backups/schedule", a.admin(a.handleBackupSchedule))
	mux.HandleFunc("GET /admin/backups/file/{name}", a.admin(a.handleBackupDownload))
	mux.HandleFunc("POST /admin/backups/file/{name}/delete", a.admin(a.handleBackupDelete))
	mux.HandleFunc("POST /admin/backups/file/{name}/restore", a.admin(a.handleBackupRestore))
	mux.HandleFunc("POST /admin/restore", a.admin(a.handleRestore))

	mux.HandleFunc("/", a.notFound)

	return a.logRequests(a.securityHeaders(a.withSessionMemo(mux)))
}

func (a *App) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Content-Security-Policy", a.contentSecurityPolicy(r.URL.Path))
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

// Unwrap 让 http.ResponseController 能拿到底层连接（用于推送和大文件）。
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (a *App) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		// 静态文件和容器每 30 秒一次的健康检查（正常时）不记日志
		if !strings.HasPrefix(r.URL.Path, "/static/") && !(r.URL.Path == "/healthz" && rec.status == 200) {
			log.Printf("%s %s %d %s %s", r.Method, r.URL.RequestURI(), rec.status, time.Since(start).Round(time.Millisecond), a.clientIP(r))
		}
	})
}

// ContentHTML 是可视化编辑器的初始内容：和文章页用同一个渲染器，所见即所得。
func (f *PostForm) ContentHTML() template.HTML {
	return template.HTML(RenderMarkdown(f.Content))
}
