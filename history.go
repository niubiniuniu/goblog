package main

import (
	"database/sql"
	"errors"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ============================================================
// 文章历史记录
//
// 每次保存时，标题、正文或标签有变化就留下一个版本（最新的那个版本就是当前内容）。
// 恢复旧版本等于“用旧内容再保存一次”，会产生一个新版本，所以恢复错了还能再恢复回来。
// 分类、发布时间、草稿 / 非公开状态不属于版本内容，恢复时保持现在的设置。
// ============================================================

// maxRevisions 每篇文章最多保留的版本数，超过后删除最旧的。
const maxRevisions = 100

var ErrRevisionNotFound = errors.New("这个历史版本不存在")

type Revision struct {
	ID       int
	PostID   int
	Seq      int // 第几版（从 1 开始，清理旧版本后不重新编号）
	Title    string
	Content  string
	Tags     []string
	SavedAt  time.Time
	Added    int // 比上一版多了 / 少了几行
	Removed  int
	FromSeq  int  // 大于 0：这一版是从第几版恢复来的
	Current  bool // 就是文章现在的内容
	tagsText string
}

func normText(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// recordRevision 在保存文章的事务里调用。old 是保存前的内容（新文章为 nil）。
func recordRevision(tx *sql.Tx, postID int, old *Revision, cur Revision) error {
	same := func(a, b *Revision) bool {
		return a.Title == b.Title && a.tagsText == b.tagsText && normText(a.Content) == normText(b.Content)
	}
	var last *Revision
	var l Revision
	err := tx.QueryRow(`SELECT seq, title, content, tags FROM revisions WHERE post_id = ? ORDER BY id DESC LIMIT 1`, postID).
		Scan(&l.Seq, &l.Title, &l.Content, &l.tagsText)
	if err == nil {
		last = &l
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	insert := func(r *Revision) error {
		if last != nil {
			r.Seq = last.Seq + 1
			r.Added, r.Removed = diffCount(diffLines(splitLines(last.Content), splitLines(r.Content)))
		} else {
			r.Seq = 1
		}
		_, err := tx.Exec(`INSERT INTO revisions (post_id, seq, title, content, tags, saved_at, added, removed, from_seq) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			postID, r.Seq, r.Title, r.Content, r.tagsText, r.SavedAt.Unix(), r.Added, r.Removed, r.FromSeq)
		last = r
		return err
	}
	if old != nil && same(old, &cur) {
		return nil // 只改了分类、状态等，或者原样保存
	}
	// 升级前就有的文章没有历史：先把修改前的内容存成一个版本
	if old != nil && (last == nil || !same(last, old)) {
		if err := insert(old); err != nil {
			return err
		}
	}
	if err := insert(&cur); err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM revisions WHERE post_id = ? AND id NOT IN (SELECT id FROM revisions WHERE post_id = ? ORDER BY id DESC LIMIT ?)`,
		postID, postID, maxRevisions)
	return err
}

func scanRevision(row interface{ Scan(...any) error }) (Revision, error) {
	var r Revision
	var saved int64
	err := row.Scan(&r.ID, &r.PostID, &r.Seq, &r.Title, &r.Content, &r.tagsText, &saved, &r.Added, &r.Removed, &r.FromSeq)
	r.SavedAt = time.Unix(saved, 0)
	if r.tagsText != "" {
		r.Tags = strings.Split(r.tagsText, "\n")
	}
	return r, err
}

// Revisions 列出一篇文章的版本，新的在前；不含正文。
func (s *Store) Revisions(postID int) ([]Revision, error) {
	rows, err := s.db.Query(`SELECT id, post_id, seq, title, '', tags, saved_at, added, removed, from_seq FROM revisions WHERE post_id = ? ORDER BY id DESC`, postID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Revision
	for rows.Next() {
		r, err := scanRevision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) Revision(postID, id int) (Revision, error) {
	r, err := scanRevision(s.db.QueryRow(`SELECT id, post_id, seq, title, content, tags, saved_at, added, removed, from_seq FROM revisions WHERE post_id = ? AND id = ?`, postID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrRevisionNotFound
	}
	return r, err
}

func (s *Store) RevisionCount(postID int) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM revisions WHERE post_id = ?`, postID).Scan(&n)
	return n
}

// RestoreRevision 把文章的标题、正文、标签恢复成旧版本，其余设置不变。
func (s *Store) RestoreRevision(postID, id int) (Post, Revision, error) {
	r, err := s.Revision(postID, id)
	if err != nil {
		return Post{}, r, err
	}
	p, err := s.PostByID(postID)
	if err != nil {
		return p, r, err
	}
	p.Title, p.Content, p.Tags = r.Title, r.Content, r.Tags
	p, err = s.savePost(p, r.Seq, "")
	return p, r, err
}

// ClearRevisions 删除旧版本，只留最新的一个（也就是当前内容）。返回删除的数量。
func (s *Store) ClearRevisions(postID int) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(`DELETE FROM revisions WHERE post_id = ? AND id < (SELECT MAX(id) FROM revisions WHERE post_id = ?)`, postID, postID)
	s.postsGen.Add(1)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// historyUploads 返回历史版本里用到的附件路径（相对 uploads/）。
func (s *Store) historyUploads() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT content FROM revisions WHERE instr(content, '/uploads/') > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		for p := range uploadPathsIn(c) {
			out[p] = true
		}
	}
	return out, rows.Err()
}

// ============================================================
// 按行对比
// ============================================================

type diffOp struct {
	kind byte // ' ' 相同，'-' 只在旧的里有，'+' 只在新的里有
	text string
}

func splitLines(s string) []string {
	s = strings.TrimRight(normText(s), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// maxDiffCells 限制对比表的大小；中间改动部分超过这个规模时当作整段替换，避免占用太多内存。
const maxDiffCells = 4 << 20

func diffLines(a, b []string) []diffOp {
	var out []diffOp
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		out = append(out, diffOp{' ', a[pre]})
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	x, y := a[pre:len(a)-suf], b[pre:len(b)-suf]
	n, m := len(x), len(y)
	i, j := 0, 0
	if n > 0 && m > 0 && (n+1)*(m+1) <= maxDiffCells {
		// 最长公共子序列：t[i][j] 是 x[i:] 和 y[j:] 的公共行数
		w := m + 1
		t := make([]int32, (n+1)*w)
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if x[i] == y[j] {
					t[i*w+j] = t[(i+1)*w+j+1] + 1
				} else {
					t[i*w+j] = max(t[(i+1)*w+j], t[i*w+j+1])
				}
			}
		}
		for i < n && j < m {
			switch {
			case x[i] == y[j]:
				out = append(out, diffOp{' ', x[i]})
				i++
				j++
			case t[(i+1)*w+j] >= t[i*w+j+1]:
				out = append(out, diffOp{'-', x[i]})
				i++
			default:
				out = append(out, diffOp{'+', y[j]})
				j++
			}
		}
	}
	for ; i < n; i++ {
		out = append(out, diffOp{'-', x[i]})
	}
	for ; j < m; j++ {
		out = append(out, diffOp{'+', y[j]})
	}
	for _, l := range a[len(a)-suf:] {
		out = append(out, diffOp{' ', l})
	}
	return out
}

func diffCount(ops []diffOp) (added, removed int) {
	for _, o := range ops {
		switch o.kind {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	return
}

// DiffLine 是页面上的一行。Mid 是这一行里真正改动的部分（为空表示整行都算）。
type DiffLine struct {
	Kind           string // same / del / add / skip
	Pre, Mid, Post string
	Skip           int // Kind 为 skip 时：折叠了多少行没变化的内容
}

const diffContext = 3

// buildDiff 生成页面用的对比：没变化的长段落折叠起来，成对的修改标出行内改动的部分。
func buildDiff(from, to string) (lines []DiffLine, added, removed int) {
	ops := diffLines(splitLines(from), splitLines(to))
	added, removed = diffCount(ops)
	if added+removed == 0 {
		return nil, 0, 0
	}
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			j := i
			for j < len(ops) && ops[j].kind == ' ' {
				j++
			}
			head, tail := diffContext, diffContext
			if i == 0 {
				head = 0
			}
			if j == len(ops) {
				tail = 0
			}
			hidden := j - i - head - tail
			for k := i; k < j; k++ {
				if hidden > 1 && k == i+head {
					lines = append(lines, DiffLine{Kind: "skip", Skip: hidden})
					k += hidden - 1
					continue
				}
				lines = append(lines, DiffLine{Kind: "same", Pre: ops[k].text})
			}
			i = j
			continue
		}
		// 一段连续的改动：删除和新增按顺序配对
		var del, add []string
		for i < len(ops) && ops[i].kind != ' ' {
			if ops[i].kind == '-' {
				del = append(del, ops[i].text)
			} else {
				add = append(add, ops[i].text)
			}
			i++
		}
		dl, al := make([]DiffLine, len(del)), make([]DiffLine, len(add))
		for k := range del {
			dl[k] = DiffLine{Kind: "del", Pre: del[k]}
		}
		for k := range add {
			al[k] = DiffLine{Kind: "add", Pre: add[k]}
		}
		for k := 0; k < len(del) && k < len(add); k++ {
			dl[k], al[k] = inlineDiff(del[k], add[k])
		}
		lines = append(append(lines, dl...), al...)
	}
	return lines, added, removed
}

// inlineDiff 找出两行里不同的部分（去掉相同的开头和结尾）。两行差别太大时不标。
func inlineDiff(a, b string) (DiffLine, DiffLine) {
	x, y := []rune(a), []rune(b)
	p := 0
	for p < len(x) && p < len(y) && x[p] == y[p] {
		p++
	}
	q := 0
	for q < len(x)-p && q < len(y)-p && x[len(x)-1-q] == y[len(y)-1-q] {
		q++
	}
	if (p+q)*3 < max(len(x), len(y)) {
		return DiffLine{Kind: "del", Pre: a}, DiffLine{Kind: "add", Pre: b}
	}
	cut := func(kind string, r []rune) DiffLine {
		return DiffLine{Kind: kind, Pre: string(r[:p]), Mid: string(r[p : len(r)-q]), Post: string(r[len(r)-q:])}
	}
	return cut("del", x), cut("add", y)
}

// ============================================================
// 页面
// ============================================================

type HistoryPage struct {
	Post Post
	List []Revision
	Sel  *Revision
	Prev *Revision // 选中版本的前一版
	View string    // current（和当前对比）/ prev（和上一版对比）/ html / md

	From, To       *Revision // 正在对比的两个版本
	Diff           []DiffLine
	Added, Removed int
	HTML           template.HTML
	Max            int
}

func (r *Revision) TagText() string {
	if len(r.Tags) == 0 {
		return "（无）"
	}
	return strings.Join(r.Tags, "、")
}

func (a *App) historyPost(w http.ResponseWriter, r *http.Request) (Post, bool) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	p, err := a.store.PostByID(id)
	if errors.Is(err, ErrNotFound) {
		a.notFound(w, r)
		return p, false
	} else if err != nil {
		a.serverError(w, r, err)
		return p, false
	}
	return p, true
}

// GET /admin/history/{id}?v=版本&view=current|prev|html|md
func (a *App) handleHistory(w http.ResponseWriter, r *http.Request) {
	p, ok := a.historyPost(w, r)
	if !ok {
		return
	}
	list, err := a.store.Revisions(p.ID)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	h := &HistoryPage{Post: p, List: list, Max: maxRevisions}
	if len(list) > 0 {
		cur := &Revision{Title: p.Title, Content: p.Content, Tags: p.Tags}
		if last, err := a.store.Revision(p.ID, list[0].ID); err == nil {
			list[0].Current = last.Title == p.Title && normText(last.Content) == normText(p.Content) && last.tagsText == strings.Join(p.Tags, "\n")
		}
		// 默认打开最近的一个旧版本
		idx := 0
		if len(list) > 1 && list[0].Current {
			idx = 1
		}
		if v, err := strconv.Atoi(r.URL.Query().Get("v")); err == nil {
			for i := range list {
				if list[i].ID == v {
					idx = i
				}
			}
		}
		sel, err := a.store.Revision(p.ID, list[idx].ID)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		sel.Current = list[idx].Current
		h.Sel = &sel
		if idx+1 < len(list) {
			if prev, err := a.store.Revision(p.ID, list[idx+1].ID); err == nil {
				h.Prev = &prev
			}
		}
		h.View = r.URL.Query().Get("view")
		switch {
		case h.View == "html" || h.View == "md":
		case h.View == "prev" && h.Prev != nil:
		case !sel.Current:
			h.View = "current"
		case h.Prev != nil: // 当前版本和自己对比没有意义，改看它相对上一版改了什么
			h.View = "prev"
		default:
			h.View = "html"
		}
		switch h.View {
		case "current":
			h.From, h.To = h.Sel, cur
		case "prev":
			h.From, h.To = h.Prev, h.Sel
		case "html":
			h.HTML = template.HTML(RenderMarkdown(sel.Content))
		}
		if h.From != nil {
			h.Diff, h.Added, h.Removed = buildDiff(h.From.Content, h.To.Content)
		}
	}
	d := a.adminBase(r)
	d.Title = "历史记录：" + p.Title
	d.History = h
	a.render(w, http.StatusOK, "history.html", d)
}

// POST /admin/history/{id}/{rev}/restore
func (a *App) handleHistoryRestore(w http.ResponseWriter, r *http.Request) {
	p, ok := a.historyPost(w, r)
	if !ok {
		return
	}
	rev, _ := strconv.Atoi(r.PathValue("rev"))
	_, old, err := a.store.RestoreRevision(p.ID, rev)
	if errors.Is(err, ErrRevisionNotFound) {
		a.errorPage(w, r, http.StatusNotFound, "这个历史版本已经不在了，可能刚被清理。")
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}
	log.Printf("文章 %d 恢复到了第 %d 版", p.ID, old.Seq)
	http.Redirect(w, r, "/admin/edit/"+strconv.Itoa(p.ID)+"?ok=rev_restored", http.StatusSeeOther)
}

// POST /admin/history/{id}/clear
func (a *App) handleHistoryClear(w http.ResponseWriter, r *http.Request) {
	p, ok := a.historyPost(w, r)
	if !ok {
		return
	}
	n, err := a.store.ClearRevisions(p.ID)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	log.Printf("清除了文章 %d 的 %d 个旧版本", p.ID, n)
	http.Redirect(w, r, "/admin/history/"+strconv.Itoa(p.ID)+"?ok=rev_cleared", http.StatusSeeOther)
}
