package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type slowReader struct {
	s string
	i int
}

func (r *slowReader) Read(p []byte) (int, error) {
	if r.i >= len(r.s) {
		return 0, io.EOF
	}
	time.Sleep(10 * time.Millisecond)
	p[0] = r.s[r.i]
	r.i++
	return 1, nil
}

func statusOf(t *testing.T, c *http.Client, u string) (int, http.Header) {
	t.Helper()
	r, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	return r.StatusCode, r.Header
}

func putUpload(t *testing.T, app *App, name, body string) {
	t.Helper()
	p := filepath.Join(app.uploadDir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 文件名是中文、带空格括号、写成 %XX 的附件，同样要随非公开文章一起保护。
func TestProtectAnyFileName(t *testing.T) {
	app, srv, _, _ := newTestApp(t)
	names := map[string]string{ // 文件名 → 正文里的写法
		"合同.pdf":        "[f](/uploads/合同.pdf)",
		"报价单.pdf":       "[f](/uploads/%E6%8A%A5%E4%BB%B7%E5%8D%95.pdf)",
		"a b (1).pdf":   "[f](</uploads/a b (1).pdf>)",
		"c d.pdf":       "[f](/uploads/c%20d.pdf)",
		"plain-1.pdf":   "见 /uploads/plain-1.pdf。",
		"follow.pdf":    "/uploads/follow.pdf下载",
		"two.pdf":       "[a](/uploads/合同.pdf)[b](/uploads/two.pdf)",
		"sub/图 (2).png": "![x](/uploads/sub/图 (2).png \"标题\")",
	}
	for n, md := range names {
		putUpload(t, app, n, n)
		if _, err := app.store.SavePost(Post{Title: n, Content: md, Private: true}); err != nil {
			t.Fatal(err)
		}
	}
	putUpload(t, app, "公开.pdf", "公开的")
	if _, _, err := app.store.SyncAttachments(app.uploadDir); err != nil {
		t.Fatal(err)
	}
	list, _ := app.store.Attachments()
	if len(list) != len(names)+1 {
		t.Fatalf("附件数 %d", len(list))
	}
	for _, a := range list {
		want := 404
		if a.Path == "公开.pdf" {
			want = 200
		} else if a.Refs == 0 {
			t.Errorf("%s 应该算作被引用", a.Path)
		}
		u := srv.URL + "/uploads/" + strings.ReplaceAll(a.Path, " ", "%20")
		if c, _ := statusOf(t, noRedirectClient(), u); c != want {
			t.Errorf("访客打开 %s：%d，应为 %d", a.Path, c, want)
		}
	}
	// 公开文章也用了它，就恢复公开
	if _, err := app.store.SavePost(Post{Title: "公开文章", Content: "[f](/uploads/合同.pdf)"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := statusOf(t, noRedirectClient(), srv.URL+"/uploads/合同.pdf"); c != 200 {
		t.Errorf("公开文章引用后应能打开：%d", c)
	}
}

func TestUploadGuardFailsClosed(t *testing.T) {
	app, srv, _, _ := newTestApp(t)
	putUpload(t, app, "x.pdf", "x")
	if _, err := app.store.db.Exec(`ALTER TABLE attachments RENAME COLUMN private TO private2`); err != nil {
		t.Fatal(err)
	}
	if c, _ := statusOf(t, noRedirectClient(), srv.URL+"/uploads/x.pdf"); c != 404 {
		t.Fatalf("查询出错时应拒绝访问，得到 %d", c)
	}
}

// 上传备份超过服务器默认读取时限也不能断。
func TestRestoreSlowUpload(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	cl, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, cl, srv.URL+"/admin/backups")
	h := httptest.NewUnstartedServer(app.routes())
	h.Config.ReadTimeout = 400 * time.Millisecond
	h.Config.WriteTimeout = 400 * time.Millisecond
	h.Start()
	defer h.Close()
	body := "--B\r\nContent-Disposition: form-data; name=\"backup\"; filename=\"a.db\"\r\n\r\nxxxxxxxxxxxx\r\n--B--\r\n"
	req, _ := http.NewRequest("POST", h.URL+"/admin/restore", &slowReader{s: body})
	req.Header.Set("Content-Type", "multipart/form-data; boundary=B")
	req.Header.Set("X-CSRF-Token", csrfRe.FindStringSubmatch(page)[1])
	req.Header.Set("Accept", "application/json")
	for _, ck := range cl.Jar.Cookies(req.URL) {
		req.AddCookie(ck)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), "不是 GoBlog 的备份文件") {
		t.Fatalf("应该收完整个文件再判断内容，得到 %d %s", resp.StatusCode, b)
	}
}

func tarNames(t *testing.T, b []byte) map[string]string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr, out := tar.NewReader(gz), map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		c, _ := io.ReadAll(tr)
		if _, dup := out[h.Name]; dup {
			t.Errorf("%s 重复", h.Name)
		}
		out[h.Name] = string(c)
	}
}

