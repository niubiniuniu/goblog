package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func restoreUpload(t *testing.T, c *http.Client, srvURL, csrf, name string, data []byte, header bool) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("csrf", csrf)
	fw, _ := mw.CreateFormFile("backup", name)
	fw.Write(data)
	mw.Close()
	req, _ := http.NewRequest("POST", srvURL+"/admin/restore", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if header {
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Accept", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestBackupAndRestore(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/settings")
	csrf := csrfRe.FindStringSubmatch(page)[1]

	// 准备数据：分类、两篇文章（其中一篇引用附件）、站点标题
	cat, err := app.store.CreateCategory("游记")
	if err != nil {
		t.Fatal(err)
	}
	_, up := uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"行程.pdf": []byte("%PDF-1.4 hello")})
	fileURL := up["url"].(string)
	p1, err := app.store.SavePost(Post{Title: "第一篇", Content: "看附件 [行程](" + fileURL + ")", CategoryID: cat.ID, Tags: []string{"山"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.store.SavePost(Post{Title: "第二篇", Content: "内容"}); err != nil {
		t.Fatal(err)
	}
	// 回收站里的附件也要进备份
	_, up2 := uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"旧图.txt": []byte("old")})
	trashed, _ := app.store.AttachmentByPath(up2["url"].(string))
	if _, err := app.store.TrashAttachment(app.uploadDir, app.trashDir, trashed.ID); err != nil {
		t.Fatal(err)
	}
	trashedFile := filepath.Join(app.trashDir, "uploads", filepath.FromSlash(trashed.Path))
	st := app.store.Settings()
	st.Title = "备份前的标题"
	if err := app.store.UpdateSettings(st); err != nil {
		t.Fatal(err)
	}

	// 下载完整备份
	resp, err := c.PostForm(srv.URL+"/admin/backup", url.Values{"csrf": {csrf}})
	if err != nil {
		t.Fatal(err)
	}
	full, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.HasPrefix(full, []byte{0x1f, 0x8b}) {
		t.Fatalf("备份下载失败: %d", resp.StatusCode)
	}
	// 只备份数据库
	resp, _ = c.PostForm(srv.URL+"/admin/backup", url.Values{"csrf": {csrf}, "files": {"0"}})
	dbOnly, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if len(dbOnly) == 0 || len(dbOnly) >= len(full)+1<<20 {
		t.Fatalf("只备份数据库大小异常: %d / %d", len(dbOnly), len(full))
	}

	// 备份之后改动数据：删文章、新增文章、改标题、删掉附件文件
	if err := app.store.DeletePost(p1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.store.SavePost(Post{Title: "备份之后才写的", Content: "x"}); err != nil {
		t.Fatal(err)
	}
	st.Title = "改过的标题"
	app.store.UpdateSettings(st)
	localFile := filepath.Join(app.uploadDir, filepath.FromSlash(strings.TrimPrefix(fileURL, "/uploads/")))
	if err := os.Remove(localFile); err != nil {
		t.Fatal(err)
	}
	os.Remove(trashedFile)

	// 没有 CSRF：拒绝
	if code, _ := restoreUpload(t, c, srv.URL, "wrong", "b.tar.gz", full, false); code != http.StatusForbidden {
		t.Fatalf("CSRF 错误应拒绝，实际 %d", code)
	}
	// 不是备份文件
	if code, body := restoreUpload(t, c, srv.URL, csrf, "x.tar.gz", []byte("hello world"), true); code != 400 || !strings.Contains(body, "不是 GoBlog 的备份") {
		t.Fatalf("非备份文件: %d %s", code, body)
	}
	if app.store.Settings().Title != "改过的标题" {
		t.Fatal("失败的恢复不应改动数据")
	}

	// 恢复完整备份
	code, body := restoreUpload(t, c, srv.URL, csrf, "goblog-backup.tar.gz", full, true)
	if code != 200 {
		t.Fatalf("恢复失败: %d %s", code, body)
	}
	var res struct {
		OK     bool          `json:"ok"`
		Safety string        `json:"safety"`
		Result RestoreResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil || !res.OK {
		t.Fatalf("返回格式: %s", body)
	}
	if _, err := os.Stat(trashedFile); err != nil {
		t.Error("回收站里的附件文件没有恢复")
	}
	if _, err := app.store.TrashedAttachment(trashed.ID); err != nil {
		t.Error("回收站里的附件记录没有恢复")
	}
	if res.Result.Posts != 2 || res.Result.Categories != 1 || res.Result.Files != 1 || res.Result.FilesWritten != 2 || !res.Result.WithFiles {
		t.Fatalf("恢复结果不对: %+v", res.Result)
	}
	if app.store.Settings().Title != "备份前的标题" {
		t.Errorf("站点设置没有恢复: %q", app.store.Settings().Title)
	}
	if _, err := os.Stat(localFile); err != nil {
		t.Error("附件文件没有恢复")
	}
	if _, err := os.Stat(filepath.Join(app.dataDir, res.Safety)); err != nil {
		t.Errorf("恢复前的自动备份不存在: %s", res.Safety)
	}
	got, err := app.store.PostByID(p1.ID)
	if err != nil || got.CategoryName != "游记" || len(got.Tags) != 1 {
		t.Fatalf("文章、分类、标签没有恢复: %+v %v", got, err)
	}
	if _, err := app.store.PostBySlug(slugify("备份之后才写的")); err == nil {
		t.Error("备份之后新增的文章应被替换掉")
	}
	// 当前登录保持有效
	if code, _ := getPage(t, c, srv.URL+"/admin"); code != 200 {
		t.Fatalf("恢复后登录失效: %d", code)
	}
	// 新文章的编号不会和恢复的冲突
	np, err := app.store.SavePost(Post{Title: "恢复后新写", Content: "y"})
	if err != nil || np.ID <= p1.ID {
		t.Fatalf("自增编号不对: %d %v", np.ID, err)
	}

	// 不用 JS 的表单提交（CSRF 放在第一个字段）也能恢复，完成后跳回设置页
	code, _ = restoreUpload(t, c, srv.URL, csrf, "db-only.tar.gz", dbOnly, false)
	if code != http.StatusSeeOther {
		t.Fatalf("表单恢复应跳转: %d", code)
	}

	// 直接恢复 .db 文件
	dbFile := filepath.Join(t.TempDir(), "x.db")
	if err := app.store.BackupTo(dbFile); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(dbFile)
	if code, body := restoreUpload(t, c, srv.URL, csrf, "x.db", data, true); code != 200 {
		t.Fatalf("恢复 .db 失败: %d %s", code, body)
	}

	// 自动备份最多保留 5 份
	for i := 0; i < 6; i++ {
		restoreUpload(t, c, srv.URL, csrf, "x.db", data, true)
		time.Sleep(2 * time.Millisecond)
	}
	ents, _ := os.ReadDir(filepath.Join(app.dataDir, "backups"))
	if len(ents) > keepSafetyBackups {
		t.Errorf("自动备份没有清理: %d 份", len(ents))
	}

	// “备份”页有恢复入口，导航里有“备份”
	if _, page := getPage(t, c, srv.URL+"/admin/backups"); !strings.Contains(page, `id="restoreForm"`) || !strings.Contains(page, "仅数据库") || !strings.Contains(page, `href="/admin/backups"`) {
		t.Error("备份页缺少恢复入口")
	}
}

func TestExtractBackupRejectsTraversal(t *testing.T) {
	var buf bytes.Buffer
	newTarGz(&buf, map[string]string{
		"../evil.txt":            "x",
		"/abs.txt":               "x",
		"uploads/../../evil2":    "x",
		"uploads/ok/a.txt":       "ok",
		"uploads/.hidden":        "x",
		"something-else/foo.txt": "x",
	})
	work := t.TempDir()
	if _, err := extractBackup(&buf, work); err != nil {
		t.Fatal(err)
	}
	var got []string
	filepath.Walk(filepath.Dir(work), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			got = append(got, p)
		}
		return nil
	})
	if len(got) != 1 || !strings.HasSuffix(got[0], filepath.Join("uploads", "ok", "a.txt")) {
		t.Fatalf("解包结果: %v", got)
	}
}

func newTarGz(w io.Writer, files map[string]string) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	tw.Close()
	return gz.Close()
}
