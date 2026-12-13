package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func TestStorePosts(t *testing.T) {
	s, _ := openTest(t)
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.Local)
	var ids []int
	for i := 0; i < 5; i++ {
		p, err := s.SavePost(Post{Title: "同一个标题", Content: "**正文** 关键字Go", Tags: []string{"Go", "随笔"},
			CreatedAt: base.Add(time.Duration(i) * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
		want := "同一个标题"
		if i > 0 {
			want += "-" + string(rune('0'+i+1))
		}
		if p.Slug != want {
			t.Errorf("slug = %q, want %q", p.Slug, want)
		}
		if !strings.Contains(p.HTML, "<strong>正文</strong>") || p.Summary == "" {
			t.Errorf("html/summary 没有生成: %q / %q", p.HTML, p.Summary)
		}
	}
	if _, err := s.SavePost(Post{Title: "草稿", Draft: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SavePost(Post{Title: "关于", IsPage: true, Content: "页面"}); err != nil {
		t.Fatal(err)
	}

	posts, total, err := s.List(ListQuery{Kind: KindPosts, Limit: 2, Offset: 2})
	if err != nil {
		t.Fatal(err)
	}
	if total != 5 || len(posts) != 2 || posts[0].ID != ids[2] {
		t.Fatalf("分页错误: total=%d len=%d first=%v", total, len(posts), posts)
	}
	if len(posts[0].Tags) != 2 || posts[0].Tags[0] != "Go" {
		t.Errorf("标签读取错误: %v", posts[0].Tags)
	}
	if posts[0].Content != "" {
		t.Errorf("列表不应读取正文")
	}

	if _, n, _ := s.List(ListQuery{Kind: KindPosts, Search: "关键字go"}); n != 5 {
		t.Errorf("搜索（不区分大小写）结果 = %d", n)
	}
	if _, n, _ := s.List(ListQuery{Kind: KindPosts, Tag: "随笔"}); n != 5 {
		t.Errorf("标签筛选结果 = %d", n)
	}
	if _, n, _ := s.List(ListQuery{Kind: KindAll, Drafts: true}); n != 7 {
		t.Errorf("全部数量 = %d", n)
	}
	if pages, _, _ := s.List(ListQuery{Kind: KindPages}); len(pages) != 1 || pages[0].Title != "关于" {
		t.Errorf("页面列表错误: %v", pages)
	}

	mid, _ := s.PostByID(ids[2])
	older, newer, err := s.Neighbors(mid, false)
	if err != nil || older == nil || newer == nil || older.ID != ids[1] || newer.ID != ids[3] {
		t.Errorf("相邻文章错误: %v %v %v", older, newer, err)
	}

	tags, _ := s.TagCounts(false)
	if len(tags) != 2 || tags[0].Count != 5 {
		t.Errorf("标签统计错误: %v", tags)
	}
	if p, d, pg, _ := s.Stats(); p != 5 || d != 1 || pg != 1 {
		t.Errorf("统计 = %d %d %d", p, d, pg)
	}

	// 更新：保留发布时间，替换标签
	mid.Tags = []string{"新标签"}
	mid.CreatedAt = time.Time{}
	up, err := s.SavePost(mid)
	if err != nil || !up.CreatedAt.Equal(base.Add(2*time.Hour)) || up.Slug != "同一个标题-3" {
		t.Errorf("更新错误: %+v %v", up, err)
	}
	got, _ := s.PostBySlug("同一个标题-3")
	if strings.Join(got.Tags, ",") != "新标签" {
		t.Errorf("更新标签失败: %v", got.Tags)
	}

	if err := s.DeletePost(ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePost(ids[0]); err != ErrNotFound {
		t.Errorf("重复删除应返回 ErrNotFound, got %v", err)
	}
	if _, err := s.PostByID(ids[0]); err != ErrNotFound {
		t.Errorf("删除后仍能读到")
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM post_tags WHERE post_id = ?`, ids[0]).Scan(&n)
	if n != 0 {
		t.Errorf("标签没有一起删除")
	}
}

func TestStoreSettingsAndAuth(t *testing.T) {
	s, dir := openTest(t)
	st := s.Settings()
	st.Title, st.PostsPerPage = "新标题", 7
	if err := s.UpdateSettings(st); err != nil {
		t.Fatal(err)
	}
	old := s.SessionSecret()
	if len(old) < 32 {
		t.Fatal("会话密钥没有生成")
	}
	if err := s.RotateSessionSecret(); err != nil {
		t.Fatal(err)
	}
	secret := string(s.SessionSecret())
	if string(old) == secret {
		t.Error("会话密钥应更换")
	}
	s.Close()

	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := s2.Settings(); got.Title != "新标题" || got.PostsPerPage != 7 {
		t.Errorf("重开后设置丢失: %+v", got)
	}
	if string(s2.SessionSecret()) != secret {
		t.Error("重开后会话密钥丢失")
	}
}

func TestStoreConcurrentWrites(t *testing.T) {
	s, _ := openTest(t)
	var wg sync.WaitGroup
	errs := make(chan error, 80)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.SavePost(Post{Title: "并发", Tags: []string{"x"}})
			errs <- err
			_, _, err = s.List(ListQuery{Kind: KindAll})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, n, _ := s.List(ListQuery{Kind: KindAll}); n != 40 {
		t.Errorf("并发写入后数量 = %d", n)
	}
}

func TestImportLegacyJSON(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"settings":{"title":"旧博客","posts_per_page":5},
	"auth":{"password_hash":"x","password_salt":"y","session_secret":""},
	"next_id":3,
	"posts":[
	 {"id":1,"slug":"hello","title":"你好","content":"# 标题","tags":["Go"],"created_at":"2025-05-01T08:00:00+08:00","updated_at":"2025-05-01T08:00:00+08:00"},
	 {"id":2,"slug":"about","title":"关于","content":"我","is_page":true,"created_at":"2025-05-02T08:00:00+08:00","updated_at":"2025-05-02T08:00:00+08:00"}]}`
	if err := os.WriteFile(filepath.Join(dir, "blog.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Settings().Title != "旧博客" {
		t.Errorf("设置没导入: %+v", s.Settings())
	}
	p, err := s.PostBySlug("hello")
	if err != nil || p.ID != 1 || !strings.Contains(p.HTML, "<h1") || len(p.Tags) != 1 {
		t.Errorf("文章没导入: %+v %v", p, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "blog.json.imported")); err != nil {
		t.Errorf("原文件应改名: %v", err)
	}
	// 新文章的 ID 要接在旧 ID 后面
	np, _ := s.SavePost(Post{Title: "新的"})
	if np.ID != 3 {
		t.Errorf("新文章 ID = %d", np.ID)
	}
}

func TestBackup(t *testing.T) {
	s, dir := openTest(t)
	s.SavePost(Post{Title: "要备份的"})
	dst := filepath.Join(dir, "copy.db")
	if err := s.BackupTo(dst); err != nil {
		t.Fatal(err)
	}
	if err := s.BackupTo(dst); err == nil {
		t.Error("目标已存在时应报错")
	}
	bdir := t.TempDir()
	if err := os.Rename(dst, filepath.Join(bdir, "blog.db")); err != nil {
		t.Fatal(err)
	}
	b, err := OpenStore(bdir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, n, _ := b.List(ListQuery{Kind: KindAll}); n != 1 {
		t.Errorf("备份内容不对，数量 = %d", n)
	}
}
