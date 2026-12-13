package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func checkUpload(t *testing.T, c *http.Client, srvURL, csrf string, files ...map[string]any) []any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"files": files})
	req, _ := http.NewRequest("POST", srvURL+"/admin/upload/check", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("check: %d", resp.StatusCode)
	}
	var out struct{ Files []any }
	json.NewDecoder(resp.Body).Decode(&out)
	return out.Files
}

func sumOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func countFiles(t *testing.T, dir string) int {
	n := 0
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func TestUploadDedupe(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/files")
	csrf := csrfRe.FindStringSubmatch(page)[1]
	data := []byte("%PDF-1.4 同一份文件")

	st, first := uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"报告.pdf": data})
	if st != 200 || first["dup"] != nil {
		t.Fatalf("第一次上传: %d %v", st, first)
	}
	at, _ := app.store.AttachmentByPath(first["url"].(string))
	if at.SHA256 != sumOf(data) {
		t.Fatalf("没有记录哈希: %q", at.SHA256)
	}

	// 浏览器先问：已经有了 → 秒传
	res := checkUpload(t, c, srv.URL, csrf,
		map[string]any{"name": "改了名字.pdf", "size": len(data), "sha256": sumOf(data)},
		map[string]any{"name": "新文件.txt", "size": 3, "sha256": sumOf([]byte("new"))},
		map[string]any{"name": "坏的", "size": 3, "sha256": "zzz"})
	if len(res) != 3 || res[1] != nil || res[2] != nil {
		t.Fatalf("check 结果: %v", res)
	}
	hit := res[0].(map[string]any)
	if hit["dup"] != true || hit["url"] != first["url"] || hit["name"] != "报告.pdf" {
		t.Fatalf("秒传结果: %v", hit)
	}

	// 不先问、直接再传一次：服务器也会认出来，不存第二份
	_, again := uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"副本.pdf": data})
	if again["dup"] != true || again["url"] != first["url"] {
		t.Fatalf("重复上传: %v", again)
	}
	list, _ := app.store.Attachments()
	if len(list) != 1 || countFiles(t, app.uploadDir) != 1 {
		t.Fatalf("应该只有一个附件: %d 条记录, %d 个文件", len(list), countFiles(t, app.uploadDir))
	}

	// 在回收站里的同一个文件：秒传时自动恢复
	if _, err := app.store.TrashAttachment(app.uploadDir, app.trashDir, at.ID); err != nil {
		t.Fatal(err)
	}
	res = checkUpload(t, c, srv.URL, csrf, map[string]any{"name": "x.pdf", "size": len(data), "sha256": sumOf(data)})
	if hit, _ := res[0].(map[string]any); hit == nil || hit["restored"] != true {
		t.Fatalf("回收站里的应该被恢复: %v", res)
	}
	if _, err := app.store.AttachmentByID(at.ID); err != nil {
		t.Fatal("没有恢复:", err)
	}
	if code, _ := getPage(t, c, srv.URL+first["url"].(string)); code != 200 {
		t.Fatalf("恢复后访问: %d", code)
	}

	// 记录还在、文件被手工删掉了：不能秒传
	os.Remove(filepath.Join(app.uploadDir, filepath.FromSlash(at.Path)))
	if res = checkUpload(t, c, srv.URL, csrf, map[string]any{"name": "x.pdf", "size": len(data), "sha256": sumOf(data)}); res[0] != nil {
		t.Fatalf("文件不在了还秒传: %v", res)
	}
}

func TestBackfillHashes(t *testing.T) {
	app, _, _, _ := newTestApp(t)
	dir := filepath.Join(app.uploadDir, "2020", "01")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "old.txt"), []byte("旧文件"), 0o644)
	if added, _, _ := app.store.SyncAttachments(app.uploadDir); added != 1 {
		t.Fatal("没有登记旧文件")
	}
	app.backfillHashes()
	deadline := time.Now().Add(3 * time.Second)
	for {
		at, err := app.store.AttachmentByHash(sumOf([]byte("旧文件")), int64(len("旧文件")))
		if err == nil && at.Name == "old.txt" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("没有补算哈希")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestFilesBulkTrashAndUndo(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/files")
	csrf := csrfRe.FindStringSubmatch(page)[1]
	_, up := uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"a.txt": []byte("a"), "b.txt": []byte("b"), "c.txt": []byte("c")})
	var ids []string
	for _, f := range up["files"].([]any) {
		m := f.(map[string]any)
		if m["name"] != "c.txt" {
			ids = append(ids, strconv.Itoa(int(m["id"].(float64))))
		}
	}
	// 页面上有全选和每行的勾选框
	_, page = getPage(t, c, srv.URL+"/admin/files")
	for _, want := range []string{`id="fileAll"`, `class="p-sel f-sel"`, `id="fileBulk"`, `id="fileBar"`} {
		if !strings.Contains(page, want) {
			t.Errorf("附件页缺少 %s", want)
		}
	}
	noRedirect := *c
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.PostForm(srv.URL+"/admin/files/bulk", url.Values{"csrf": {csrf}, "action": {"trash"}, "id": ids})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(loc, "undo=f") {
		t.Fatalf("批量删除: %d %s", resp.StatusCode, loc)
	}
	if list, _ := app.store.Attachments(); len(list) != 1 || list[0].Name != "c.txt" {
		t.Fatalf("剩下的附件不对: %v", list)
	}
	_, page = getPage(t, c, srv.URL+loc)
	if !strings.Contains(page, "已把 2 个附件移到回收站") || strings.Count(page, `name="key" value="f`) != 2 {
		t.Fatal("没有批量撤销提示")
	}
	// 撤销
	code, _ := post(t, c, srv.URL+"/admin/trash/bulk", url.Values{"csrf": {csrf}, "action": {"restore"}, "key": {"f" + ids[0], "f" + ids[1]}, "back": {"/admin/files"}})
	if code != http.StatusSeeOther {
		t.Fatalf("撤销: %d", code)
	}
	if list, _ := app.store.Attachments(); len(list) != 3 {
		t.Fatalf("撤销后应有 3 个附件，实际 %d", len(list))
	}
	// 没勾选
	code, _ = post(t, c, srv.URL+"/admin/files/bulk", url.Values{"csrf": {csrf}, "action": {"trash"}})
	if code != http.StatusBadRequest {
		t.Fatalf("没勾选: %d", code)
	}
}