type hookWriter struct {
	bytes.Buffer
	hook func()
}

func (h *hookWriter) Write(p []byte) (int, error) {
	if h.hook != nil {
		f := h.hook
		h.hook = nil
		f()
	}
	return h.Buffer.Write(p)
}

// 备份进行中附件被删除、恢复、彻底删除，备份都要成功，而且和数据库快照一致。
func TestBackupWhileFilesMove(t *testing.T) {
	app, _, _, _ := newTestApp(t)
	for _, n := range []string{"a.txt", "b.txt", "gone.txt", ".uploading-half.bin"} {
		putUpload(t, app, n, n)
	}
	app.store.SyncAttachments(app.uploadDir)
	ids := map[string]int{}
	list, _ := app.store.Attachments()
	for _, a := range list {
		ids[a.Path] = a.ID
	}
	if _, err := app.store.TrashAttachment(app.uploadDir, app.trashDir, ids["b.txt"]); err != nil {
		t.Fatal(err)
	}
	w := &hookWriter{hook: func() { // 数据库快照已经生成，开始写压缩包
		_, e1 := app.store.TrashAttachment(app.uploadDir, app.trashDir, ids["a.txt"])
		_, e2 := app.store.RestoreAttachment(app.uploadDir, app.trashDir, ids["b.txt"])
		e3 := os.Remove(filepath.Join(app.uploadDir, "gone.txt"))
		if err := errors.Join(e1, e2, e3); err != nil {
			t.Error(err)
		}
	}}
	if err := writeBackup(w, app.store, app.dataDir, app.uploadDir, true); err != nil {
		t.Fatal(err)
	}
	got := tarNames(t, w.Bytes())
	if got["uploads/a.txt"] != "a.txt" || got["trash/uploads/b.txt"] != "b.txt" {
		t.Fatalf("附件位置不对: %v", got)
	}
	for n := range got {
		if strings.Contains(n, "gone") || strings.Contains(n, "uploading") {
			t.Errorf("不该有 %s", n)
		}
	}
}

// 下载备份中途出错：连接要断开，不能让浏览器以为下载完了。
func TestBackupDownloadAborts(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	cl, _ := login(t, srv.URL, sent, false, "test")
	big := strings.Repeat(randomHex(512), 2048) // 2 MB
	putUpload(t, app, "1.bin", big)
	app.store.SyncAttachments(app.uploadDir)
	// 回收站目录里放一个打不开的路径：trash/uploads 是自己指向自己的链接
	os.MkdirAll(app.trashDir, 0o755)
	p := filepath.Join(app.trashDir, "uploads")
	os.RemoveAll(p)
	if err := os.Symlink(p, p); err != nil {
		t.Skip(err)
	}
	putUpload(t, app, "2.bin", "x")
	app.store.SyncAttachments(app.uploadDir)
	os.Remove(filepath.Join(app.uploadDir, "2.bin"))
	_, page := getPage(t, cl, srv.URL+"/admin/backups")
	r, err := cl.PostForm(srv.URL+"/admin/backup", map[string][]string{"csrf": {csrfRe.FindStringSubmatch(page)[1]}})
	if err != nil {
		return
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("状态 %d", r.StatusCode)
	}
	if _, err := io.ReadAll(r.Body); err == nil {
		t.Fatal("备份没写完，下载却显示成功")
	}
}

func TestSafeNext(t *testing.T) {
	for _, bad := range []string{"", "x", "//evil.com", "/\\evil.com", "/\t/evil.com", "/\n/evil.com", "/a\\b", "https://evil.com"} {
		if got := safeNext(bad); got != "/admin" {
			t.Errorf("safeNext(%q) = %q", bad, got)
		}
	}
	for _, ok := range []string{"/", "/post/1", "/admin?ok=1&n=2#x"} {
		if got := safeNext(ok); got != ok {
			t.Errorf("safeNext(%q) = %q", ok, got)
		}
	}
}

