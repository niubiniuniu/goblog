package main

import (
	"html"
	"strconv"
	"strings"
	"testing"
)

// 编辑页：可视化区域预先放好排版后的正文，源码框里保留原始 Markdown，两者都在页面上（不开 JS 也能写）
func TestEditorPage(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	md := "## 安装\n\n```bash\nchmod +x nebula\n```\n\n- [x] 完成 <script>alert(1)</script>\n"
	p, err := app.store.SavePost(Post{Title: "编辑器", Content: md})
	if err != nil {
		t.Fatal(err)
	}
	code, page := getPage(t, c, srv.URL+"/admin/edit/"+strconv.Itoa(p.ID))
	if code != 200 {
		t.Fatalf("编辑页: %d", code)
	}
	for _, want := range []string{
		`id="wysiwyg"`, `contenteditable="true"`, `<h2 id="安装">安装</h2>`,
		`<pre><code class="language-bash">chmod +x nebula</code></pre>`,
		`<li class="task"><input type="checkbox" disabled checked>`,
		`data-cmd="codeblock"`, `id="edLang"`, `/static/editor.js?v=`,
		`name="private"`, `name="draft"`, `name="comments_on"`, `id="pickFiles"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("编辑页缺少 %q", want)
		}
	}
	// 源码框里是原样的 Markdown（转义后）
	ta := page[strings.Index(page, `id="content"`):]
	ta = ta[strings.Index(ta, ">")+1 : strings.Index(ta, "</textarea>")]
	if got := html.UnescapeString(ta); got != md {
		t.Errorf("textarea 里不是原始 Markdown: %q", got)
	}
	// 正文里的 <script> 只能是转义后的文字
	if strings.Contains(page, "<script>alert(1)") {
		t.Error("正文里的脚本没有转义")
	}
	// 编辑器脚本是静态文件，没有内联脚本
	code, js := getPage(t, c, srv.URL+"/static/editor.js")
	if code != 200 || !strings.Contains(js, "goblogEditor") {
		t.Fatalf("editor.js: %d", code)
	}
}
