package main

import (
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDiffLines(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for n := 0; n < 300; n++ {
		mk := func() (out []string) {
			for i := rnd.Intn(12); i > 0; i-- {
				out = append(out, string(rune('a'+rnd.Intn(4))))
			}
			return
		}
		a, b := mk(), mk()
		var x, y []string
		for _, o := range diffLines(a, b) {
			if o.kind != '+' {
				x = append(x, o.text)
			}
			if o.kind != '-' {
				y = append(y, o.text)
			}
		}
		if strings.Join(x, "|") != strings.Join(a, "|") || strings.Join(y, "|") != strings.Join(b, "|") {
			t.Fatalf("对比结果拼不回原文: %v %v", a, b)
		}
	}
	// 行内改动、折叠、换行符差异
	same := strings.Repeat("不变\n", 20)
	d, add, del := buildDiff(same+"端口是 8080，重启生效", strings.ReplaceAll(same, "\n", "\r\n")+"端口是 9090，重启生效")
	if add != 1 || del != 1 || d[0].Kind != "skip" || d[0].Skip != 17 {
		t.Fatalf("%d %d %+v", add, del, d)
	}
	if l := d[len(d)-1]; l.Kind != "add" || l.Pre != "端口是 " || l.Mid != "909" || l.Post != "0，重启生效" {
		t.Fatalf("行内改动: %+v", l)
	}
	// 特别长的文章不会占用大量内存
	var p, q strings.Builder
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&p, "a%d\n", i)
		fmt.Fprintf(&q, "b%d\n", i)
	}
	if _, add, del := buildDiff(p.String(), q.String()); add != 5000 || del != 5000 {
		t.Fatal(add, del)
	}
}

func TestRevisions(t *testing.T) {
	app, _, _, _ := newTestApp(t)
	s := app.store
	cat, err := s.CreateCategory("运维")
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.SavePost(Post{Title: "一", Content: "第一行\n第二行", Tags: []string{"a", "b"}})
	s.SavePost(p) // 原样保存
	p.Content = "第一行\r\n第二行"
	p, _ = s.SavePost(p) // 只有换行符不同
	p.Private, p.CategoryID = true, cat.ID
	p, _ = s.SavePost(p) // 只改状态和分类
	if n := s.RevisionCount(p.ID); n != 1 {
		t.Fatalf("内容没变不应产生新版本: %d", n)
	}
	p.Title, p.Content, p.Tags = "二", "第一行\n改过\n新增", []string{"c"}
	p, _ = s.SavePost(p)
	list, _ := s.Revisions(p.ID)
	if len(list) != 2 || list[0].Seq != 2 || list[0].Added != 2 || list[0].Removed != 1 {
		t.Fatalf("%+v", list)
	}
	// 恢复：标题、正文、标签回到旧版，分类和非公开保持现在的
	if _, _, err := s.RestoreRevision(p.ID, list[1].ID); err != nil {
		t.Fatal(err)
	}
	g, _ := s.PostByID(p.ID)
	if g.Title != "一" || normText(g.Content) != "第一行\n第二行" || strings.Join(g.Tags, ",") != "a,b" || !g.Private || g.CategoryID != cat.ID || g.Slug != p.Slug {
		t.Fatalf("恢复后: %+v", g)
	}
	list, _ = s.Revisions(p.ID)
	if len(list) != 3 || list[0].FromSeq != 1 {
		t.Fatalf("恢复应产生新版本: %+v", list)
	}
	// 恢复错了：再恢复回去
	s.RestoreRevision(p.ID, list[1].ID)
	if g, _ = s.PostByID(p.ID); g.Title != "二" {
		t.Fatal("应能恢复回来")
	}
	// 不能用别的文章的版本
	o, _ := s.SavePost(Post{Title: "另一篇", Content: "x"})
	if _, _, err := s.RestoreRevision(o.ID, list[0].ID); err != ErrRevisionNotFound {
		t.Fatal(err)
	}

	// 升级前就有的文章：第一次修改时把原来的内容也存下来
	s.db.Exec(`DELETE FROM revisions`)
	s.db.Exec(`UPDATE posts SET updated_at = 1000000 WHERE id = ?`, o.ID)
	o.Content = "y"
	s.SavePost(o)
	list, _ = s.Revisions(o.ID)
	if len(list) != 2 || list[1].SavedAt.Unix() != 1000000 {
		t.Fatalf("旧文章: %+v", list)
	}
	if r, _ := s.Revision(o.ID, list[1].ID); r.Content != "x" {
		t.Fatal("没有保留修改前的内容")
	}

	// 超出上限删最旧的，编号继续增长
	for i := 0; i < maxRevisions+5; i++ {
		o.Content = strconv.Itoa(i)
		s.SavePost(o)
	}
	list, _ = s.Revisions(o.ID)
	if len(list) != maxRevisions || list[0].Seq != maxRevisions+7 {
		t.Fatal(len(list), list[0].Seq)
	}
	// 彻底删除文章时历史一起删掉
	s.DeletePost(o.ID)
	if s.RevisionCount(o.ID) != 0 {
		t.Fatal("历史没有随文章删除")
	}
}

