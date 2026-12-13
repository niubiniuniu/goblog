package main

import (
	"strings"
	"testing"
)

func TestMarkdown(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string
		notWant  []string
	}{
		{"heading", "# 你好 世界", []string{`<h1 id="你好-世界">你好 世界</h1>`}, nil},
		{"emphasis", "中文**粗体**和*斜体*以及~~删除~~", []string{"<strong>粗体</strong>", "<em>斜体</em>", "<del>删除</del>"}, nil},
		{"snake_case", "my_var_name 不是斜体", []string{"my_var_name"}, []string{"<em>"}},
		{"code", "用 `a < b` 比较", []string{"<code>a &lt; b</code>"}, nil},
		{"fence", "```go\nfmt.Println(\"<hi>\")\n```", []string{`<pre><code class="language-go">fmt.Println(&#34;&lt;hi&gt;&#34;)</code></pre>`}, nil},
		{"link", "[谷歌](https://google.com \"标题\")", []string{`<a href="https://google.com" title="标题" target="_blank"`, ">谷歌</a>"}, nil},
		{"image", "![图](/uploads/a.png)", []string{`<img src="/uploads/a.png" alt="图" loading="lazy">`}, nil},
		{"autolink", "访问 https://example.com/a?b=1。", []string{`<a href="https://example.com/a?b=1"`}, nil},
		{"xss-html", "<script>alert(1)</script>", []string{"&lt;script&gt;"}, []string{"<script>"}},
		{"xss-js-link", "[点我](javascript:alert(1))", []string{`href="#"`}, []string{"javascript:"}},
		{"xss-attr", `![x" onerror="alert(1)](a.png)`, []string{"&#34;"}, []string{`" onerror="`}},
		{"ul", "- 一\n- 二\n  - 嵌套", []string{"<ul>", "<li>一</li>", "<li>二\n<ul>\n<li>嵌套</li>"}, nil},
		{"ol", "3. 三\n4. 四", []string{`<ol start="3">`, "<li>三</li>"}, nil},
		{"task", "- [x] 完成\n- [ ] 未完成", []string{"checked", `<li class="task">`}, nil},
		{"quote", "> 引用\n> 第二行", []string{"<blockquote>", "引用<br>\n第二行"}, nil},
		{"table", "| a | b |\n|:-:|--:|\n| 1 | 2 |", []string{"<table>", `<th class="align-center">a</th>`, `<td class="align-right">2</td>`}, nil},
		{"hr", "上\n\n---\n\n下", []string{"<hr>"}, nil},
		{"setext", "标题\n===", []string{"<h1"}, nil},
		{"linebreak", "第一行\n第二行", []string{"第一行<br>\n第二行"}, nil},
	}
	for _, c := range cases {
		got := RenderMarkdown(c.in)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: 期望包含 %q\n实际输出:\n%s", c.name, w, got)
			}
		}
		for _, w := range c.notWant {
			if strings.Contains(got, w) {
				t.Errorf("%s: 不应包含 %q\n实际输出:\n%s", c.name, w, got)
			}
		}
	}
}

func TestSummaryAndWords(t *testing.T) {
	h := RenderMarkdown("只是发现**一天里最安静的时候**，脑子也[最清楚](https://x.com)。\n\n第二段 Go 语言")
	if got := plainSummary(h, 100); got != "只是发现一天里最安静的时候，脑子也最清楚。 第二段 Go 语言" {
		t.Errorf("摘要 = %q", got)
	}
	if n := countWords("你好，世界 hello world 2026"); n != 7 {
		t.Errorf("字数 = %d", n)
	}
}

func TestSlugAndTags(t *testing.T) {
	if got := slugify("Hello, 世界! Go 1.24"); got != "hello-世界-go-1-24" {
		t.Errorf("slugify = %q", got)
	}
	tags := parseTags("Go，随笔, go ,  , a/b、Go")
	if strings.Join(tags, "|") != "Go|随笔|go|ab" {
		t.Errorf("parseTags = %v", tags)
	}
}

func TestListBulletChangeStartsNewList(t *testing.T) {
	got := RenderMarkdown("- a\n- b\n\n* [ ] c\n* d\n\n1. x\n\n1) y\n")
	if n := strings.Count(got, "<ul>"); n != 2 {
		t.Fatalf("want 2 <ul>, got %d:\n%s", n, got)
	}
	if n := strings.Count(got, "<ol>"); n != 2 {
		t.Fatalf("want 2 <ol>, got %d:\n%s", n, got)
	}
	if strings.Contains(got, "<p>") {
		t.Fatalf("lists should stay tight:\n%s", got)
	}
	// 同一种符号中间空一行仍然是同一个（宽松）列表
	if got := RenderMarkdown("- a\n\n- b\n"); strings.Count(got, "<ul>") != 1 {
		t.Fatalf("same bullet should continue the list:\n%s", got)
	}
}

func TestTablePipeEscapeInCode(t *testing.T) {
	got := RenderMarkdown("| a | b |\n| --- | --- |\n| `x \\| y` | c\\|d |\n")
	if !strings.Contains(got, "<code>x | y</code>") || !strings.Contains(got, "<td>c|d</td>") {
		t.Fatalf("got:\n%s", got)
	}
}
