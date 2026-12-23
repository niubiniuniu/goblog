package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ============================================================
// 实时推送：附件有变化时通知所有打开着“附件”页面的浏览器
// 网页上传/删除会立即通知；命令行修改后会给运行中的进程发 SIGUSR1，
// 另外每 2 秒检查一次数据库里的版本号作为兜底。
// ============================================================

type fileEvent struct {
	Version int    `json:"version"`
	Message string `json:"message"`
	Source  string `json:"source"`
}

type fileHub struct {
	store *Store
	mu    sync.Mutex
	subs  map[chan fileEvent]struct{}
	last  int
	kick  chan struct{}
	done  chan struct{}
	once  sync.Once
}

func newFileHub(store *Store) *fileHub {
	h := &fileHub{store: store, subs: map[chan fileEvent]struct{}{}, kick: make(chan struct{}, 1), done: make(chan struct{})}
	h.last, _, _ = store.FilesVersion()
	go h.loop()
	return h
}

func (h *fileHub) loop() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-h.done:
			return
		case <-t.C:
			h.mu.Lock()
			n := len(h.subs)
			h.mu.Unlock()
			if n == 0 {
				continue
			}
		case <-h.kick:
		}
		h.check()
	}
}

func (h *fileHub) check() {
	v, msg, src := h.store.FilesVersion()
	h.mu.Lock()
	defer h.mu.Unlock()
	if v == h.last {
		return
	}
	if src == "cli" { // 命令行可能改了附件的公开 / 非公开：让访问控制缓存失效
		h.store.postsGen.Add(1)
	}
	h.last = v
	ev := fileEvent{Version: v, Message: msg, Source: src}
	for ch := range h.subs {
		select {
		case ch <- ev:
		default: // 浏览器太慢就跳过这一次，下次事件会带上最新版本号
		}
	}
}

// notify 立即检查一次（网页修改后调用，或收到 SIGUSR1 时调用）。
func (h *fileHub) notify() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

func (h *fileHub) subscribe() chan fileEvent {
	ch := make(chan fileEvent, 4)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *fileHub) unsubscribe(ch chan fileEvent) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

// close 在服务关闭时结束所有推送连接。
func (h *fileHub) close() { h.once.Do(func() { close(h.done) }) }

// changed 记录一次附件变化并通知网页。
func (a *App) filesChanged(source, msg string) {
	if err := a.store.BumpFiles(source, msg); err != nil {
		log.Printf("记录附件变更失败: %v", err)
	}
	a.files.notify()
}

// handleFileEvents 是 Server-Sent Events 推送接口。
func (a *App) handleFileEvents(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no") // 让 Nginx 不要缓冲
	ch := a.files.subscribe()
	defer a.files.unsubscribe(ch)

	write := func(s string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(time.Minute))
		if _, err := io.WriteString(w, s); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	send := func(ev fileEvent) bool {
		b, _ := json.Marshal(ev)
		return write("event: files\ndata: " + string(b) + "\n\n")
	}
	v, msg, src := a.store.FilesVersion()
	if !write("retry: 3000\n\n") || !send(fileEvent{Version: v, Message: msg, Source: src}) {
		return
	}
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-a.files.done:
			return
		case ev := <-ch:
			if !send(ev) {
				return
			}
		case <-ping.C:
			if !write(": ping\n\n") {
				return
			}
		}
	}
}

// ============================================================
// 上传
// ============================================================

func (a *App) maxUpload() int64 { return int64(a.cfg().MaxUploadMB) << 20 }

// saveUpload 把上传的文件保存到 uploads/年/月/随机名.后缀，并登记到附件表。
// 内容和已有附件完全一样时，删掉刚收到的这份，返回已有的附件（dup = true）。
func (a *App) saveUpload(r io.Reader, origName string) (Attachment, bool, bool, error) {
	name := cleanFileName(origName)
	head := make([]byte, 512)
	n, _ := io.ReadFull(r, head)
	ext := fileExt(name)
	if ext == "" {
		ext = sniffExt(head[:n])
	}
	sub := time.Now().Format("2006/01")
	dir := filepath.Join(a.uploadDir, filepath.FromSlash(sub))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Attachment{}, false, false, err
	}
	disk := randomHex(8)
	if ext != "" {
		disk += "." + ext
	}
	// 先写到 . 开头的临时文件，收完再改名：网页、备份都不会碰到传了一半的文件
	final := filepath.Join(dir, disk)
	fp := filepath.Join(dir, uploadTmpPrefix+disk)
	out, err := os.OpenFile(fp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return Attachment{}, false, false, err
	}
	h := sha256.New()
	written, err := io.Copy(io.MultiWriter(out, h), io.MultiReader(bytes.NewReader(head[:n]), r))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && written == 0 {
		err = errEmptyFile
	}
	if err != nil {
		os.Remove(fp)
		return Attachment{}, false, false, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	a.uploadMu.Lock()
	defer a.uploadMu.Unlock()
	if old, err := a.store.AttachmentByHash(sum, written); err == nil {
		if reused, restored, err := a.reuseAttachment(old); err == nil {
			os.Remove(fp)
			return reused, true, restored, nil
		}
	}
	if err := os.Rename(fp, final); err != nil {
		os.Remove(fp)
		return Attachment{}, false, false, err
	}
	at, err := a.store.AddAttachment(Attachment{Path: sub + "/" + disk, Name: name, Size: written, Mime: mimeOf(ext), SHA256: sum})
	if err != nil {
		os.Remove(final)
	}
	return at, false, false, err
}

