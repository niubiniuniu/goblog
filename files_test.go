package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFileKindsAndIcons(t *testing.T) {
	cases := map[string]string{"report.PDF": "pdf", "a.docx": "doc", "b.xlsx": "sheet", "c.pptx": "slide", "d.tar.gz": "archive",
		"e.mp4": "video", "f.flac": "audio", "g.go": "code", "h.md": "text", "i.epub": "book", "j.apk": "app",
		"k.iso": "disk", "l.woff2": "font", "m.torrent": "torrent", "n.png": "image", "o.xyz": "other", "noext": "other"}
	for name, want := range cases {
		if got := fileKind(fileExt(name)); got != want {
			t.Errorf("%s: kind=%s want %s", name, got, want)
		}
		svg := fileIconSVG(fileExt(name))
		if !strings.HasPrefix(svg, "<svg") || !strings.Contains(svg, `data-k="`+want+`"`) {
			t.Errorf("%s: 图标不对: %s", name, svg)
		}
	}
	if fileExt("x.<script>") != "" || fileExt("a.verylongextension") != "" {
		t.Error("奇怪的后缀应忽略")
	}
	if got := cleanFileName(`C:\Users\me\..\报告 "终稿".pdf`); got != "报告 终稿.pdf" {
		t.Errorf("cleanFileName = %q", got)
	}
	long := strings.Repeat("长", 200) + ".docx"
	if got := cleanFileName(long); len([]rune(got)) != 120 || !strings.HasSuffix(got, ".docx") {
		t.Errorf("超长文件名应截断并保留后缀: %d %q", len([]rune(got)), got[len(got)-10:])
	}
	if humanSize(512) != "512 B" || humanSize(1536) != "1.5 KB" || humanSize(5<<20) != "5.0 MB" {
		t.Errorf("humanSize: %s %s %s", humanSize(512), humanSize(1536), humanSize(5<<20))
	}
	h := RenderMarkdown("下载：[年度报告.pdf](/uploads/2026/11/ab.pdf) 和 ![图](/uploads/2026/11/x.png) 以及 [外链](https://x.com/a.pdf)")
	if !strings.Contains(h, `class="file-link"`) || !strings.Contains(h, `data-k="pdf"`) || !strings.Contains(h, "年度报告.pdf") {
		t.Errorf("附件链接应显示成文件卡片:\n%s", h)
	}
	if strings.Count(h, "file-link\"") != 1 {
		t.Errorf("图片和外部链接不应变成文件卡片:\n%s", h)
	}
}