func TestHistoryAttachmentsAndBackup(t *testing.T) {
	app, _, _, _ := newTestApp(t)
	s := app.store
	p, _ := s.SavePost(Post{Title: "t", Content: "![](/uploads/2026/01/old.png)", Private: true})
	p.Content = "没有图了"
	p, _ = s.SavePost(p)
	if h, _ := s.historyUploads(); !h["2026/01/old.png"] {
		t.Fatal(h)
	}
	// 非公开文章旧版本里的附件，访客仍然打不开
	if pr, _ := s.protectedUploads(); !pr["2026/01/old.png"] {
		t.Fatal("旧版本里的附件变成公开了")
	}
	// 备份和恢复包含历史
	b, err := app.createBackup(false, false)
	if err != nil {
		t.Fatal(err)
	}
	s.ClearRevisions(p.ID)
	if s.RevisionCount(p.ID) != 1 {
		t.Fatal("清除后应只剩当前版本")
	}
	if _, err := restoreBackup(s, filepath.Join(backupsDir(app.dataDir), b.Name), app.dataDir, app.uploadDir); err != nil {
		t.Fatal(err)
	}
	if n := s.RevisionCount(p.ID); n != 2 {
		t.Fatalf("恢复备份后历史: %d", n)
	}
}

func TestHistoryPages(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	p, _ := app.store.SavePost(Post{Title: "旧标题", Content: "旧的 <script>alert(1)</script>"})
	p.Title, p.Content = "新标题", "新的"
	p, _ = app.store.SavePost(p)
	base := srv.URL + "/admin/history/" + strconv.Itoa(p.ID)
	if code, body := getPage(t, noRedirectClient(), base); code == 200 || strings.Contains(body, "旧标题") {
		t.Fatal("访客能看到历史记录")
	}
	c, _ := login(t, srv.URL, sent, false, "test")
	list, _ := app.store.Revisions(p.ID)
	old := strconv.Itoa(list[1].ID)
	code, page := getPage(t, c, base) // 默认打开上一个版本，和当前对比
	if code != 200 || !strings.Contains(page, "恢复到这个版本") || !strings.Contains(page, "<del>旧标题</del>") || !strings.Contains(page, "&lt;script&gt;") {
		t.Fatalf("%d\n%s", code, page)
	}
	for _, v := range []string{"current", "prev", "html", "md"} {
		for _, r := range list {
			code, page := getPage(t, c, base+"?v="+strconv.Itoa(r.ID)+"&view="+v)
			if code != 200 || strings.Contains(page, "<script>alert") {
				t.Fatalf("%s %d: %d", v, r.ID, code)
			}
		}
	}
	csrf := csrfRe.FindStringSubmatch(page)[1]
	if code, _ := post(t, c, base+"/"+old+"/restore", url.Values{}); code != http.StatusForbidden {
		t.Fatalf("没有 CSRF 令牌: %d", code)
	}
	if code, _ := post(t, c, base+"/"+old+"/restore", url.Values{"csrf": {csrf}}); code != http.StatusSeeOther {
		t.Fatal(code)
	}
	if g, _ := app.store.PostByID(p.ID); g.Title != "旧标题" {
		t.Fatal("没有恢复")
	}
	if code, _ := post(t, c, base+"/999999/restore", url.Values{"csrf": {csrf}}); code != 404 {
		t.Fatal(code)
	}
	if _, page := getPage(t, c, srv.URL+"/admin/edit/"+strconv.Itoa(p.ID)); !strings.Contains(page, "历史记录 3") {
		t.Fatal("编辑页没有历史记录入口")
	}
	if code, _ := post(t, c, base+"/clear", url.Values{"csrf": {csrf}}); code != http.StatusSeeOther || app.store.RevisionCount(p.ID) != 1 {
		t.Fatal("清除旧版本")
	}
	if code, _ := getPage(t, c, srv.URL+"/admin/history/9999"); code != 404 {
		t.Fatal(code)
	}
}
