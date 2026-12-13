package main

import (
	"errors"
	"fmt"
	"hash/fnv"
	"html"
	"html/template"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxCommentRunes   = 2000
	maxCommentName    = 30
	commentMinSeconds = 3              // 打开页面后至少 3 秒才能提交，挡掉大部分机器人
	commentTokenTTL   = 48 * time.Hour // 页面放太久需要刷新
	commentsPerPage   = 30
)

// CommentForm 是评论表单的内容（提交失败时回填）。
type CommentForm struct {
	Name, Email, URL, Content string
	ParentID                  int
	ReplyName                 string
	Error                     string
}

// ---------- 防垃圾 ----------

type commentLimiter struct {
	mu sync.Mutex
	m  map[string][]time.Time
}

// allow 同一个 IP 10 分钟内最多发表 5 条评论（只看，不记录）。
func (l *commentLimiter) allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, t := range l.m[ip] {
		if time.Since(t) < 10*time.Minute {
			n++
		}
	}
	return n < 5
}

// record 记下一条发表成功的评论。
func (l *commentLimiter) record(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string][]time.Time{}
	}
	now := time.Now()
	var keep []time.Time
	for _, t := range l.m[ip] {
		if now.Sub(t) < 10*time.Minute {
			keep = append(keep, t)
		}
	}
	l.m[ip] = append(keep, now)
	if len(l.m) > 10000 { // 防止无限增长
		for k, v := range l.m {
			if len(v) == 0 || now.Sub(v[len(v)-1]) > 10*time.Minute {
				delete(l.m, k)
			}
		}
	}
}

// commentToken 表单里的签名：证明表单来自本站页面，并记录打开页面的时间。
func (a *App) commentToken(postID int, ts int64) string {
	m := a.mac(fmt.Sprintf("comment|%d|%d", postID, ts))
	if len(m) > 24 {
		m = m[:24]
	}
	return m
}

var linkRe = regexp.MustCompile(`https?://[^\s<>"'）)】」，。]+`)

// ---------- 模板函数 ----------

// commentHTML 评论正文：转义 HTML，保留换行，网址变成链接。
func commentHTML(s string) template.HTML {
	var b strings.Builder
	last := 0
	for _, loc := range linkRe.FindAllStringIndex(s, -1) {
		b.WriteString(html.EscapeString(s[last:loc[0]]))
		u := strings.TrimRight(s[loc[0]:loc[1]], ".,;:!?")
		b.WriteString(`<a href="` + html.EscapeString(u) + `" rel="nofollow ugc noopener" target="_blank">` + html.EscapeString(u) + `</a>`)
		last = loc[0] + len(u)
	}
	b.WriteString(html.EscapeString(s[last:]))
	out := strings.ReplaceAll(b.String(), "\n", "<br>")
	return template.HTML(out)
}

// avatarHue 按昵称算一个固定的颜色。
func avatarHue(name string) string {
	h := fnv.New32a()
	h.Write([]byte(name))
	return "h" + strconv.Itoa(int(h.Sum32()%8))
}

func firstRune(s string) string {
	s = strings.TrimSpace(s)
	r, _ := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return "?"
	}
	return strings.ToUpper(string(r))
}

// ---------- 文章页 ----------

// fillComments 给文章页准备评论数据。
func (a *App) fillComments(d *PageData, p Post, form *CommentForm) error {
	site := d.Site
	d.CommentsOpen = site.CommentMode != "off" && !p.CommentsOff
	comments, total, err := a.store.PostComments(p.ID, d.LoggedIn)
	if err != nil {
		return err
	}
	d.Comments, d.CommentTotal = comments, total
	if !d.CommentsOpen && total == 0 {
		d.HideComments = true
	}
	ts := time.Now().Unix()
	d.CommentTS = ts
	d.CommentToken = a.commentToken(p.ID, ts)
	if form == nil {
		form = &CommentForm{}
	}
	d.CommentForm = form
	return nil
}