func uploadFiles(t *testing.T, c *http.Client, srvURL, csrf string, files map[string][]byte) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for name, data := range files {
		fw, _ := mw.CreateFormFile("file", name)
		fw.Write(data)
	}
	mw.Close()
	req, _ := http.NewRequest("POST", srvURL+"/admin/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestUploadAnyFileAndDownload(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, body := getPage(t, c, srv.URL+"/admin/files")
	csrf := csrfRe.FindStringSubmatch(body)[1]

	st, res := uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"年度报告.pdf": []byte("%PDF-1.4 fake pdf")})
	if st != 200 || res["isImage"] != false || !strings.HasSuffix(res["url"].(string), ".pdf") || res["name"] != "年度报告.pdf" {
		t.Fatalf("上传 PDF: %d %v", st, res)
	}
	pdfURL := res["url"].(string)
	st, res = uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"evil.html": []byte("<script>alert(1)</script>"), "notes": []byte("hello")})
	files, _ := res["files"].([]any)
	if st != 200 || len(files) != 2 {
		t.Fatalf("一次上传多个文件: %d %v", st, res)
	}

	list, _ := app.store.Attachments()
	if len(list) != 3 {
		t.Fatalf("附件数 = %d", len(list))
	}
	var htmlAtt, noExt Attachment
	for _, a := range list {
		switch a.Name {
		case "evil.html":
			htmlAtt = a
		case "notes":
			noExt = a
		}
	}
	if !strings.HasSuffix(noExt.Path, ".txt") {
		t.Errorf("没有后缀的文本文件应识别为 txt: %s", noExt.Path)
	}

	// 下载：HTML 必须作为下载 + 沙箱，不能在本站执行
	resp, _ := c.Get(srv.URL + htmlAtt.URL())
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "evil.html") {
		t.Errorf("HTML 应作为下载: %q", cd)
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("附件应加沙箱 CSP 和 nosniff")
	}
	resp, _ = c.Get(srv.URL + pdfURL)
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "inline") || !strings.Contains(cd, "%E5%B9%B4%E5%BA%A6") {
		t.Errorf("PDF 应在浏览器打开，并带上中文原文件名: %q", cd)
	}
	// 断点续传（视频拖动进度条需要）
	req, _ := http.NewRequest("GET", srv.URL+pdfURL, nil)
	req.Header.Set("Range", "bytes=0-3")
	resp, _ = c.Do(req)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || string(b) != "%PDF" {
		t.Errorf("Range 请求: %d %q", resp.StatusCode, b)
	}
	for _, bad := range []string{"/uploads/", "/uploads/2026/", "/uploads/../blog.db", "/uploads/avatar/../../blog.db"} {
		// 路径里的 .. 会被路由先规范化并跳转走（301），不会进入 uploads 目录以外
		resp, _ := c.Get(srv.URL + bad)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == 200 || bytes.Contains(b, []byte("SQLite format")) {
			t.Errorf("%s 不应返回文件内容，got %d", bad, resp.StatusCode)
		}
	}

	// 文章引用后，引用数为 1
	app.store.SavePost(Post{Title: "带附件", Content: "[下载](" + pdfURL + ")"})
	a, _ := app.store.AttachmentByPath(pdfURL)
	if a.Refs != 1 {
		t.Errorf("引用数 = %d", a.Refs)
	}
	if _, body := getPage(t, c, srv.URL+"/admin/files"); !strings.Contains(body, "1 篇文章在用") || !strings.Contains(body, `data-k="pdf"`) {
		t.Error("附件页应显示引用数和文件图标")
	}

	// 网页删除
	if st, _ := post(t, c, srv.URL+"/admin/files/"+strconv.Itoa(htmlAtt.ID)+"/delete", map[string][]string{"csrf": {csrf}}); st != 303 {
		t.Errorf("删除附件: %d", st)
	}
	if _, err := os.Stat(filepath.Join(app.uploadDir, htmlAtt.Path)); !os.IsNotExist(err) {
		t.Error("文件应从磁盘删除")
	}

	// 超过大小限制：返回 413，且不在磁盘留下半截文件
	nc := *app.cfg()
	nc.MaxUploadMB = 1
	app.SetConfig(&nc)
	before, _ := app.store.Attachments()
	st, res = uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"big.zip": bytes.Repeat([]byte("x"), 3<<20)})
	if st != 413 || !strings.Contains(res["error"].(string), "1 MB") {
		t.Errorf("超大文件应拒绝: %d %v", st, res)
	}
	after, _ := app.store.Attachments()
	if len(after) != len(before) {
		t.Error("超大文件不应被登记")
	}
	var leftovers int
	filepath.WalkDir(app.uploadDir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".zip") {
			leftovers++
		}
		return nil
	})
	if leftovers != 0 {
		t.Error("超大文件的半截数据应删除")
	}
}

// readEvent 从 SSE 连接里读出下一个 files 事件。
func readEvent(t *testing.T, r *bufio.Reader, timeout time.Duration) fileEvent {
	t.Helper()
	done := make(chan fileEvent, 1)
	go func() {
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				close(done)
				return
			}
			if strings.HasPrefix(line, "data: ") {
				var ev fileEvent
				json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev)
				done <- ev
				return
			}
		}
	}()
	select {
	case ev, ok := <-done:
		if !ok {
			t.Fatal("推送连接断开了")
		}
		return ev
	case <-time.After(timeout):
		t.Fatalf("%v 内没有收到推送", timeout)
	}
	return fileEvent{}
}

