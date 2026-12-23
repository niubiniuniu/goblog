package main

import (
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"unicode"
)

// 非公开文章：只有登录后才能看到。它引用的附件（只被非公开文章、草稿或回收站里的文章引用时）
// 也只有登录后才能打开；同时被公开文章引用的附件照常公开。

// uploadPathsIn 找出正文里引用的附件路径（相对 uploads/）。
//
// 手动放进 uploads 的文件可以叫任何名字（中文、空格、括号……），光看正文没法确定文件名到哪里结束，
// 所以在每个可能的结束位置都记一次；多记的不对应任何文件，没有影响。写成 %E5%90… 的也会解码后再记一次。
func uploadPathsIn(content string) map[string]bool {
	const prefix, maxLen = "/uploads/", 600
	out := map[string]bool{}
	add := func(p string) {
		if p == "" {
			return
		}
		out[p] = true
		if t := strings.TrimRight(p, "."); t != "" {
			out[t] = true
		}
		if strings.Contains(p, "%") {
			if u, err := url.PathUnescape(p); err == nil {
				out[u] = true
			}
		}
	}
	for {
		i := strings.Index(content, prefix)
		if i < 0 {
			return out
		}
		content = content[i+len(prefix):]
		rest := content
		if j := strings.IndexByte(rest, '\n'); j >= 0 {
			rest = rest[:j]
		}
		if j := strings.Index(rest, prefix); j >= 0 {
			rest = rest[:j]
		}
		ascii := true // 还在开头那段纯英文数字里
		end := len(rest)
		for j, r := range rest {
			if j > maxLen {
				end = j
				break
			}
			if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-./%", r)) {
				continue
			}
			if ascii || !(unicode.IsLetter(r) || unicode.IsDigit(r)) {
				add(rest[:j])
			}
			ascii = false
		}
		add(rest[:end])
	}
}

// uploadRefs 统计附件被哪些文章引用：pub 是被公开文章引用的，hidden 是只被非公开文章、草稿或回收站里的文章引用的。
func (s *Store) uploadRefs() (pub, hidden map[string]bool, err error) {
	rows, err := s.db.Query(`SELECT content, draft = 0 AND private = 0 AND deleted_at = 0 FROM posts WHERE instr(content, '/uploads/') > 0
		UNION ALL
		-- 非公开文章、草稿的旧版本里用过的附件也不对外公开
		SELECT r.content, 0 FROM revisions r JOIN posts p ON p.id = r.post_id
		WHERE (p.draft = 1 OR p.private = 1) AND instr(r.content, '/uploads/') > 0`)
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
		for p := range uploadPathsIn(content) {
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

// uploadRefCounts 返回每个附件路径被多少篇文章引用（回收站里的不算）。
func (s *Store) uploadRefCounts() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT content FROM posts WHERE deleted_at = 0 AND instr(content, '/uploads/') > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	n := map[string]int{}
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			return nil, err
		}
		for p := range uploadPathsIn(content) {
			n[p]++
		}
	}
	return n, rows.Err()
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
			// 查不出来就当作需要登录，宁可暂时打不开，也不能把非公开附件放出去
			log.Printf("判断附件是否公开失败，暂时要求登录: %v", err)
			return true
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
