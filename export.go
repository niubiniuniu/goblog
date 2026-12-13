package main

import (
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 一次最多导出多少篇。浏览器排版几百篇长文会很慢，200 已经足够一本书。
const maxExportPosts = 200

// ExportData 是导出页（打印成 PDF）的模板数据。
type ExportData struct {
	Site      Settings
	AssetVer  string
	DocTitle  string // <title>，浏览器“另存为 PDF”时默认用它当文件名
	Posts     []ExportPost
	IDs       string // 逗号分隔，供页面上的选项表单回传
	Order     string // old | new
	Cover     bool
	TOC       bool
	Single    bool
	Words     int
	FirstDate time.Time
	LastDate  time.Time
	Exported  time.Time
	Missing   int          // 选中但已被删除的篇数
	PDFURL    template.URL // 按当前选项下载 PDF 的地址
}

type ExportPost struct {
	PostView
	Num int
}

// parseExportIDs 同时接受 ?id=1&id=2（表单多选）和 ?ids=1,2（链接）两种写法，去重并保留顺序。
func parseExportIDs(r *http.Request) ([]int, error) {
	var raw []string
	q := r.URL.Query()
	raw = append(raw, q["id"]...)
	for _, s := range q["ids"] {
		raw = append(raw, strings.Split(s, ",")...)
	}
	seen := map[int]bool{}
	var ids []int
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("文章编号“%s”不正确", clip(s, 20))
		}
		if !seen[n] {
			seen[n] = true
			ids = append(ids, n)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("请先勾选要导出的文章")
	}
	if len(ids) > maxExportPosts {
		return nil, fmt.Errorf("一次最多导出 %d 篇，当前选了 %d 篇", maxExportPosts, len(ids))
	}
	return ids, nil
}

// exportFileName 生成默认文件名：去掉文件系统不允许的字符。
func exportFileName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return '-'
		}
		if r < 32 {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if utf8.RuneCountInString(s) > 80 {
		s = clip(s, 80)
	}
	if s == "" {
		s = "文章"
	}
	return s
}

// prepareExport 读取并整理要导出的文章，网页版和 PDF 版共用。
func (a *App) prepareExport(r *http.Request) (*ExportData, int, error) {
	ids, err := parseExportIDs(r)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	q := r.URL.Query()
	d := &ExportData{Site: a.store.Settings(), AssetVer: a.assetVer, Exported: time.Now(), Order: "old"}
	if q.Get("order") == "new" {
		d.Order = "new"
	}
	var posts []Post
	for _, id := range ids {
		p, err := a.store.PostByID(id)
		if errors.Is(err, ErrNotFound) {
			d.Missing++
			continue
		}
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		posts = append(posts, p)
	}
	if len(posts) == 0 {
		return nil, http.StatusNotFound, errors.New("选中的文章都不存在了，可能已被删除。")
	}
	sort.SliceStable(posts, func(i, j int) bool {
		if d.Order == "new" {
			return posts[i].CreatedAt.After(posts[j].CreatedAt)
		}
		return posts[i].CreatedAt.Before(posts[j].CreatedAt)
	})

	d.Single = len(posts) == 1
	// 默认：多篇带封面和目录，单篇不带。
	d.Cover, d.TOC = !d.Single, !d.Single
	// 复选框前面放了同名的隐藏 0，勾选时会同时提交 0 和 1，取最后一个值。
	last := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[len(v)-1]
		}
		return ""
	}
	if v := last("cover"); v != "" {
		d.Cover = v == "1"
	}
	if v := last("toc"); v != "" {
		d.TOC = v == "1" && !d.Single
	}

	strIDs := make([]string, 0, len(posts))
	for i, p := range posts {
		v := view(p)
		v.Words = countWords(htmlToText(p.HTML))
		d.Words += v.Words
		d.Posts = append(d.Posts, ExportPost{PostView: v, Num: i + 1})
		strIDs = append(strIDs, strconv.Itoa(p.ID))
		if d.FirstDate.IsZero() || p.CreatedAt.Before(d.FirstDate) {
			d.FirstDate = p.CreatedAt
		}
		if p.CreatedAt.After(d.LastDate) {
			d.LastDate = p.CreatedAt
		}
	}
	d.IDs = strings.Join(strIDs, ",")
	d.PDFURL = template.URL("/admin/export.pdf?" + exportQuery(d))
	if d.Single {
		d.DocTitle = exportFileName(posts[0].Title)
	} else {
		d.DocTitle = exportFileName(d.Site.Title + "-文章合集-" + d.Exported.Format("2006-01-02"))
	}
	return d, http.StatusOK, nil
}

// exportQuery 生成带当前选项的查询串，导出页上的“下载 PDF”用。
func exportQuery(d *ExportData) string {
	v := url.Values{}
	v.Set("ids", d.IDs)
	v.Set("order", d.Order)
	b := func(x bool) string {
		if x {
			return "1"
		}
		return "0"
	}
	v.Set("cover", b(d.Cover))
	v.Set("toc", b(d.TOC))
	return v.Encode()
}

// handleExport 导出预览页：可以调整选项、下载 PDF，也可以用浏览器打印。
func (a *App) handleExport(w http.ResponseWriter, r *http.Request) {
	d, code, err := a.prepareExport(r)
	if err != nil {
		if code == http.StatusInternalServerError {
			a.serverError(w, r, err)
		} else {
			a.errorPage(w, r, code, err.Error())
		}
		return
	}
	var buf strings.Builder
	if err := a.exportTpl.ExecuteTemplate(&buf, "export.html", d); err != nil {
		a.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(buf.String()))
}

// 同时最多生成两份 PDF，避免几百篇长文同时导出把内存吃满。
var pdfSlots = make(chan struct{}, 2)

// handleExportPDF 直接生成 PDF 文件下载。
func (a *App) handleExportPDF(w http.ResponseWriter, r *http.Request) {
	d, code, err := a.prepareExport(r)
	if err != nil {
		if code == http.StatusInternalServerError {
			log.Printf("导出 PDF 失败: %v", err)
			err = errors.New("读取文章失败，请稍后重试")
		}
		http.Error(w, err.Error(), code)
		return
	}
	select {
	case pdfSlots <- struct{}{}:
		defer func() { <-pdfSlots }()
	case <-r.Context().Done():
		return
	}
	start := time.Now()
	data, err := buildExportPDF(d, a.baseURL(r), a.uploadDir)
	if err != nil {
		log.Printf("生成 PDF 失败: %v", err)
		http.Error(w, "生成 PDF 失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("导出 PDF：%d 篇，%d 页，%s，用时 %v", len(d.Posts), pdfPageCount(data), humanSize(int64(len(data))), time.Since(start).Round(time.Millisecond))
	name := d.DocTitle + ".pdf"
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="export.pdf"; filename*=UTF-8''`+url.PathEscape(name))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

// exportFuncs 是导出页额外用到的模板函数。
func exportFuncs(base template.FuncMap) template.FuncMap {
	f := template.FuncMap{}
	for k, v := range base {
		f[k] = v
	}
	f["sameDay"] = func(a, b time.Time) bool { return a.Local().Format("20060102") == b.Local().Format("20060102") }
	return f
}