func TestFilesLiveUpdateAndCLI(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, body := getPage(t, c, srv.URL+"/admin/files")
	csrf := csrfRe.FindStringSubmatch(body)[1]
	uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"a.txt": []byte("aaa")})
	uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"b.zip": []byte("PK\x03\x04bbb")})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/admin/files/events", nil)
	resp, err := c.Do(req)
	if err != nil || resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("推送接口: %v %v", err, resp)
	}
	defer resp.Body.Close()
	rd := bufio.NewReader(resp.Body)
	first := readEvent(t, rd, 3*time.Second)

	// 用命令行（另一个 Store 连接，模拟另一个进程）删除附件
	cfg := *app.cfg()
	cfg.PidFile = filepath.Join(t.TempDir(), "none.pid") // 没有运行中的进程，只能靠轮询发现变化
	list, _ := app.store.Attachments()
	var zipID int
	for _, a := range list {
		if a.Name == "b.zip" {
			zipID = a.ID
		}
	}
	if err := cmdFiles(&cfg, []string{"delete", strconv.Itoa(zipID), "-y"}); err != nil {
		t.Fatal(err)
	}
	ev := readEvent(t, rd, 4*time.Second)                   // 轮询间隔 2 秒
	for i := 0; i < 3 && ev.Version == first.Version; i++ { // 前面上传的通知可能晚到一步
		ev = readEvent(t, rd, 4*time.Second)
	}
	if ev.Version <= first.Version || ev.Source != "cli" || !strings.Contains(ev.Message, "b.zip") {
		t.Errorf("命令行删除后应推送: %+v", ev)
	}
	if _, err := app.store.AttachmentByID(zipID); err != ErrAttachmentNotFound {
		t.Error("命令行应删掉附件记录")
	}
	// 收到 SIGUSR1 等效的 notify 时立即推送
	app.store.BumpFiles("cli", "测试立即通知")
	start := time.Now()
	app.files.notify()
	if ev := readEvent(t, rd, time.Second); ev.Message != "测试立即通知" || time.Since(start) > 500*time.Millisecond {
		t.Errorf("notify 应立即推送: %+v %v", ev, time.Since(start))
	}

	// prune：删除没有被引用的附件
	app.store.SavePost(Post{Title: "引用 a", Content: "[a](" + list[len(list)-1].URL() + ")"})
	if err := cmdFiles(&cfg, []string{"prune", "-y"}); err != nil {
		t.Fatal(err)
	}
	if left, _ := app.store.Attachments(); len(left) != 1 || left[0].Name != "a.txt" {
		t.Errorf("prune 后应只剩被引用的 a.txt: %+v", left)
	}
	// 手动放进 uploads 的文件会被登记；手动删掉的文件记录会被清理
	os.MkdirAll(filepath.Join(app.uploadDir, "manual"), 0o755)
	os.WriteFile(filepath.Join(app.uploadDir, "manual", "x.mp3"), []byte("ID3"), 0o644)
	os.Remove(filepath.Join(app.uploadDir, filepath.FromSlash(list[len(list)-1].Path)))
	if err := cmdFiles(&cfg, []string{"sync"}); err != nil {
		t.Fatal(err)
	}
	left, _ := app.store.Attachments()
	if len(left) != 1 || left[0].Path != "manual/x.mp3" || left[0].Kind() != "audio" {
		t.Errorf("sync 结果不对: %+v", left)
	}
	if err := cmdFiles(&cfg, []string{"delete", "/uploads/nope.txt", "-y"}); err == nil {
		t.Error("删除不存在的附件应报错")
	}
}