var errEmptyFile = errors.New("文件是空的")

func sniffExt(head []byte) string {
	switch ct := http.DetectContentType(head); {
	case strings.HasPrefix(ct, "image/jpeg"):
		return "jpg"
	case strings.HasPrefix(ct, "image/png"):
		return "png"
	case strings.HasPrefix(ct, "image/gif"):
		return "gif"
	case strings.HasPrefix(ct, "image/webp"):
		return "webp"
	case strings.HasPrefix(ct, "application/pdf"):
		return "pdf"
	case strings.HasPrefix(ct, "application/zip"):
		return "zip"
	case strings.HasPrefix(ct, "text/plain"):
		return "txt"
	}
	return ""
}

const uploadTmpPrefix = ".uploading-"

type uploadResult struct {
	ID       int    `json:"id"`
	Dup      bool   `json:"dup,omitempty"`      // 已经有同样内容的文件，直接用了已有的附件
	Restored bool   `json:"restored,omitempty"` // 已有的那个在回收站里，顺便恢复了
	URL      string `json:"url"`
	Name     string `json:"name"`
	Size     string `json:"size"`
	IsImage  bool   `json:"isImage"`
	Private  bool   `json:"private,omitempty"` // 已有的附件设成了非公开，访客看不到
	Error    string `json:"error,omitempty"`
}

// handleUpload 接收一个或多个文件（字段名 file），以流的方式写盘，支持大文件。
func (a *App) handleUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(time.Hour)) // 大文件上传需要更长时间
	_ = rc.SetWriteDeadline(time.Now().Add(time.Hour))
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
	mr, err := r.MultipartReader()
	if err != nil {
		fail(http.StatusBadRequest, "上传格式不对")
		return
	}
	var results []uploadResult
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			fail(http.StatusRequestEntityTooLarge, fmt.Sprintf("上传失败：文件太大（单次最多 %d MB），或网络中断", a.cfg().MaxUploadMB))
			return
		}
		if part.FormName() != "file" || part.FileName() == "" {
			part.Close()
			continue
		}
		att, dup, restored, err := a.saveUpload(part, part.FileName())
		part.Close()
		if err != nil {
			var mbe *http.MaxBytesError
			switch {
			case errors.As(err, &mbe):
				fail(http.StatusRequestEntityTooLarge, fmt.Sprintf("文件太大了，单次最多 %d MB", a.cfg().MaxUploadMB))
			case errors.Is(err, errEmptyFile):
				fail(http.StatusBadRequest, "“"+cleanFileName(part.FileName())+"”是空文件")
			default:
				log.Printf("保存上传文件失败: %v", err)
				fail(http.StatusInternalServerError, "保存文件失败")
			}
			return
		}
		res := uploadResultOf(att)
		res.Dup, res.Restored = dup, restored
		results = append(results, res)
	}
	if len(results) == 0 {
		fail(http.StatusBadRequest, "没有收到文件")
		return
	}
	fresh := 0
	for _, res := range results {
		if !res.Dup || res.Restored {
			fresh++
		}
	}
	if fresh > 0 { // 全部是秒传（没有新文件）时附件列表没有变化
		msg := "上传了“" + results[0].Name + "”"
		if len(results) > 1 {
			msg = fmt.Sprintf("上传了 %d 个文件", fresh)
		}
		a.filesChanged("web", msg)
	}
	if len(results) == 1 { // 兼容只传一个文件的旧接口
		_ = json.NewEncoder(w).Encode(results[0])
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"files": results})
}

// ============================================================
// 下载 /uploads/...：只有图片、音视频、PDF、纯文本在浏览器里直接打开，
// 其他类型一律作为下载，并加上沙箱 CSP，防止上传的网页文件在本站执行脚本。
// ============================================================

