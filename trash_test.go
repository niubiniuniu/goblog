package main

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTrashPostsAndFiles(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin")
	csrf := csrfRe.FindStringSubmatch(page)[1]
	cat, _ := app.store.CreateCategory("游记")
	p, err := app.store.SavePost(Post{Title: "要删的文章", Content: "正文", CategoryID: cat.ID, Tags: []string{"山"}})
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.Itoa(p.ID)

	// 删除文章：进回收站，前台访问不到，列表、分类、标签都不再计入
	code, _ := post(t, c, srv.URL+"/admin/delete/"+id, url.Values{"csrf": {csrf}})
	if code != http.StatusSeeOther {
		t.Fatalf("删除: %d", code)
	}
	if code, _ := getPage(t, noRedirectClient(), srv.URL+postURL(p)); code != 404 {
		t.Errorf("回收站里的文章前台应 404，实际 %d", code)
	}
	if list, total, _ := app.store.List(ListQuery{Kind: KindAll, Drafts: true}); total != 0 || len(list) != 0 {
		t.Error("回收站里的文章不应出现在列表")
	}
	if cats, _ := app.store.Categories(); cats[0].Total != 0 {
		t.Error("分类文章数不应计入回收站")
	}
	if tags, _ := app.store.TagCounts(true); len(tags) != 0 {
		t.Error("标签不应计入回收站")
	}
	if _, err := app.store.PostByID(p.ID); err == nil {
		t.Error("PostByID 不应返回回收站里的文章")
	}
	// 删除后的页面带“撤销”
	_, adm := getPage(t, c, srv.URL+"/admin?ok=trashed&undo=p"+id)
	if !strings.Contains(adm, "撤销") || !strings.Contains(adm, "/admin/trash/posts/"+id+"/restore") || !strings.Contains(adm, `class="tab-count">1<`) {
		t.Error("删除后应有撤销按钮和回收站数量")
	}
	// 回收站页面
	_, tr := getPage(t, c, srv.URL+"/admin/trash")
	if !strings.Contains(tr, "要删的文章") || !strings.Contains(tr, "30 天后自动清除") {
		t.Errorf("回收站页面缺少内容")
	}
	// 撤销：回到原页面，文章恢复，分类和标签都在
	resp, err := c.PostForm(srv.URL+"/admin/trash/posts/"+id+"/restore", url.Values{"csrf": {csrf}, "back": {"/admin"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != "/admin?ok=post_restored" {
		t.Errorf("撤销后应回到原页面: %q", loc)
	}
	got, err := app.store.PostByID(p.ID)
	if err != nil || got.CategoryName != "游记" || len(got.Tags) != 1 {
		t.Fatalf("恢复后的文章不完整: %+v %v", got, err)
	}
	// 外部跳转地址不接受
	app.store.TrashPost(p.ID)
	resp, _ = c.PostForm(srv.URL+"/admin/trash/posts/"+id+"/restore", url.Values{"csrf": {csrf}, "back": {"//evil.com"}})
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); !strings.HasPrefix(loc, "/admin/trash") {
		t.Errorf("不安全的 back 应被忽略: %q", loc)
	}
	// 彻底删除
	app.store.TrashPost(p.ID)
	post(t, c, srv.URL+"/admin/trash/posts/"+id+"/delete", url.Values{"csrf": {csrf}})
	if _, err := app.store.TrashedPost(p.ID); err == nil {
		t.Error("彻底删除后不应还在回收站")
	}

	// 附件：删除后文件移到 trash/，链接失效；恢复后链接重新可用
	_, up := uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"资料.pdf": []byte("%PDF-1.4 data")})
	u := up["url"].(string)
	at, _ := app.store.AttachmentByPath(u)
	fid := strconv.Itoa(at.ID)
	post(t, c, srv.URL+"/admin/files/"+fid+"/delete", url.Values{"csrf": {csrf}})
	if code, _ := getPage(t, noRedirectClient(), srv.URL+u); code != 404 {
		t.Errorf("回收站里的附件不应能下载: %d", code)
	}
	if _, err := os.Stat(filepath.Join(app.trashDir, "uploads", filepath.FromSlash(at.Path))); err != nil {
		t.Error("附件文件应移到回收站目录")
	}
	if list, _ := app.store.Attachments(); len(list) != 0 {
		t.Error("附件列表不应包含回收站里的附件")
	}
	// 整理附件列表不会把回收站里的附件当成丢失而删掉
	app.store.SyncAttachments(app.uploadDir)
	if _, err := app.store.TrashedAttachment(at.ID); err != nil {
		t.Fatal("SyncAttachments 误删了回收站里的附件")
	}
	post(t, c, srv.URL+"/admin/trash/files/"+fid+"/restore", url.Values{"csrf": {csrf}})
	if code, body := getPage(t, noRedirectClient(), srv.URL+u); code != 200 || body != "%PDF-1.4 data" {
		t.Errorf("恢复后附件应能下载: %d", code)
	}
	// 清空回收站
	post(t, c, srv.URL+"/admin/files/"+fid+"/delete", url.Values{"csrf": {csrf}})
	p2, _ := app.store.SavePost(Post{Title: "另一篇", Content: "x"})
	app.store.TrashPost(p2.ID)
	if np, nf := app.store.TrashCount(); np != 1 || nf != 1 {
		t.Fatalf("回收站数量: %d %d", np, nf)
	}
	post(t, c, srv.URL+"/admin/trash/empty", url.Values{"csrf": {csrf}})
	if np, nf := app.store.TrashCount(); np+nf != 0 {
		t.Fatal("清空回收站失败")
	}
	if _, err := os.Stat(filepath.Join(app.trashDir, "uploads", filepath.FromSlash(at.Path))); !os.IsNotExist(err) {
		t.Error("清空后文件应被删除")
	}
	if _, tr := getPage(t, c, srv.URL+"/admin/trash"); !strings.Contains(tr, "回收站是空的") {
		t.Error("空回收站提示")
	}
}

func TestTrashAutoPurge(t *testing.T) {
	app, _, _, _ := newTestApp(t)
	old, _ := app.store.SavePost(Post{Title: "很久以前删的", Content: "x"})
	recent, _ := app.store.SavePost(Post{Title: "刚删的", Content: "y"})
	app.store.TrashPost(old.ID)
	app.store.TrashPost(recent.ID)
	app.store.db.Exec(`UPDATE posts SET deleted_at = ? WHERE id = ?`, time.Now().AddDate(0, 0, -31).Unix(), old.ID)
	app.purgeExpiredTrash()
	if _, err := app.store.TrashedPost(old.ID); err == nil {
		t.Error("超过 30 天的应自动彻底删除")
	}
	if _, err := app.store.TrashedPost(recent.ID); err != nil {
		t.Error("未过期的不应删除")
	}
	// trash_days = 0：不自动清除
	cfg := *app.cfg()
	cfg.TrashDays = 0
	app.SetConfig(&cfg)
	app.store.db.Exec(`UPDATE posts SET deleted_at = ? WHERE id = ?`, time.Now().AddDate(-1, 0, 0).Unix(), recent.ID)
	app.purgeExpiredTrash()
	if _, err := app.store.TrashedPost(recent.ID); err != nil {
		t.Error("trash_days = 0 时不应自动清除")
	}
}
