package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFilesJSONForPicker(t *testing.T) {
	_, srv, sent, _ := newTestApp(t)

	// 未登录：跳转登录页，不泄露附件列表
	code, body := getPage(t, noRedirectClient(), srv.URL+"/admin/files.json")
	if code != http.StatusSeeOther || strings.Contains(body, `"files"`) {
		t.Fatalf("未登录应跳转: %d %q", code, body)
	}

	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/files")
	csrf := csrfRe.FindStringSubmatch(page)[1]
	uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"报告.pdf": []byte("%PDF-1.4 test")})
	uploadFiles(t, c, srv.URL, csrf, map[string][]byte{"pic.png": pngBytes()})

	resp, err := c.Get(srv.URL + "/admin/files.json")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q", ct)
	}
	var out struct {
		Files []struct {
			ID      int    `json:"id"`
			URL     string `json:"url"`
			Name    string `json:"name"`
			IsImage bool   `json:"isImage"`
			Group   string `json:"group"`
			Icon    string `json:"icon"`
			Size    string `json:"size"`
		} `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Files) != 2 {
		t.Fatalf("附件数 = %d", len(out.Files))
	}
	got := map[string]bool{}
	for _, f := range out.Files {
		if !strings.HasPrefix(f.URL, "/uploads/") || f.ID == 0 || f.Size == "" || !strings.Contains(f.Icon, "<svg") {
			t.Fatalf("字段不完整: %+v", f)
		}
		switch f.Name {
		case "报告.pdf":
			got["pdf"] = !f.IsImage && f.Group == "doc"
		case "pic.png":
			got["png"] = f.IsImage && f.Group == "image"
		}
	}
	if !got["pdf"] || !got["png"] {
		t.Fatalf("类型判断不对: %v %+v", got, out.Files)
	}

	// 编辑器里有“从附件库插入”按钮
	if _, ed := getPage(t, c, srv.URL+"/admin/new"); !strings.Contains(ed, `id="pickFiles"`) {
		t.Fatal("编辑器缺少附件库按钮")
	}
}

// pngBytes 返回一个 1x1 的 PNG。
func pngBytes() []byte {
	return []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\xff\xff?\x00\x05\xfe\x02\xfe\xa7\x35\x81\x84\x00\x00\x00\x00IEND\xaeB`\x82")
}

