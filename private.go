package main

import (
	"net/http"
	"regexp"
	"strings"
	"sync"
)

// 非公开文章：只有登录后才能看到。它引用的附件（只被非公开文章、草稿或回收站里的文章引用时）
// 也只有登录后才能打开；同时被公开文章引用的附件照常公开。

var uploadRefRe = regexp.MustCompile(`/uploads/([A-Za-z0-9_\-./%]+)`)

// uploadRefs 统计附件被哪些文章引用：pub 是被公开文章引用的，hidden 是只被非公开文章、草稿或回收站里的文章引用的。
func (s *Store) uploadRefs() (pub, hidden map[string]bool, err error) {
	rows, err := s.db.Query(`SELECT content, draft = 0 AND private = 0 AND deleted_at = 0 FROM posts WHERE instr(content, '/uploads/') > 0`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	pub, hidden = map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var content string
		var public bool
		if err := rows.Scan(&content, &public); err != nil {
			return nil, nil, err
		}
		for _, m := range uploadRefRe.FindAllStringSubmatch(content, -1) {
			p := strings.TrimRight(m[1], ".")
			if public {
				pub[p] = true
			} else {
				hidden[p] = true
			}
		}
	}
	for p := range pub {
		delete(hidden, p)
	}
	return pub, hidden, rows.Err()
}

// protectedUploads 返回需要登录才能打开的附件路径（相对 uploads/）：
// 手动设为非公开的，加上只被非公开内容引用的。
func (s *Store) protectedUploads() (map[string]bool, error) {
	_, hidden, err := s.uploadRefs()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT path FROM attachments WHERE private = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		hidden[p] = true
	}
	return hidden, rows.Err()
}

// SetAttachmentsPrivate 把附件设为非公开 / 公开，返回实际改动的数量。
func (s *Store) SetAttachmentsPrivate(ids []int, private bool) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	args := []any{private, private}
	marks := make([]string, len(ids))
	for i, id := range ids {
		marks[i] = "?"
		args = append(args, id)
	}
	res, err := s.db.Exec(`UPDATE attachments SET private = ? WHERE private <> ? AND id IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.postsGen.Add(1) // 让“哪些附件需要登录”的缓存失效
	}
	return int(n), nil
}

type uploadGuard struct {
	mu  sync.Mutex
	gen int64
	set map[string]bool
}

// uploadProtected 判断这个附件是否需要登录才能打开。结果按文章变动缓存。
func (a *App) uploadProtected(rel string) bool {
	g := &a.guard
	gen := a.store.postsGen.Load()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.set == nil || g.gen != gen {
		set, err := a.store.protectedUploads()
		if err != nil {
			return false
		}
		g.set, g.gen = set, gen
	}
	return g.set[rel]
}

// isNavigation 判断是不是在浏览器地址栏里直接打开（而不是页面里的图片、脚本等子请求）。
func isNavigation(r *http.Request) bool {
	if m := r.Header.Get("Sec-Fetch-Mode"); m != "" {
		return m == "navigate"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// privateFileNotice 访客打开非公开附件的链接时显示：提示登录，登录后回到这个附件。
func (a *App) privateFileNotice(w http.ResponseWriter, r *http.Request) {
	d := a.base(r)
	d.Title = "需要登录"
	d.Status = http.StatusForbidden
	d.Message = "这个附件没有公开，登录后才能查看。"
	d.LoginNext = r.URL.Path
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Header().Set("Cache-Control", "private, no-store")
	a.render(w, http.StatusForbidden, "error.html", d)
}

// privateNotice 访客打开非公开文章时显示：不透露标题，提示登录。
func (a *App) privateNotice(w http.ResponseWriter, r *http.Request) {
	d := a.base(r)
	d.Title = "需要登录"
	d.Status = http.StatusForbidden
	d.Message = "这篇文章没有公开，登录后才能查看。"
	d.LoginNext = r.URL.Path
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Header().Set("Cache-Control", "private, no-store")
	a.render(w, http.StatusForbidden, "error.html", d)
}