// handleComment 访客提交评论。
func (a *App) handleComment(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		a.errorPage(w, r, http.StatusBadRequest, "评论内容太长了。")
		return
	}
	postID, _ := strconv.Atoi(r.FormValue("post_id"))
	p, err := a.store.PostByID(postID)
	if err != nil {
		a.notFound(w, r)
		return
	}
	sess, loggedIn := a.session(r)
	if (p.Draft || p.Private) && !loggedIn {
		a.notFound(w, r)
		return
	}
	site := a.store.Settings()
	back := postURL(p)
	if site.CommentMode == "off" || p.CommentsOff {
		a.errorPage(w, r, http.StatusForbidden, "这篇文章的评论已关闭。")
		return
	}
	form := &CommentForm{
		Name:    strings.TrimSpace(r.FormValue("name")),
		Email:   strings.TrimSpace(r.FormValue("email")),
		URL:     strings.TrimSpace(r.FormValue("url")),
		Content: strings.TrimSpace(strings.ReplaceAll(r.FormValue("content"), "\r\n", "\n")),
	}
	form.ParentID, _ = strconv.Atoi(r.FormValue("parent_id"))
	if form.ParentID > 0 {
		if pc, err := a.store.CommentByID(form.ParentID); err == nil {
			form.ReplyName = pc.Name
		}
	}
	fail := func(msg string) {
		form.Error = msg
		d := a.base(r)
		v := view(p)
		d.Post, d.Title, d.Description = &v, p.Title, p.Summary
		if err := a.fillComments(d, p, form); err != nil {
			a.serverError(w, r, err)
			return
		}
		a.render(w, http.StatusBadRequest, "post.html", d)
	}

	// 签名和时间
	ts, _ := strconv.ParseInt(r.FormValue("ts"), 10, 64)
	tok := r.FormValue("tok")
	if tok == "" || tok != a.commentToken(p.ID, ts) {
		fail("页面已过期，请重新提交。")
		return
	}
	age := time.Since(time.Unix(ts, 0))
	if age > commentTokenTTL {
		fail("页面打开太久了，请重新提交。")
		return
	}
	// 隐藏的“蜜罐”字段：真人看不到也不会填。机器人填了就假装成功。
	if r.FormValue("homepage") != "" || (!loggedIn && age < commentMinSeconds*time.Second) {
		http.Redirect(w, r, back+"?comment=pending#comments", http.StatusSeeOther)
		return
	}

	c := Comment{PostID: p.ID, ParentID: form.ParentID, IP: a.clientIP(r), UA: clip(r.UserAgent(), 300)}
	if loggedIn {
		c.Name, c.Email, c.IsAdmin, c.Status = site.Author, sess.Email, true, CommentOK
		if c.Name == "" {
			c.Name = "博主"
		}
		c.URL = site.BaseURL
	} else {
		if form.Name == "" {
			fail("请填写昵称。")
			return
		}
		if utf8.RuneCountInString(form.Name) > maxCommentName {
			fail(fmt.Sprintf("昵称最多 %d 个字。", maxCommentName))
			return
		}
		if strings.EqualFold(form.Name, site.Author) || form.Name == "博主" {
			fail("这个昵称是博主专用的，换一个吧。")
			return
		}
		if form.Email != "" {
			if addr, err := mail.ParseAddress(form.Email); err != nil || addr.Address != form.Email || len(form.Email) > 100 {
				fail("邮箱格式不正确（可以不填）。")
				return
			}
		}
		if form.URL != "" {
			if !strings.Contains(form.URL, "://") {
				form.URL = "https://" + form.URL
			}
			u, err := url.Parse(form.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(form.URL) > 200 {
				fail("网址格式不正确（可以不填）。")
				return
			}
		}
		c.Name, c.Email, c.URL = form.Name, form.Email, form.URL
		c.Status = CommentPending
		if site.CommentMode == "open" && len(linkRe.FindAllString(form.Content, -1)) < 3 {
			c.Status = CommentOK // 链接很多的评论仍然先审核
		}
		if !a.comments.allow(c.IP) {
			fail("评论太频繁了，请过几分钟再试。")
			return
		}
	}
	n := utf8.RuneCountInString(form.Content)
	if n < 2 {
		fail("评论内容太短了。")
		return
	}
	if n > maxCommentRunes {
		fail(fmt.Sprintf("评论最多 %d 个字，现在是 %d 个字。", maxCommentRunes, n))
		return
	}
	if a.store.RecentDuplicate(p.ID, form.Content) {
		fail("已经有一条一模一样的评论了。")
		return
	}
	c.Content = form.Content
	saved, err := a.store.AddComment(c)
	if errors.Is(err, ErrCommentNotFound) {
		fail("要回复的评论不存在了，可能已被删除。")
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	// 博主回复待审核的评论，相当于通过了它
	if loggedIn && form.ParentID > 0 {
		_, _ = a.store.SetCommentStatus([]int{form.ParentID}, CommentOK)
	}
	if !loggedIn {
		a.comments.record(c.IP)
	}
	if !loggedIn && site.CommentNotify {
		go a.notifyComment(saved, p, a.baseURL(r))
	}
	log.Printf("新评论 #%d：%s 评论了《%s》（%s）", saved.ID, saved.Name, p.Title, map[int]string{0: "待审核", 1: "已显示"}[saved.Status])
	if saved.Status == CommentOK {
		http.Redirect(w, r, back+"#comment-"+strconv.Itoa(saved.ID), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"?comment=pending#comments", http.StatusSeeOther)
}

var notifyMu sync.Mutex
var notifyTimes []time.Time

// notifyComment 有新评论时给博主发邮件（每小时最多 20 封）。
func (a *App) notifyComment(c Comment, p Post, base string) {
	cfg := a.cfg()
	if cfg.SMTP.Host == "" || len(cfg.AllowedEmails) == 0 {
		return
	}
	notifyMu.Lock()
	now := time.Now()
	var keep []time.Time
	for _, t := range notifyTimes {
		if now.Sub(t) < time.Hour {
			keep = append(keep, t)
		}
	}
	if len(keep) >= 20 {
		notifyTimes = keep
		notifyMu.Unlock()
		return
	}
	notifyTimes = append(keep, now)
	notifyMu.Unlock()

	site := a.store.Settings()
	state := "已经显示在文章下面"
	if c.Status == CommentPending {
		state = "正在等待审核"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "《%s》有一条新评论，%s。\n\n", p.Title, state)
	fmt.Fprintf(&b, "昵称：%s\n", c.Name)
	if c.Email != "" {
		fmt.Fprintf(&b, "邮箱：%s\n", c.Email)
	}
	if c.ReplyTo != "" {
		fmt.Fprintf(&b, "回复：%s\n", c.ReplyTo)
	}
	fmt.Fprintf(&b, "IP：%s\n\n%s\n\n", c.IP, c.Content)
	fmt.Fprintf(&b, "查看文章：%s%s#comment-%d\n", base, postURL(p), c.ID)
	fmt.Fprintf(&b, "管理评论：%s/admin/comments\n", base)
	subject := "[" + site.Title + "] 新评论：" + clip(p.Title, 40)
	if err := a.sendMail(cfg, cfg.AllowedEmails[0], subject, b.String()); err != nil {
		log.Printf("发送评论通知邮件失败: %v", err)
	}
}

// ---------- 后台 ----------

func (a *App) handleAdminComments(w http.ResponseWriter, r *http.Request) {
	d := a.adminBase(r)
	d.Title = "评论"
	pending, ok, spam := a.store.CommentCounts()
	d.CommentCounts = [3]int{pending, ok, spam}
	status := r.URL.Query().Get("status")
	q := CommentQuery{Status: -1}
	switch status {
	case "pending":
		q.Status = CommentPending
	case "ok":
		q.Status = CommentOK
	case "spam":
		q.Status = CommentSpam
	case "all":
	default:
		status = "all"
		if pending > 0 {
			status, q.Status = "pending", CommentPending
		}
	}
	d.CommentFilter = status
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	q.Limit, q.Offset = commentsPerPage, (page-1)*commentsPerPage
	list, total, err := a.store.Comments(q)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	d.AdminComments = list
	d.Page = page
	d.TotalPages = (total + commentsPerPage - 1) / commentsPerPage
	base := "/admin/comments?status=" + status + "&page="
	if page > 1 {
		d.PrevURL = base + strconv.Itoa(page-1)
	}
	if page < d.TotalPages {
		d.NextURL = base + strconv.Itoa(page+1)
	}
	a.render(w, http.StatusOK, "comments.html", d)
}

// handleCommentsBulk 通过、标为垃圾、删除（可以多选）。
func (a *App) handleCommentsBulk(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	ids, err := formIDs(r)
	if err != nil {
		a.errorPage(w, r, http.StatusBadRequest, err.Error())
		return
	}
	var n int
	op := r.FormValue("action")
	switch op {
	case "approve":
		n, err = a.store.SetCommentStatus(ids, CommentOK)
	case "spam":
		n, err = a.store.SetCommentStatus(ids, CommentSpam)
	case "pending":
		n, err = a.store.SetCommentStatus(ids, CommentPending)
	case "delete":
		n, err = a.store.DeleteComments(ids)
	default:
		a.errorPage(w, r, http.StatusBadRequest, "未知的操作。")
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	back := r.FormValue("back")
	if back == "" || safeNext(back) != back {
		back = "/admin/comments"
	}
	frag := ""
	if i := strings.Index(back, "#"); i >= 0 {
		back, frag = back[:i], back[i:]
	}
	sep := "?"
	if strings.Contains(back, "?") {
		sep = "&"
	}
	http.Redirect(w, r, back+sep+"ok=comments_"+op+"&n="+strconv.Itoa(n)+frag, http.StatusSeeOther)
}

// handleCommentReply 在后台直接回复一条评论。
func (a *App) handleCommentReply(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	parent, err := a.store.CommentByID(id)
	if err != nil {
		a.notFound(w, r)
		return
	}
	content := strings.TrimSpace(strings.ReplaceAll(r.FormValue("content"), "\r\n", "\n"))
	if utf8.RuneCountInString(content) < 1 || utf8.RuneCountInString(content) > maxCommentRunes {
		a.errorPage(w, r, http.StatusBadRequest, fmt.Sprintf("回复内容需要 1 到 %d 个字。", maxCommentRunes))
		return
	}
	sess, _ := a.session(r)
	site := a.store.Settings()
	name := site.Author
	if name == "" {
		name = "博主"
	}
	_, err = a.store.AddComment(Comment{PostID: parent.PostID, ParentID: parent.ID, Name: name, Email: sess.Email, URL: site.BaseURL,
		Content: content, Status: CommentOK, IsAdmin: true, IP: a.clientIP(r), UA: clip(r.UserAgent(), 300)})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if parent.Status != CommentOK {
		_, _ = a.store.SetCommentStatus([]int{parent.ID}, CommentOK)
	}
	back := r.FormValue("back")
	if back == "" || safeNext(back) != back {
		back = "/admin/comments"
	}
	sep := "?"
	if strings.Contains(back, "?") {
		sep = "&"
	}
	http.Redirect(w, r, back+sep+"ok=comment_replied", http.StatusSeeOther)
}

// handleCommentSettings 保存评论设置。
func (a *App) handleCommentSettings(w http.ResponseWriter, r *http.Request) {
	st := a.store.Settings()
	switch m := r.FormValue("comment_mode"); m {
	case "off", "review", "open":
		st.CommentMode = m
	default:
		a.errorPage(w, r, http.StatusBadRequest, "评论方式不正确。")
		return
	}
	st.CommentNotify = r.FormValue("comment_notify") != ""
	if err := a.store.UpdateSettings(st); err != nil {
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/settings?ok=comment_settings#commentSettings", http.StatusSeeOther)
}

// commentNotice 评论管理操作后的提示。
func commentNotice(ok string, n int) string {
	c := strconv.Itoa(n)
	switch ok {
	case "comments_approve":
		return "已通过 " + c + " 条评论。"
	case "comments_spam":
		return "已把 " + c + " 条评论标为垃圾评论。"
	case "comments_pending":
		return "已把 " + c + " 条评论改回待审核。"
	case "comments_delete":
		return "已删除 " + c + " 条评论。"
	case "comment_replied":
		return "回复已发表。"
	case "comment_settings":
		return "评论设置已保存。"
	}
	return ""
}
