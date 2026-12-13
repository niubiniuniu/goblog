package main

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// commentForm 生成一份“像真人一样”打开页面 10 秒后提交的评论表单。
func commentForm(app *App, p Post, v url.Values) url.Values {
	ts := time.Now().Add(-10 * time.Second).Unix()
	v.Set("post_id", strconv.Itoa(p.ID))
	v.Set("ts", strconv.FormatInt(ts, 10))
	v.Set("tok", app.commentToken(p.ID, ts))
	return v
}

func TestComments(t *testing.T) {
	app, srv, sent, mu := newTestApp(t)
	s := app.store
	anon := noRedirectClient()
	p, _ := s.SavePost(Post{Title: "可以评论的文章", Content: "正文"})
	purl := srv.URL + postURL(p)

	// 文章页有评论框，签名正确
	_, page := getPage(t, anon, purl)
	if !strings.Contains(page, `id="comment-form"`) || !strings.Contains(page, "还没有评论") || !strings.Contains(page, "评论经博主审核后显示") {
		t.Fatal("文章页缺少评论框")
	}

	// 默认“审核后显示”：提交后不公开，跳回带提示
	code, loc := postNoFollow(t, anon, srv.URL+"/comments", commentForm(app, p, url.Values{"name": {"小明"}, "email": {"xm@example.com"}, "url": {"xm.example.com"}, "content": {"写得真好！\n第二行 <script>alert(1)</script> https://example.org/a?b=1"}}))
	if code != http.StatusSeeOther || !strings.HasSuffix(loc, "?comment=pending#comments") {
		t.Fatalf("提交评论: %d %s", code, loc)
	}
	list, total, _ := s.PostComments(p.ID, true)
	if total != 1 || list[0].Status != CommentPending || list[0].URL != "https://xm.example.com" {
		t.Fatalf("评论没有保存为待审核: %+v", list)
	}
	first := list[0]
	if _, page := getPage(t, anon, purl); strings.Contains(page, "写得真好") {
		t.Error("待审核的评论访客不应看到")
	}
	if _, page := getPage(t, anon, purl+"?comment=pending"); !strings.Contains(page, "审核通过后就会显示") {
		t.Error("缺少待审核提示")
	}
	// 发了通知邮件
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		got := false
		for _, m := range *sent {
			if strings.Contains(m.subject, "新评论") && strings.Contains(m.body, "写得真好") {
				got = true
			}
		}
		mu.Unlock()
		if got {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("没有发送新评论通知邮件")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 博主登录：看得到待审核的，后台有数量
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page = getPage(t, c, purl)
	if !strings.Contains(page, "写得真好") || !strings.Contains(page, "待审核，访客看不到") {
		t.Error("博主应能在文章页看到待审核评论")
	}
	csrf := csrfRe.FindStringSubmatch(page)[1]
	if _, adm := getPage(t, c, srv.URL+"/admin/comments"); !strings.Contains(adm, `class="tab-count is-hot" title="待审核">1<`) || !strings.Contains(adm, "小明") || !strings.Contains(adm, "xm@example.com") {
		t.Error("后台评论页缺少待审核评论")
	}
	// 通过
	post(t, c, srv.URL+"/admin/comments/bulk", url.Values{"csrf": {csrf}, "id": {strconv.Itoa(first.ID)}, "action": {"approve"}})
	_, page = getPage(t, anon, purl)
	if !strings.Contains(page, "写得真好") || !strings.Contains(page, "&lt;script&gt;") || strings.Contains(page, "<script>alert") {
		t.Fatal("通过后访客应看到评论，且内容被转义")
	}
	if !strings.Contains(page, `<a href="https://example.org/a?b=1" rel="nofollow ugc noopener"`) || !strings.Contains(page, "写得真好！<br>第二行") {
		t.Error("网址应变成链接、换行保留")
	}
	if _, home := getPage(t, anon, srv.URL+"/"); !strings.Contains(home, `class="post-comments"`) {
		t.Error("首页应显示评论数")
	}

	// 回复：回复“回复”时挂在同一楼下
	postNoFollow(t, anon, srv.URL+"/comments", commentForm(app, p, url.Values{"name": {"小红"}, "content": {"同意楼上"}, "parent_id": {strconv.Itoa(first.ID)}}))
	all, _, _ := s.PostComments(p.ID, true)
	reply := all[0].Replies[0]
	post(t, c, srv.URL+"/admin/comments/bulk", url.Values{"csrf": {csrf}, "id": {strconv.Itoa(reply.ID)}, "action": {"approve"}})
	// 博主在文章页回复小红：直接显示，挂在一楼下，回复对象是小红
	page2Tok := commentForm(app, p, url.Values{"content": {"谢谢两位"}, "parent_id": {strconv.Itoa(reply.ID)}})
	code, loc = postNoFollow(t, c, srv.URL+"/comments", page2Tok)
	if code != http.StatusSeeOther || !strings.Contains(loc, "#comment-") {
		t.Fatalf("博主回复: %d %s", code, loc)
	}
	all, total, _ = s.PostComments(p.ID, false)
	if total != 3 || len(all) != 1 || len(all[0].Replies) != 2 || !all[0].Replies[1].IsAdmin || all[0].Replies[1].ReplyTo != "小红" || all[0].Replies[1].ParentID != first.ID {
		t.Fatalf("楼层结构不对: %+v", all)
	}
	if _, page := getPage(t, anon, purl); !strings.Contains(page, `<span class="c-badge">博主</span>`) || !strings.Contains(page, "回复 小红") {
		t.Error("应显示博主标记和回复对象")
	}

	// 后台回复待审核评论：同时通过它
	postNoFollow(t, anon, srv.URL+"/comments", commentForm(app, p, url.Values{"name": {"路人"}, "content": {"请问用的什么相机？"}}))
	pend, _, _ := s.Comments(CommentQuery{Status: CommentPending})
	post(t, c, srv.URL+"/admin/comments/"+strconv.Itoa(pend[0].ID)+"/reply", url.Values{"csrf": {csrf}, "content": {"手机拍的"}})
	if got, _ := s.CommentByID(pend[0].ID); got.Status != CommentOK {
		t.Error("后台回复后应通过原评论")
	}

	// 表单错误：回填内容、400
	code, body := post(t, anon, srv.URL+"/comments", commentForm(app, p, url.Values{"name": {""}, "content": {"没写昵称的评论"}}))
	if code != 400 || !strings.Contains(body, "请填写昵称") || !strings.Contains(body, "没写昵称的评论") {
		t.Errorf("缺昵称: %d", code)
	}
	for _, tc := range []struct {
		v    url.Values
		want string
	}{
		{url.Values{"name": {"甲"}, "content": {"x"}}, "太短"},
		{url.Values{"name": {"甲"}, "content": {strings.Repeat("字", maxCommentRunes+1)}}, "最多"},
		{url.Values{"name": {"甲"}, "email": {"bad"}, "content": {"内容内容"}}, "邮箱格式"},
		{url.Values{"name": {"甲"}, "url": {"javascript:alert(1)"}, "content": {"内容内容"}}, "网址格式"},
		{url.Values{"name": {"博主"}, "content": {"冒充博主"}}, "博主专用"},
		{url.Values{"name": {"甲"}, "content": {"同意楼上"}}, "一模一样"},
		{url.Values{"name": {"甲"}, "content": {"内容内容"}, "parent_id": {"99999"}}, "不存在"},
	} {
		code, body := post(t, anon, srv.URL+"/comments", commentForm(app, p, tc.v))
		if code != 400 || !strings.Contains(body, tc.want) {
			t.Errorf("%v: 应提示 %q，实际 %d", tc.v, tc.want, code)
		}
	}
	// 签名不对 / 蜜罐 / 提交太快
	bad := commentForm(app, p, url.Values{"name": {"甲"}, "content": {"签名错误的评论"}})
	bad.Set("tok", "x")
	if code, _ := post(t, anon, srv.URL+"/comments", bad); code != 400 {
		t.Errorf("签名错误应拒绝: %d", code)
	}
	before := countComments(s)
	postNoFollow(t, anon, srv.URL+"/comments", commentForm(app, p, url.Values{"name": {"机器人"}, "content": {"买买买"}, "homepage": {"http://spam"}}))
	fast := url.Values{"name": {"机器人"}, "content": {"太快了"}, "post_id": {strconv.Itoa(p.ID)}}
	ts := time.Now().Unix()
	fast.Set("ts", strconv.FormatInt(ts, 10))
	fast.Set("tok", app.commentToken(p.ID, ts))
	postNoFollow(t, anon, srv.URL+"/comments", fast)
	if countComments(s) != before {
		t.Error("蜜罐和过快提交不应保存")
	}

	// 直接显示模式；链接太多仍需审核
	st := s.Settings()
	st.CommentMode = "open"
	s.UpdateSettings(st)
	_, loc = postNoFollow(t, anon, srv.URL+"/comments", commentForm(app, p, url.Values{"name": {"老王"}, "content": {"直接显示的评论"}}))
	if !strings.Contains(loc, "#comment-") {
		t.Errorf("直接显示模式应跳到评论: %s", loc)
	}
	_, loc = postNoFollow(t, anon, srv.URL+"/comments", commentForm(app, p, url.Values{"name": {"老李"}, "content": {"https://a.com https://b.com https://c.com"}}))
	if !strings.Contains(loc, "pending") {
		t.Errorf("链接多的评论应先审核: %s", loc)
	}
	// 同一 IP 10 分钟最多 5 条
	limited := false
	for i := 0; i < 6; i++ {
		code, body := post(t, anon, srv.URL+"/comments", commentForm(app, p, url.Values{"name": {"刷屏"}, "content": {"第" + strconv.Itoa(i) + "条"}}))
		if code == 400 && strings.Contains(body, "太频繁") {
			limited = true
		}
	}
	if !limited {
		t.Error("应限制评论频率")
	}

	// 单篇关闭评论 / 全站关闭
	p2, _ := s.SavePost(Post{Title: "不让评论", Content: "x", CommentsOff: true})
	if _, page := getPage(t, anon, srv.URL+postURL(p2)); strings.Contains(page, `id="comment-form"`) || strings.Contains(page, `id="comments"`) {
		t.Error("关闭评论且没有评论时不显示评论区")
	}
	if code, _ := post(t, anon, srv.URL+"/comments", commentForm(app, p2, url.Values{"name": {"甲"}, "content": {"内容内容"}})); code != http.StatusForbidden {
		t.Errorf("关闭评论应拒绝: %d", code)
	}
	st.CommentMode = "off"
	s.UpdateSettings(st)
	if _, page := getPage(t, anon, purl); strings.Contains(page, `id="comment-form"`) || !strings.Contains(page, "评论已关闭") || !strings.Contains(page, "写得真好") {
		t.Error("全站关闭后：不显示评论框，已有评论保留")
	}
	// 设置页可以改
	post(t, c, srv.URL+"/admin/settings/comments", url.Values{"csrf": {csrf}, "comment_mode": {"review"}, "comment_notify": {"on"}})
	if s.Settings().CommentMode != "review" || !s.Settings().CommentNotify {
		t.Error("评论设置没有保存")
	}
	// 保存站点信息不影响评论设置
	post(t, c, srv.URL+"/admin/settings", url.Values{"csrf": {csrf}, "title": {"站"}, "posts_per_page": {"10"}})
	if s.Settings().CommentMode != "review" {
		t.Error("保存站点信息不应改动评论设置")
	}

	// 非公开文章：访客不能评论
	p3, _ := s.SavePost(Post{Title: "私密", Content: "x", Private: true})
	if code, _ := post(t, anon, srv.URL+"/comments", commentForm(app, p3, url.Values{"name": {"甲"}, "content": {"内容内容"}})); code != 404 {
		t.Errorf("访客不能评论非公开文章: %d", code)
	}

	// 标为垃圾、删除一楼连同回复
	post(t, c, srv.URL+"/admin/comments/bulk", url.Values{"csrf": {csrf}, "id": {strconv.Itoa(first.ID)}, "action": {"spam"}})
	if _, page := getPage(t, anon, purl); strings.Contains(page, "写得真好") {
		t.Error("垃圾评论不应显示")
	}
	post(t, c, srv.URL+"/admin/comments/bulk", url.Values{"csrf": {csrf}, "id": {strconv.Itoa(first.ID)}, "action": {"delete"}})
	if _, err := s.CommentByID(reply.ID); err == nil {
		t.Error("删除一楼应连同回复一起删除")
	}
	// 文章彻底删除后评论也删除
	s.DeletePost(p.ID)
	if n := countComments(s); n != 0 {
		t.Errorf("文章删除后还剩 %d 条评论", n)
	}
	// 编辑器有“允许评论”
	if _, ed := getPage(t, c, srv.URL+"/admin/new"); !strings.Contains(ed, `name="comments_on" checked`) {
		t.Error("编辑器缺少允许评论选项")
	}
}

func countComments(s *Store) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM comments`).Scan(&n)
	return n
}

func postNoFollow(t *testing.T, c *http.Client, u string, v url.Values) (int, string) {
	t.Helper()
	cl := *c
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.PostForm(u, v)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location")
}

func TestCommentHTML(t *testing.T) {
	got := string(commentHTML("a<b>\n看 https://x.com/p?q=1&r=2。好"))
	want := `a&lt;b&gt;<br>看 <a href="https://x.com/p?q=1&amp;r=2" rel="nofollow ugc noopener" target="_blank">https://x.com/p?q=1&amp;r=2</a>。好`
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}