func (a *App) handleUploads(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(r.URL.Path, "/uploads/")), "/")
	if rel == "" || rel == "." || strings.HasSuffix(r.URL.Path, "/") || strings.HasPrefix(path.Base(rel), ".") {
		a.notFound(w, r)
		return
	}
	// 非公开附件（手动设置的，或者只被非公开内容引用的）：未登录时，
	// 直接在浏览器里打开链接的提示登录；页面里嵌入的图片等当作不存在。
	protected := !strings.HasPrefix(rel, "avatar/") && a.uploadProtected(rel)
	if protected {
		if _, ok := a.session(r); !ok {
			if isNavigation(r) {
				a.privateFileNotice(w, r)
			} else {
				a.notFound(w, r)
			}
			return
		}
	}
	f, err := os.Open(filepath.Join(a.uploadDir, filepath.FromSlash(rel)))
	if err != nil {
		a.notFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		a.notFound(w, r)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Hour))

	ext := fileExt(rel)
	name := path.Base(rel)
	if n, err := a.store.attachmentName(rel); err == nil {
		name = n
	}
	h := w.Header()
	h.Set("Content-Type", mimeOf(ext))
	if ext == "txt" {
		h.Set("Content-Type", "text/plain; charset=utf-8")
	}
	disp := "attachment"
	if inlineExts[ext] {
		disp = "inline"
	}
	h.Set("Content-Disposition", disp+"; filename*=UTF-8''"+url.PathEscape(name))
	if ext != "pdf" { // 浏览器的 PDF 阅读器在沙箱里无法工作
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'")
	}
	if protected {
		h.Set("Cache-Control", "private, no-store")
	} else {
		// 缓存时间不要太长：附件随时可能被改成非公开
		h.Set("Cache-Control", "public, max-age=600")
	}
	http.ServeContent(w, r, "", st.ModTime(), f)
}

// ============================================================
// 附件管理页
// ============================================================

// FileView 是附件列表里的一项。
type FileView struct {
	Attachment
	KindName string
	Group    string
	SizeText string
	IsImage  bool
	Icon     string
	Link     string // 带域名的完整地址，用于“复制链接”

	AutoPrivate bool // 没手动设为非公开，但只被非公开文章 / 草稿引用，访客同样打不开
	InHistory   bool // 现在没有文章用它，但历史版本里还有
	PublicRefs  bool // 有公开文章在用（设为非公开后，访客在这些文章里看不到它）
}

func fileView(at Attachment) FileView {
	ext := at.Ext()
	return FileView{Attachment: at, KindName: kindName(fileKind(ext)), Group: fileGroup(fileKind(ext)),
		SizeText: humanSize(at.Size), IsImage: isImageExt(ext), Icon: fileIconSVG(ext)}
}

func (a *App) handleFiles(w http.ResponseWriter, r *http.Request) {
	list, err := a.store.Attachments()
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	d := a.adminBase(r)
	d.Title = "附件"
	d.FilesVersion, _, _ = a.store.FilesVersion()
	d.MaxUploadMB = a.cfg().MaxUploadMB
	base := a.baseURL(r)
	pub, hidden, _ := a.store.uploadRefs()
	hist, _ := a.store.historyUploads()
	for _, at := range list {
		v := fileView(at)
		v.Link = base + at.URL()
		v.PublicRefs = pub[at.Path]
		v.InHistory = at.Refs == 0 && hist[at.Path]
		v.AutoPrivate = !at.Private && hidden[at.Path]
		d.Files = append(d.Files, v)
		d.FilesSize += at.Size
	}
	a.render(w, http.StatusOK, "files.html", d)
}

// handleFilesJSON 给编辑器的“从附件库插入”用。
func (a *App) handleFilesJSON(w http.ResponseWriter, r *http.Request) {
	list, err := a.store.Attachments()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "读取附件失败"})
		return
	}
	type item struct {
		ID      int    `json:"id"`
		URL     string `json:"url"`
		Link    string `json:"link"`
		Name    string `json:"name"`
		IsImage bool   `json:"isImage"`
		Group   string `json:"group"`
		Kind    string `json:"kind"`
		Private bool   `json:"private,omitempty"`
		Size    string `json:"size"`
		Date    string `json:"date"`
		Refs    int    `json:"refs"`
		Icon    string `json:"icon"` // 程序生成的 SVG 图标
	}
	out := make([]item, 0, len(list))
	base := a.baseURL(r)
	for _, at := range list {
		v := fileView(at)
		out = append(out, item{ID: at.ID, URL: at.URL(), Link: base + at.URL(), Name: at.Name, IsImage: v.IsImage, Group: v.Group, Private: at.Private,
			Kind: v.KindName, Size: v.SizeText, Date: at.CreatedAt.Local().Format("2006-01-02"), Refs: at.Refs, Icon: v.Icon})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"files": out})
}

// handleDeleteFile 删除附件：移到回收站。
func (a *App) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	at, err := a.store.TrashAttachment(a.uploadDir, a.trashDir, id)
	if err != nil {
		if errors.Is(err, ErrAttachmentNotFound) {
			http.Redirect(w, r, "/admin/files", http.StatusSeeOther)
			return
		}
		a.serverError(w, r, err)
		return
	}
	a.filesChanged("web", "把“"+at.Name+"”移到了回收站")
	http.Redirect(w, r, "/admin/files?ok=trashed&undo=f"+strconv.Itoa(id), http.StatusSeeOther)
}
