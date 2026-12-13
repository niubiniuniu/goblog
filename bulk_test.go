package main

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestBulkManage(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	s := app.store
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin")
	csrf := csrfRe.FindStringSubmatch(page)[1]
	cat, _ := s.CreateCategory("游记")
	var ids []string
	for i := 0; i < 4; i++ {
		p, _ := s.SavePost(Post{Title: "文章" + strconv.Itoa(i), Content: "x", Draft: i == 3})
		ids = append(ids, strconv.Itoa(p.ID))
	}
	sel := url.Values{"csrf": {csrf}, "id": ids[:3]}
	do := func(extra url.Values) (int, string) {
		v := url.Values{}
		for k, x := range sel {
			v[k] = x
		}
		for k, x := range extra {
			v[k] = x
		}
		resp, err := c.PostForm(srv.URL+"/admin/bulk", v)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Location")
	}
	get := func(id string) Post {
		n, _ := strconv.Atoi(id)
		p, err := s.PostByID(n)
		if err != nil {
			t.Fatalf("文章 %s: %v", id, err)
		}
		return p
	}

	// 移动到分类
	code, loc := do(url.Values{"action": {"move"}, "category_id": {strconv.Itoa(cat.ID)}})
	if code != http.StatusSeeOther || !strings.Contains(loc, "ok=bulk_move&n=3") {
		t.Fatalf("移动: %d %s", code, loc)
	}
	for _, id := range ids[:3] {
		if get(id).CategoryName != "游记" {
			t.Fatal("没有移动到分类")
		}
	}
	if get(ids[3]).CategoryID != 0 {
		t.Fatal("没勾选的不应改动")
	}
	if _, body := getPage(t, c, srv.URL+loc); !strings.Contains(body, "已把 3 篇移动到“游记”") {
		t.Error("移动后的提示不对")
	}
	// 移到未分类
	do(url.Values{"action": {"move"}, "category_id": {"0"}})
	if get(ids[0]).CategoryID != 0 {
		t.Fatal("移到未分类失败")
	}
	// 不存在的分类
	if code, _ := do(url.Values{"action": {"move"}, "category_id": {"9999"}}); code != 400 {
		t.Errorf("不存在的分类应返回 400: %d", code)
	}
	// 改状态
	do(url.Values{"action": {"private"}})
	if !get(ids[1]).Private {
		t.Fatal("设为非公开失败")
	}
	do(url.Values{"action": {"public"}})
	if get(ids[1]).Private {
		t.Fatal("设为公开失败")
	}
	do(url.Values{"action": {"draft"}})
	if !get(ids[2]).Draft {
		t.Fatal("转为草稿失败")
	}
	do(url.Values{"action": {"publish"}})
	if get(ids[2]).Draft {
		t.Fatal("发布失败")
	}
	// 不用 JS：下拉框 + “应用”
	do(url.Values{"action": {"apply"}, "set": {"private"}, "category_id": {""}})
	if !get(ids[0]).Private {
		t.Fatal("表单“应用”失败")
	}
	if code, _ := do(url.Values{"action": {"bogus"}}); code != 400 {
		t.Errorf("未知操作应返回 400: %d", code)
	}
	if code, _ := post(t, c, srv.URL+"/admin/bulk", url.Values{"csrf": {csrf}, "action": {"trash"}}); code != 400 {
		t.Errorf("没勾选应返回 400: %d", code)
	}
	// 没有 CSRF
	if code, _ := post(t, c, srv.URL+"/admin/bulk", url.Values{"id": ids, "action": {"trash"}}); code != http.StatusForbidden {
		t.Errorf("缺少 CSRF 应拒绝: %d", code)
	}

	// 批量删除 → 回收站，带“撤销”
	code, loc = do(url.Values{"action": {"trash"}})
	if code != http.StatusSeeOther || !strings.Contains(loc, "undo=p"+ids[0]+"."+ids[1]+"."+ids[2]) {
		t.Fatalf("批量删除: %s", loc)
	}
	_, body := getPage(t, c, srv.URL+loc)
	if !strings.Contains(body, "已把 3 篇移到回收站") || strings.Count(body, `name="key"`) != 3 {
		t.Fatal("批量删除后应有撤销")
	}
	if pn, _ := s.TrashCount(); pn != 3 {
		t.Fatalf("回收站应有 3 篇: %d", pn)
	}
	// 撤销
	resp, _ := c.PostForm(srv.URL+"/admin/trash/bulk", url.Values{"csrf": {csrf}, "action": {"restore"}, "back": {"/admin"}, "key": {"p" + ids[0], "p" + ids[1], "p" + ids[2]}})
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != "/admin?ok=bulk_restore&n=3" {
		t.Errorf("撤销后跳转: %q", loc)
	}
	if pn, _ := s.TrashCount(); pn != 0 {
		t.Fatal("撤销失败")
	}

	// 回收站批量彻底删除（文章 + 附件）
	do(url.Values{"action": {"trash"}})
	_, up := uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"a.txt": []byte("a")})
	at, _ := s.AttachmentByPath(up["url"].(string))
	s.TrashAttachment(app.uploadDir, app.trashDir, at.ID)
	_, tr := getPage(t, c, srv.URL+"/admin/trash")
	if !strings.Contains(tr, `id="trashBar"`) || strings.Count(tr, `class="p-sel t-sel"`) != 4 {
		t.Fatal("回收站缺少批量选择")
	}
	resp, _ = c.PostForm(srv.URL+"/admin/trash/bulk", url.Values{"csrf": {csrf}, "action": {"purge"}, "key": {"p" + ids[0], "p" + ids[1], "f" + strconv.Itoa(at.ID)}})
	resp.Body.Close()
	if pn, fn := s.TrashCount(); pn != 1 || fn != 0 {
		t.Fatalf("批量彻底删除后剩 %d 篇 %d 附件", pn, fn)
	}
	resp, _ = c.PostForm(srv.URL+"/admin/trash/bulk", url.Values{"csrf": {csrf}, "action": {"restore"}, "key": {"p" + ids[2]}})
	resp.Body.Close()
	if !strings.Contains(resp.Header.Get("Location"), "/admin/trash?ok=bulk_restore&n=1") {
		t.Errorf("回收站恢复跳转: %s", resp.Header.Get("Location"))
	}

	// RSS 链接在顶部
	if _, home := getPage(t, noRedirectClient(), srv.URL+"/"); !strings.Contains(home, `class="icon-btn rss-btn" href="/feed.xml"`) || strings.Contains(home, `<p><a href="/feed.xml">RSS 订阅</a></p>`) {
		t.Error("RSS 订阅应在顶部")
	}
}