func TestPageCacheHeaders(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	app.store.SavePost(Post{Title: "a", Content: "![x](/uploads/a.png) [y](/post/1) [z](//cdn.com/x) `src=\"/uploads/`"})
	if _, h := statusOf(t, noRedirectClient(), srv.URL+"/post/1"); h.Get("Cache-Control") != "no-cache" || h.Get("Vary") != "Cookie" {
		t.Errorf("访客页面: %v", h)
	}
	cl, _ := login(t, srv.URL, sent, false, "test")
	for _, u := range []string{"/", "/post/1", "/admin"} {
		if _, h := statusOf(t, cl, srv.URL+u); h.Get("Cache-Control") != "private, no-store" {
			t.Errorf("登录后 %s 不应缓存: %q", u, h.Get("Cache-Control"))
		}
	}
	_, feed := getPage(t, cl, srv.URL+"/feed.xml")
	for _, want := range []string{`src=&#34;` + srv.URL + `/uploads/a.png&#34;`, `href=&#34;` + srv.URL + `/post/1&#34;`} {
		if !strings.Contains(feed, want) {
			t.Errorf("RSS 缺少 %s\n%s", want, feed)
		}
	}
	if strings.Contains(feed, srv.URL+"//cdn") {
		t.Error("外站地址不该改")
	}
}

func TestSendCodeSameForEveryone(t *testing.T) {
	app, srv, _, _ := newTestApp(t)
	jobs := 0
	app.background = func(f func()) { jobs++; f() }
	app.sendMail = func(*Config, string, string, string) error { return errors.New("SMTP 连不上") }
	get := func(email string) (int, string) {
		r, err := http.PostForm(srv.URL+"/login/code", map[string][]string{"email": {email}})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, strings.ReplaceAll(string(b), email, "")
	}
	c1, b1 := get("admin@example.com")
	c2, b2 := get("other@example.com")
	if c1 != 200 || c1 != c2 || b1 != b2 {
		t.Fatalf("两种邮箱的结果应该一样：%d %d", c1, c2)
	}
	if jobs != 1 {
		t.Fatalf("应该在后台发一次信，实际 %d", jobs)
	}
}

func TestBackupBeforeUpgrade(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.SavePost(Post{Title: "旧文章", Content: "x"})
	db := filepath.Join(dir, "blog.db")
	if fi, _ := os.Stat(db); fi.Mode().Perm() != 0o600 {
		t.Errorf("数据库权限 %v", fi.Mode())
	}
	if l, _ := listBackups(dir); len(l) != 0 {
		t.Fatal("新建的数据库不需要备份")
	}
	// 退回到上一个版本
	if _, err := s.db.Exec(`DROP TABLE revisions; PRAGMA user_version = 9`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	os.Chmod(db, 0o644)
	if s, err = OpenStore(dir); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l, _ := listBackups(dir)
	if len(l) != 1 || l[0].KindText() != "升级前自动保存" || l[0].ContentText() != "仅数据库" {
		t.Fatalf("应有一份升级前的备份: %+v", l)
	}
	p, err := backupPath(dir, l[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{p, db} {
		if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s 权限 %v", f, fi.Mode())
		}
	}
	if res, err := restoreBackup(s, p, dir, filepath.Join(dir, "uploads")); err != nil || res.Posts != 1 {
		t.Fatalf("升级前的备份应能恢复: %+v %v", res, err)
	}
}

func TestTrimLogAndTempFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "goblog.log")
	f, _ := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	defer f.Close()
	for i := 0; i < 200; i++ {
		f.WriteString("第一行日志 0123456789\n")
	}
	f.WriteString("最后一行\n")
	if err := trimLog(p, 1000, 300); err != nil {
		t.Fatal(err)
	}
	f.WriteString("清理后继续写\n")
	b, _ := os.ReadFile(p)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(b) > 600 || !strings.HasPrefix(lines[0], "（日志超过") || !strings.HasPrefix(lines[1], "第一行") ||
		lines[len(lines)-2] != "最后一行" || lines[len(lines)-1] != "清理后继续写" {
		t.Fatalf("清理结果不对:\n%s", b)
	}

	old := time.Now().Add(-48 * time.Hour)
	mk := func(rel string, t time.Time) string {
		q := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(q), 0o755)
		os.WriteFile(q, []byte("x"), 0o644)
		os.Chtimes(q, t, t)
		return q
	}
	stale := []string{mk(".backup-1.db", old), mk(".upload-restore-1", old), mk("backups/.tmp-backup-1", old), mk("uploads/2026/01/.uploading-a", old)}
	keep := []string{mk(".backup-2.db", time.Now()), mk("uploads/2026/01/a.png", old), mk("backups/goblog-db-20260101-000000.tar.gz", old)}
	cleanTempFiles(dir, time.Now().Add(-24*time.Hour))
	for _, q := range stale {
		if _, err := os.Stat(q); err == nil {
			t.Errorf("%s 应该清理掉", q)
		}
	}
	for _, q := range keep {
		if _, err := os.Stat(q); err != nil {
			t.Errorf("%s 不该动", q)
		}
	}
}