func TestExportPDFPage(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	base := time.Date(2026, 3, 1, 10, 0, 0, 0, time.Local)
	mk := func(title, content string, day int, draft bool) int {
		p, err := app.store.SavePost(Post{Title: title, Content: content, CreatedAt: base.AddDate(0, 0, day), Draft: draft})
		if err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	a := mk("第一篇：春天", "# 你好\n\n正文**加粗** ![图](/uploads/x.png)", 0, false)
	b := mk("第二篇：夏天", "夏天的内容", 10, false)
	d := mk("草稿：秋天", "还没写完", 20, true)
	ids := strconv.Itoa(d) + "," + strconv.Itoa(a) + "," + strconv.Itoa(b)

	// 未登录不能导出（草稿也在里面）
	if code, _ := getPage(t, noRedirectClient(), srv.URL+"/admin/export?ids="+ids); code != http.StatusSeeOther {
		t.Fatalf("未登录应跳转登录: %d", code)
	}

	c, _ := login(t, srv.URL, sent, false, "test")
	code, body := getPage(t, c, srv.URL+"/admin/export?ids="+ids)
	if code != 200 {
		t.Fatalf("导出页 %d: %s", code, body)
	}
	for _, want := range []string{
		`<title>我的博客-文章合集-` + time.Now().Format("2006-01-02") + `</title>`,
		`class="sheet cover"`, `class="sheet toc"`, `href="#p-` + strconv.Itoa(a) + `"`,
		"<strong>加粗</strong>", "草稿", "/static/export.css", "/static/export.js",
		"3 篇", "2026年3月1日 至 2026年3月21日",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("导出页缺少 %q", want)
		}
	}
	if strings.Contains(body, `class="topbar"`) {
		t.Error("导出页不应带站点导航")
	}
	// 默认从早到晚
	if !(strings.Index(body, `id="p-`+strconv.Itoa(a)+`"`) < strings.Index(body, `id="p-`+strconv.Itoa(b)+`"`) &&
		strings.Index(body, `id="p-`+strconv.Itoa(b)+`"`) < strings.Index(body, `id="p-`+strconv.Itoa(d)+`"`)) {
		t.Error("默认顺序应为从早到晚")
	}

	// 从新到旧、关掉封面和目录（复选框会同时提交隐藏的 0 和勾选的 1）
	_, body = getPage(t, c, srv.URL+"/admin/export?ids="+ids+"&order=new&cover=0&toc=0")
	if strings.Contains(body, `class="sheet cover"`) || strings.Contains(body, `class="sheet toc"`) {
		t.Error("关闭封面/目录无效")
	}
	if strings.Index(body, `id="p-`+strconv.Itoa(d)+`"`) > strings.Index(body, `id="p-`+strconv.Itoa(a)+`"`) {
		t.Error("从新到旧排序不对")
	}
	_, body = getPage(t, c, srv.URL+"/admin/export?ids="+ids+"&cover=0&cover=1&toc=0&toc=1")
	if !strings.Contains(body, `class="sheet cover"`) || !strings.Contains(body, `class="sheet toc"`) {
		t.Error("勾选封面/目录无效")
	}

	// 表单多选写法 ?id=1&id=2，单篇默认无封面无目录，文件名用标题
	_, body = getPage(t, c, srv.URL+"/admin/export?id="+strconv.Itoa(b))
	if !strings.Contains(body, "<title>第二篇：夏天</title>") || strings.Contains(body, `class="sheet cover"`) || strings.Contains(body, `class="sheet toc"`) {
		t.Errorf("单篇导出不对: %s", body[:300])
	}

	// 已删除的文章：提示但不报错
	_ = app.store.DeletePost(b)
	_, body = getPage(t, c, srv.URL+"/admin/export?ids="+ids)
	if !strings.Contains(body, "有 1 篇已被删除") {
		t.Error("应提示已删除的文章")
	}

	// 错误输入
	for _, q := range []string{"", "ids=abc", "ids=-1", "ids=" + strconv.Itoa(b)} {
		code, _ := getPage(t, c, srv.URL+"/admin/export?"+q)
		if code != 400 && code != 404 {
			t.Errorf("%q 应返回 400/404，实际 %d", q, code)
		}
	}
	many := make([]string, maxExportPosts+1)
	for i := range many {
		many[i] = strconv.Itoa(i + 1)
	}
	if code, _ := getPage(t, c, srv.URL+"/admin/export?ids="+strings.Join(many, ",")); code != 400 {
		t.Errorf("超过上限应返回 400，实际 %d", code)
	}

	// 后台列表有勾选框（多选后可以批量导出）
	_, adm := getPage(t, c, srv.URL+"/admin")
	if !strings.Contains(adm, `id="bulkForm"`) || !strings.Contains(adm, `class="p-sel"`) {
		t.Error("后台列表缺少导出勾选")
	}
	// 导出 PDF 只在后台列表勾选后的批量操作条里，其他地方都不放按钮
	if !strings.Contains(adm, `id="exportBtn"`) {
		t.Error("批量操作条缺少导出 PDF")
	}
	_, ed := getPage(t, c, srv.URL+"/admin/edit/"+strconv.Itoa(a))
	p, _ := app.store.PostByID(a)
	_, art := getPage(t, c, srv.URL+postURL(p))
	for name, page := range map[string]string{"编辑页": ed, "后台列表": adm, "文章页": art} {
		if strings.Contains(page, "/admin/export.pdf?ids=") {
			t.Errorf("%s不应有单篇导出按钮", name)
		}
	}

	// 直接下载 PDF
	resp, err := c.Get(srv.URL + "/admin/export.pdf?ids=" + strconv.Itoa(a) + "," + strconv.Itoa(d))
	if err != nil {
		t.Fatal(err)
	}
	pdf, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("PDF 下载失败: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "filename*=UTF-8''"+url.PathEscape("我的博客-文章合集-"+time.Now().Format("2006-01-02")+".pdf")) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if code, _ := getPage(t, noRedirectClient(), srv.URL+"/admin/export.pdf?ids="+strconv.Itoa(a)); code != http.StatusSeeOther {
		t.Errorf("未登录下载 PDF 应跳转登录: %d", code)
	}
	if code, _ := getPage(t, c, srv.URL+"/admin/export.pdf?ids=abc"); code != 400 {
		t.Errorf("参数错误应返回 400: %d", code)
	}
}

func TestExportFileName(t *testing.T) {
	cases := map[string]string{
		"a/b:c?": "a-b-c-",
		"  标题  ": "标题",
		"":       "文章",
	}
	for in, want := range cases {
		if got := exportFileName(in); got != want {
			t.Errorf("exportFileName(%q) = %q, want %q", in, got, want)
		}
	}
}
