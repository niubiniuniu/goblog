package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const samplePDFMarkdown = `十月底去爬了一趟山，整理了照片和行程资料。这是一段**加粗**、*斜体*、~~删除线~~和` + "`行内代码`" + `混排的文字，English words mixed in 中文段落里，看看断行是否自然。一个很长的网址：https://example.com/a/very/long/path/that/should/be/broken/somewhere/in/the/middle/of/the/line?query=1&x=2

## 行程

1. 早上六点出发
2. 九点到达山脚，买票进山
   - 嵌套列表第一项
   - 嵌套列表第二项，内容稍微长一点，长到需要换行才能放下，看看缩进对不对
3. 下午三点下山

- [x] 带上水和干粮
- [ ] 记得防晒

> 山不说话，但你一直在那里。
>
> 第二段引用。

### 代码

` + "```go\npackage main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"你好，世界\") // 中文注释\n\tfor i := 0; i < 3; i++ { fmt.Println(i, \"a very long line of code that will definitely need to wrap because it is longer than the page width\") }\n}\n```" + `

| 项目 | 说明 | 费用 |
| :--- | :---: | ---: |
| 门票 | 含往返索道 | 120 元 |
| 午饭 | 山顶的面馆，味道一般但是分量很足 | 35 元 |
| 交通 | 自驾 | 80 元 |

![山景](/uploads/test/m.png)

[行程表.pdf](/uploads/test/plan.pdf)

[外部链接](https://example.org) 和 [站内链接](/post/hello)。

---

最后一段。`

func makeTestPNG(t *testing.T, path string) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 320, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 320; x++ {
			img.Set(x, y, color.NRGBA{uint8(80 + y/2), uint8(120 + x/4), 220, 255})
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestBuildExportPDF(t *testing.T) {
	dir := t.TempDir()
	makeTestPNG(t, filepath.Join(dir, "test", "m.png"))
	html := RenderMarkdown(samplePDFMarkdown)
	var posts []ExportPost
	for i := 0; i < 3; i++ {
		p := Post{ID: i + 1, Title: "秋天的山行记录 " + strings.Repeat("长标题", i*6), Content: samplePDFMarkdown, HTML: html,
			CreatedAt: time.Date(2026, 10, 20+i, 8, 0, 0, 0, time.Local), Tags: []string{"爬山", "随笔"}, CategoryName: "生活", Draft: i == 2}
		posts = append(posts, ExportPost{PostView: view(p), Num: i + 1})
	}
	d := &ExportData{Site: Settings{Title: "上善若水", Author: "林间", BaseURL: "https://blog.example.com"},
		Posts: posts, Cover: true, TOC: true, DocTitle: "上善若水-文章合集", Exported: time.Now(),
		FirstDate: posts[0].CreatedAt, LastDate: posts[2].CreatedAt, Words: 1234}
	data, err := buildExportPDF(d, "https://blog.example.com", dir)
	if err != nil {
		t.Fatal(err)
	}
	if out := os.Getenv("GOBLOG_PDF_OUT"); out != "" {
		_ = os.WriteFile(out, data, 0o644)
	}
	if !bytes.HasPrefix(data, []byte("%PDF-1.7")) || !bytes.HasSuffix(data, []byte("%%EOF\n")) {
		t.Fatal("不是完整的 PDF")
	}
	pages := pdfPageCount(data)
	if pages < 6 {
		t.Fatalf("页数太少: %d", pages)
	}
	for _, want := range []string{"/ToUnicode", "/FontFile2", "/Outlines", "/Subtype /Image", "https://blog.example.com/uploads/test/plan.pdf", "https://blog.example.com/post/hello", "https://example.org"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("PDF 里缺少 %q", want)
		}
	}
	// 字体做了子集化：整个文件应该远小于内置字体
	if len(data) > 600<<10 {
		t.Errorf("PDF 太大: %d 字节", len(data))
	}

	// 单篇、无封面无目录
	d.Posts, d.Cover, d.TOC, d.Single = posts[:1], false, false, true
	data, err = buildExportPDF(d, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("/Outlines")) == false || pdfPageCount(data) < 1 {
		t.Error("单篇导出不对")
	}
}

func TestParseHTMLForPDF(t *testing.T) {
	root := parseHTML(`<p>a &amp; b<br>c</p><a class="file-link" href="/x.zip" download><svg><path d="M0"/></svg><span class="file-link-name">x.zip</span></a><img src="/a.png" alt="图"><p>未闭合`)
	if len(root.kids) != 4 {
		t.Fatalf("节点数 = %d", len(root.kids))
	}
	if got := root.kids[0].textContent(); got != "a & bc" {
		t.Errorf("文本 = %q", got)
	}
	if root.kids[1].textContent() != "x.zip" {
		t.Errorf("svg 没有跳过: %q", root.kids[1].textContent())
	}
	if root.kids[2].attr["alt"] != "图" {
		t.Error("属性解析错误")
	}
}

func TestLineBreaking(t *testing.T) {
	reg, bold, mono, err := loadPDFFonts()
	if err != nil {
		t.Fatal(err)
	}
	d := newPDFDoc()
	fs := &pdfFonts{d.addFont(reg), d.addFont(bold), d.addFont(mono)}
	st := &pstyle{size: 10}
	var rs []rch
	for _, r := range "这是一个测试，看看标点“不会”出现在行首。Hello world 混排。" {
		rs = append(rs, rch{r, st})
	}
	lines := breakLines(fs.makeUnits(rs, false), 60, 1.5, 10)
	if len(lines) < 3 {
		t.Fatalf("应该断成多行: %v", lines)
	}
	for _, l := range lines {
		if l.w > 60.01 {
			t.Errorf("行太宽: %v", l)
		}
		if len(l.items) > 0 {
			first, _ := utf8DecodeFirst(l.items[0].text)
			if noStart(first) {
				t.Errorf("标点出现在行首: %v", l)
			}
		}
	}
	// 中文之间的换行不产生空格，英文单词之间保留
	rs = rs[:0]
	for _, r := range "中文\n中文 abc\ndef" {
		rs = append(rs, rch{r, st})
	}
	var b strings.Builder
	for _, l := range breakLines(fs.makeUnits(rs, false), 1000, 1.5, 10) {
		for _, it := range l.items {
			b.WriteString(it.text)
		}
	}
	if b.String() != "中文中文 abc def" {
		t.Errorf("空白处理 = %q", b.String())
	}
}

func utf8DecodeFirst(s string) (rune, int) {
	for _, r := range s {
		return r, 1
	}
	return 0, 0
}
