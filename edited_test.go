package main

import (
	"strings"
	"testing"
	"time"
)

func TestEditedTime(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	s := app.store
	p, err := s.SavePost(Post{Title: "春天", Content: "第一版", Tags: []string{"a"}, CreatedAt: time.Now().Add(-48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if p.Edited() {
		t.Fatal("新文章不应显示编辑时间（即使发布时间设在过去）")
	}
	// 原样保存：不算编辑
	p, _ = s.SavePost(p)
	if got, _ := s.PostByID(p.ID); got.Edited() {
		t.Fatal("内容没变不应更新编辑时间")
	}
	// 改内容：记录编辑时间
	p.Content = "第二版"
	p, _ = s.SavePost(p)
	got, _ := s.PostByID(p.ID)
	if !got.Edited() || time.Since(got.EditedAt) > time.Minute {
		t.Fatalf("修改内容后应有编辑时间: %v", got.EditedAt)
	}
	first := got.EditedAt
	// 只改标签也算编辑
	time.Sleep(1100 * time.Millisecond)
	got.Tags = []string{"a", "b"}
	s.SavePost(got)
	if g2, _ := s.PostByID(p.ID); !g2.EditedAt.After(first) {
		t.Fatal("修改标签应更新编辑时间")
	}
	// 草稿阶段的修改不算
	d, _ := s.SavePost(Post{Title: "草稿", Content: "x", Draft: true})
	d.Content = "y"
	d, _ = s.SavePost(d)
	d.Draft = false // 正式发布
	d, _ = s.SavePost(d)
	if d.Edited() {
		t.Fatal("草稿修改和发布不应算作编辑")
	}

	// 页面上显示发布时间和编辑时间
	_, page := getPage(t, noRedirectClient(), srv.URL+postURL(got))
	for _, want := range []string{"发布于 ", "编辑于 ", got.CreatedAt.Local().Format("2006年1月2日 15:04")} {
		if !strings.Contains(page, want) {
			t.Errorf("文章页缺少 %q", want)
		}
	}
	_, page = getPage(t, noRedirectClient(), srv.URL+postURL(d))
	if strings.Contains(page, "编辑于") {
		t.Error("没改过的文章不应显示编辑时间")
	}
	_, idx := getPage(t, noRedirectClient(), srv.URL+"/")
	if !strings.Contains(idx, `class="post-edited"`) {
		t.Error("首页列表缺少编辑时间")
	}

	// 点头像登录：未登录时头像链接到登录页并带上当前页面
	if !strings.Contains(idx, `class="brand-logo" href="/login?next=%2f"`) {
		t.Error("未登录时头像应链接到登录页")
	}
	_, pp := getPage(t, noRedirectClient(), srv.URL+postURL(d))
	if !strings.Contains(pp, `href="/login?next=%2fpost%2f`) {
		t.Errorf("文章页头像应带上 next")
	}
	c, _ := login(t, srv.URL, sent, false, "test")
	if _, adm := getPage(t, c, srv.URL+"/"); !strings.Contains(adm, `class="brand-logo" href="/admin"`) {
		t.Error("登录后头像应进入写作台")
	}
	if _, lp := getPage(t, noRedirectClient(), srv.URL+"/login"); strings.Contains(lp, `class="brand-logo" href=`) {
		t.Error("登录页的头像不需要链接")
	}
}
