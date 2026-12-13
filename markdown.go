package main

// 一个小巧、安全的 Markdown 渲染器（不依赖第三方库）。
// 支持：标题、段落、换行、粗体、斜体、删除线、行内代码、代码块、
// 引用、有序/无序/任务列表（可嵌套）、表格、分割线、链接、图片、自动链接。
// 所有原始 HTML 都会被转义，链接只允许 http/https/mailto 和相对地址，防止 XSS。

import (
	"fmt"
	"html"
	"strconv"
	"strings"
)

type mdRenderer struct {
	ids map[string]int
}

// RenderMarkdown 把 Markdown 文本渲染成 HTML。
func RenderMarkdown(src string) string {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	lines := strings.Split(src, "\n")
	for i, l := range lines {
		lines[i] = expandLeadingTabs(l)
	}
	r := &mdRenderer{ids: map[string]int{}}
	var b strings.Builder
	r.blocks(&b, lines)
	return b.String()
}

// ---------- 工具函数 ----------

func expandLeadingTabs(l string) string {
	if !strings.Contains(l, "\t") {
		return l
	}
	var b strings.Builder
	i := 0
	for i < len(l) && (l[i] == ' ' || l[i] == '\t') {
		if l[i] == '\t' {
			b.WriteString("    ")
		} else {
			b.WriteByte(' ')
		}
		i++
	}
	return b.String() + l[i:]
}

func indentOf(l string) int {
	n := 0
	for n < len(l) && l[n] == ' ' {
		n++
	}
	return n
}

func isBlank(l string) bool { return strings.TrimSpace(l) == "" }

func sliceFrom(l string, n int) string {
	if n >= len(l) {
		return ""
	}
	if ind := indentOf(l); ind < n {
		n = ind
	}
	return l[n:]
}

func writeEsc(b *strings.Builder, s string) { b.WriteString(html.EscapeString(s)) }

func writeEscByte(b *strings.Builder, c byte) {
	switch c {
	case '<':
		b.WriteString("&lt;")
	case '>':
		b.WriteString("&gt;")
	case '&':
		b.WriteString("&amp;")
	case '"':
		b.WriteString("&#34;")
	case '\'':
		b.WriteString("&#39;")
	default:
		b.WriteByte(c)
	}
}

func isASCIIPunct(c byte) bool {
	return strings.IndexByte("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", c) >= 0
}

func isWordByte(c byte) bool {
	return c >= 0x80 || c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// safeURL 只放行 http、https、mailto 和相对地址。
func safeURL(u string) string {
	u = strings.TrimSpace(u)
	lower := strings.ToLower(u)
	if i := strings.IndexAny(lower, ":/?#"); i >= 0 && lower[i] == ':' {
		switch lower[:i] {
		case "http", "https", "mailto":
		default:
			return "#"
		}
	}
	return u
}

func isExternal(u string) bool {
	l := strings.ToLower(u)
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
}

// ---------- 块级元素 ----------

func fenceOf(t string) string {
	for _, c := range []byte{'`', '~'} {
		n := 0
		for n < len(t) && t[n] == c {
			n++
		}
		if n >= 3 {
			return t[:n]
		}
	}
	return ""
}

func headingOf(t string) (int, string) {
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || (n < len(t) && t[n] != ' ') {
		return 0, ""
	}
	text := strings.TrimSpace(t[n:])
	if trimmed := strings.TrimRight(text, "#"); trimmed == "" || strings.HasSuffix(trimmed, " ") {
		text = strings.TrimSpace(trimmed)
	}
	return n, text
}

func isHR(t string) bool {
	s := strings.ReplaceAll(t, " ", "")
	if len(s) < 3 {
		return false
	}
	c := s[0]
	if c != '-' && c != '*' && c != '_' {
		return false
	}
	return strings.Count(s, string(c)) == len(s)
}

type listMarker struct {
	indent  int
	content int
	ordered bool
	start   int
	bullet  byte // - * + 或者 . )；换一种符号就是另一个列表（与 CommonMark 一致）
}

func parseMarker(l string) (listMarker, bool) {
	ind := indentOf(l)
	rest := l[ind:]
	if rest == "" {
		return listMarker{}, false
	}
	if c := rest[0]; c == '-' || c == '*' || c == '+' {
		if len(rest) == 1 || rest[1] == ' ' {
			return listMarker{indent: ind, content: ind + 2, bullet: c}, true
		}
		return listMarker{}, false
	}
	j := 0
	for j < len(rest) && j < 9 && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	if j > 0 && j < len(rest) && (rest[j] == '.' || rest[j] == ')') && (j+1 == len(rest) || rest[j+1] == ' ') {
		n, _ := strconv.Atoi(rest[:j])
		return listMarker{indent: ind, content: ind + j + 2, ordered: true, start: n, bullet: rest[j]}, true
	}
	return listMarker{}, false
}

func splitRow(t string) []string {
	t = strings.TrimSpace(t)
	t = strings.TrimPrefix(t, "|")
	if strings.HasSuffix(t, "|") && !strings.HasSuffix(t, "\\|") {
		t = t[:len(t)-1]
	}
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(t); i++ {
		if t[i] == '\\' && i+1 < len(t) && t[i+1] == '|' {
			cur.WriteString("\\|")
			i++
			continue
		}
		if t[i] == '|' {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(t[i])
	}
	return append(cells, strings.TrimSpace(cur.String()))
}

func tableAligns(l string) ([]string, bool) {
	t := strings.TrimSpace(l)
	if !strings.Contains(t, "|") || !strings.Contains(t, "-") {
		return nil, false
	}
	var aligns []string
	for _, c := range splitRow(t) {
		if c == "" {
			return nil, false
		}
		left, right := strings.HasPrefix(c, ":"), strings.HasSuffix(c, ":")
		core := strings.Trim(c, ":")
		if core == "" || strings.Trim(core, "-") != "" {
			return nil, false
		}
		switch {
		case left && right:
			aligns = append(aligns, "center")
		case right:
			aligns = append(aligns, "right")
		case left:
			aligns = append(aligns, "left")
		default:
			aligns = append(aligns, "")
		}
	}
	return aligns, true
}

func isTableStart(lines []string, i int) bool {
	if !strings.Contains(lines[i], "|") || i+1 >= len(lines) {
		return false
	}
	_, ok := tableAligns(lines[i+1])
	return ok
}

func isBlockStart(lines []string, i int) bool {
	l := lines[i]
	t := strings.TrimSpace(l)
	if t == "" {
		return false
	}
	if fenceOf(t) != "" || isHR(t) || strings.HasPrefix(t, ">") {
		return true
	}
	if lv, _ := headingOf(t); lv > 0 {
		return true
	}
	if _, ok := parseMarker(l); ok {
		return true
	}
	return isTableStart(lines, i)
}

func (r *mdRenderer) uniqueID(text string) string {
	base := slugify(stripInlineMarks(text))
	if base == "" {
		base = "section"
	}
	n := r.ids[base]
	r.ids[base]++
	if n == 0 {
		return base
	}
	return fmt.Sprintf("%s-%d", base, n)
}

func stripInlineMarks(s string) string {
	return strings.Map(func(c rune) rune {
		if strings.ContainsRune("*_~`[]()!#<>", c) {
			return -1
		}
		return c
	}, s)
}

func (r *mdRenderer) blocks(b *strings.Builder, lines []string) {
	i := 0
	for i < len(lines) {
		line := lines[i]
		t := strings.TrimSpace(line)

		switch {
		case t == "":
			i++

		case fenceOf(t) != "":
			fence := fenceOf(t)
			lang := strings.Fields(strings.TrimSpace(t[len(fence):]) + " ")
			ind := indentOf(line)
			i++
			var code []string
			for i < len(lines) {
				tt := strings.TrimSpace(lines[i])
				if strings.HasPrefix(tt, fence) && strings.Trim(tt, fence[:1]) == "" {
					i++
					break
				}
				code = append(code, sliceFrom(lines[i], ind))
				i++
			}
			b.WriteString("<pre><code")
			if len(lang) > 0 {
				l := strings.Map(func(c rune) rune {
					if c < 128 && (c == '-' || c == '_' || c == '+' || c == '#' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
						return c
					}
					return -1
				}, lang[0])
				if l != "" {
					b.WriteString(` class="language-` + l + `"`)
				}
			}
			b.WriteString(">")
			writeEsc(b, strings.Join(code, "\n"))
			b.WriteString("</code></pre>\n")

		case func() bool { lv, _ := headingOf(t); return lv > 0 }():
			lv, text := headingOf(t)
			fmt.Fprintf(b, "<h%d id=\"%s\">", lv, html.EscapeString(r.uniqueID(text)))
			r.inlineTo(b, text, false)
			fmt.Fprintf(b, "</h%d>\n", lv)
			i++

		case isHR(t):
			b.WriteString("<hr>\n")
			i++

		case strings.HasPrefix(t, ">"):
			var inner []string
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">") {
				s := strings.TrimSpace(lines[i])[1:]
				s = strings.TrimPrefix(s, " ")
				inner = append(inner, s)
				i++
			}
			b.WriteString("<blockquote>\n")
			r.blocks(b, inner)
			b.WriteString("</blockquote>\n")

		case isTableStart(lines, i):
			i = r.table(b, lines, i)

		default:
			if _, ok := parseMarker(line); ok {
				i = r.list(b, lines, i)
				continue
			}
			i = r.paragraph(b, lines, i)
		}
	}
}

func (r *mdRenderer) paragraph(b *strings.Builder, lines []string, i int) int {
	var para []string
	for i < len(lines) && !isBlank(lines[i]) {
		t := strings.TrimSpace(lines[i])
		// Setext 风格标题：文字下一行是 === 或 ---
		if len(para) > 0 && (strings.Trim(t, "=") == "" || strings.Trim(t, "-") == "") {
			lv := 1
			if t[0] == '-' {
				lv = 2
			}
			text := strings.Join(para, " ")
			fmt.Fprintf(b, "<h%d id=\"%s\">", lv, html.EscapeString(r.uniqueID(text)))
			r.inlineTo(b, text, false)
			fmt.Fprintf(b, "</h%d>\n", lv)
			return i + 1
		}
		if len(para) > 0 && isBlockStart(lines, i) {
			break
		}
		para = append(para, t)
		i++
	}
	b.WriteString("<p>")
	b.WriteString(r.inlineLines(para))
	b.WriteString("</p>\n")
	return i
}

// inlineLines 渲染多行文本，单个换行保留为 <br>（更符合中文写作习惯）。
func (r *mdRenderer) inlineLines(lines []string) string {
	for k := range lines {
		lines[k] = strings.TrimRight(strings.TrimSuffix(strings.TrimRight(lines[k], " "), "\\"), " ")
	}
	out := r.inline(strings.Join(lines, "\n"), false)
	return strings.ReplaceAll(out, "\n", "<br>\n")
}

func (r *mdRenderer) table(b *strings.Builder, lines []string, i int) int {
	header := splitRow(lines[i])
	aligns, _ := tableAligns(lines[i+1])
	i += 2
	cell := func(tag string, idx int, content string) {
		b.WriteString("<" + tag)
		if idx < len(aligns) && aligns[idx] != "" {
			b.WriteString(` class="align-` + aligns[idx] + `"`)
		}
		b.WriteString(">")
		// 与 GFM 一致：单元格里的 \| 先还原成 |（行内代码里也是）
		r.inlineTo(b, strings.ReplaceAll(content, `\|`, "|"), false)
		b.WriteString("</" + tag + ">")
	}
	b.WriteString("<div class=\"table-wrap\"><table>\n<thead><tr>")
	for k, h := range header {
		cell("th", k, h)
	}
	b.WriteString("</tr></thead>\n<tbody>\n")
	for i < len(lines) && !isBlank(lines[i]) && strings.Contains(lines[i], "|") {
		row := splitRow(lines[i])
		b.WriteString("<tr>")
		for k := range header {
			c := ""
			if k < len(row) {
				c = row[k]
			}
			cell("td", k, c)
		}
		b.WriteString("</tr>\n")
		i++
	}
	b.WriteString("</tbody></table></div>\n")
	return i
}

func (r *mdRenderer) list(b *strings.Builder, lines []string, i int) int {
	first, _ := parseMarker(lines[i])
	type item struct {
		lines []string
		blank bool
	}
	var items []item
	loose := false
	sibling := func(m listMarker, ok bool) bool {
		return ok && m.ordered == first.ordered && m.bullet == first.bullet && m.indent < first.content
	}

outer:
	for i < len(lines) {
		m, ok := parseMarker(lines[i])
		if !sibling(m, ok) {
			break
		}
		firstLine := ""
		if m.content < len(lines[i]) {
			firstLine = strings.TrimLeft(lines[i][m.content:], " ")
		}
		it := item{lines: []string{firstLine}}
		i++
		for i < len(lines) {
			l := lines[i]
			if isBlank(l) {
				j := i
				for j < len(lines) && isBlank(lines[j]) {
					j++
				}
				if j >= len(lines) {
					i = j
					items = append(items, it)
					break outer
				}
				if indentOf(lines[j]) >= m.content {
					for k := i; k < j; k++ {
						it.lines = append(it.lines, "")
					}
					it.blank = true
					i = j
					continue
				}
				if nm, nok := parseMarker(lines[j]); sibling(nm, nok) {
					loose = true
					i = j
					break
				}
				items = append(items, it)
				break outer
			}
			ind := indentOf(l)
			_, nok := parseMarker(l)
			if ind >= m.content || (nok && ind > m.indent) {
				it.lines = append(it.lines, sliceFrom(l, m.content))
				i++
				continue
			}
			if nok || isBlockStart(lines, i) {
				break
			}
			// 懒惰续行：没有缩进的普通文字也算在当前列表项里
			it.lines = append(it.lines, strings.TrimLeft(l, " "))
			i++
		}
		items = append(items, it)
	}

	tag := "ul"
	if first.ordered {
		tag = "ol"
	}
	b.WriteString("<" + tag)
	if first.ordered && first.start != 1 {
		fmt.Fprintf(b, ` start="%d"`, first.start)
	}
	b.WriteString(">\n")
	for _, it := range items {
		ls := it.lines
		task := ""
		if !first.ordered && len(ls) > 0 {
			switch {
			case strings.HasPrefix(ls[0], "[ ] "):
				task = `<input type="checkbox" disabled> `
			case strings.HasPrefix(ls[0], "[x] "), strings.HasPrefix(ls[0], "[X] "):
				task = `<input type="checkbox" disabled checked> `
			}
			if task != "" {
				ls = append([]string{ls[0][4:]}, ls[1:]...)
			}
		}
		if task != "" {
			b.WriteString(`<li class="task">` + task)
		} else {
			b.WriteString("<li>")
		}
		if loose || it.blank {
			b.WriteString("\n")
			r.blocks(b, ls)
		} else {
			k := 0
			for k < len(ls) && !isBlank(ls[k]) && !isBlockStart(ls, k) {
				k++
			}
			if k > 0 {
				b.WriteString(r.inlineLines(append([]string(nil), ls[:k]...)))
			}
			if k < len(ls) {
				b.WriteString("\n")
				r.blocks(b, ls[k:])
			}
		}
		b.WriteString("</li>\n")
	}
	b.WriteString("</" + tag + ">\n")
	return i
}

// ---------- 行内元素 ----------

func (r *mdRenderer) inline(s string, inLink bool) string {
	var b strings.Builder
	r.inlineTo(&b, s, inLink)
	return b.String()
}

func runLen(s string, i int, c byte) int {
	n := 0
	for i+n < len(s) && s[i+n] == c {
		n++
	}
	return n
}

// parseLink 解析从 s[i]=='[' 开始的 [文字](地址 "标题")。
func parseLink(s string, i int) (text, dest, title string, end int, ok bool) {
	depth, j := 0, i
	closed := false
	for ; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '[':
			depth++
		case ']':
			depth--
		}
		if depth == 0 {
			closed = true
			break
		}
	}
	if !closed || j+1 >= len(s) || s[j+1] != '(' {
		return
	}
	text = s[i+1 : j]
	k, pd := j+2, 1
	for ; k < len(s); k++ {
		if s[k] == '\\' {
			k++
			continue
		}
		if s[k] == '(' {
			pd++
		} else if s[k] == ')' {
			pd--
			if pd == 0 {
				break
			}
		} else if s[k] == '\n' {
			return
		}
	}
	if k >= len(s) {
		return
	}
	dest = strings.TrimSpace(s[j+2 : k])
	if sp := strings.IndexAny(dest, " \t"); sp >= 0 {
		t := strings.TrimSpace(dest[sp:])
		if len(t) >= 2 && ((t[0] == '"' && t[len(t)-1] == '"') || (t[0] == '\'' && t[len(t)-1] == '\'')) {
			title = t[1 : len(t)-1]
			dest = dest[:sp]
		}
	}
	dest = strings.TrimSuffix(strings.TrimPrefix(dest, "<"), ">")
	return text, dest, title, k + 1, true
}

func (r *mdRenderer) writeLink(b *strings.Builder, href, title string, inner func()) {
	href = safeURL(href)
	// 指向本站附件（非图片）的链接显示成带文件图标的卡片
	if strings.HasPrefix(href, "/uploads/") {
		if ext := fileExt(strings.SplitN(href, "?", 2)[0]); !isImageExt(ext) {
			b.WriteString(`<a class="file-link" href="` + html.EscapeString(href) + `" download`)
			if title != "" {
				b.WriteString(` title="` + html.EscapeString(title) + `"`)
			}
			b.WriteString(`>` + fileIconSVG(ext) + `<span class="file-link-text"><span class="file-link-name">`)
			inner()
			b.WriteString(`</span><span class="file-link-kind">` + kindName(fileKind(ext)) + `，点击下载</span></span></a>`)
			return
		}
	}
	b.WriteString(`<a href="` + html.EscapeString(href) + `"`)
	if title != "" {
		b.WriteString(` title="` + html.EscapeString(title) + `"`)
	}
	if isExternal(href) {
		b.WriteString(` target="_blank" rel="noopener noreferrer"`)
	}
	b.WriteString(">")
	inner()
	b.WriteString("</a>")
}

func (r *mdRenderer) inlineTo(b *strings.Builder, s string, inLink bool) {
	i := 0
	for i < len(s) {
		c := s[i]
		switch c {
		case '\\':
			if i+1 < len(s) && isASCIIPunct(s[i+1]) {
				writeEscByte(b, s[i+1])
				i += 2
				continue
			}

		case '`':
			n := runLen(s, i, '`')
			if end := findCodeClose(s, i+n, n); end >= 0 {
				code := strings.ReplaceAll(s[i+n:end], "\n", " ")
				if len(code) >= 2 && code[0] == ' ' && code[len(code)-1] == ' ' && strings.Trim(code, " ") != "" {
					code = code[1 : len(code)-1]
				}
				b.WriteString("<code>")
				writeEsc(b, code)
				b.WriteString("</code>")
				i = end + n
				continue
			}
			b.WriteString(s[i : i+n])
			i += n
			continue

		case '!':
			if i+1 < len(s) && s[i+1] == '[' {
				if text, dest, title, end, ok := parseLink(s, i+1); ok {
					b.WriteString(`<img src="` + html.EscapeString(safeURL(dest)) + `" alt="` + html.EscapeString(stripInlineMarks(text)) + `"`)
					if title != "" {
						b.WriteString(` title="` + html.EscapeString(title) + `"`)
					}
					b.WriteString(` loading="lazy">`)
					i = end
					continue
				}
			}

		case '[':
			if !inLink {
				if text, dest, title, end, ok := parseLink(s, i); ok {
					r.writeLink(b, dest, title, func() { r.inlineTo(b, text, true) })
					i = end
					continue
				}
			}

		case '<':
			if j := strings.IndexByte(s[i:], '>'); j > 1 && !inLink {
				inner := s[i+1 : i+j]
				low := strings.ToLower(inner)
				if !strings.ContainsAny(inner, " \t\n<") && (strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "mailto:")) {
					r.writeLink(b, inner, "", func() { writeEsc(b, strings.TrimPrefix(inner, "mailto:")) })
					i += j + 1
					continue
				}
			}

		case '*', '_', '~':
			if end, ok := r.emphasis(b, s, i, inLink); ok {
				i = end
				continue
			}

		case 'h':
			if !inLink && (i == 0 || !isWordByte(s[i-1]) || s[i-1] >= 0x80) &&
				(strings.HasPrefix(s[i:], "http://") || strings.HasPrefix(s[i:], "https://")) {
				end := i
				for end < len(s) && s[end] > ' ' && s[end] < 0x80 && s[end] != '<' {
					end++
				}
				for end > i && strings.IndexByte(".,;:!?)'\"", s[end-1]) >= 0 {
					end--
				}
				u := s[i:end]
				if len(u) > len("https://") {
					r.writeLink(b, u, "", func() { writeEsc(b, u) })
					i = end
					continue
				}
			}
		}
		writeEscByte(b, c)
		i++
	}
}

func findCodeClose(s string, from, n int) int {
	for j := from; j < len(s); {
		if s[j] == '`' {
			m := runLen(s, j, '`')
			if m == n {
				return j
			}
			j += m
			continue
		}
		j++
	}
	return -1
}

func (r *mdRenderer) emphasis(b *strings.Builder, s string, i int, inLink bool) (int, bool) {
	c := s[i]
	if c == '_' && i > 0 && isWordByte(s[i-1]) && s[i-1] < 0x80 {
		return 0, false // 避免把 snake_case 当成斜体
	}
	if i+1 < len(s) && s[i+1] == c {
		end := strings.Index(s[i+2:], string([]byte{c, c}))
		if end > 0 {
			inner := s[i+2 : i+2+end]
			if inner[0] != ' ' && inner[len(inner)-1] != ' ' {
				tag := "strong"
				if c == '~' {
					tag = "del"
				}
				b.WriteString("<" + tag + ">")
				r.inlineTo(b, inner, inLink)
				b.WriteString("</" + tag + ">")
				return i + 2 + end + 2, true
			}
		}
		return 0, false
	}
	if c == '~' {
		return 0, false
	}
	for j := i + 1; j < len(s); j++ {
		if s[j] == '`' {
			if e := findCodeClose(s, j+runLen(s, j, '`'), runLen(s, j, '`')); e >= 0 {
				j = e + runLen(s, e, '`') - 1
			}
			continue
		}
		if s[j] != c {
			continue
		}
		if j+1 < len(s) && s[j+1] == c {
			j++
			continue
		}
		if c == '_' && j+1 < len(s) && isWordByte(s[j+1]) && s[j+1] < 0x80 {
			continue
		}
		inner := s[i+1 : j]
		if inner == "" || inner[0] == ' ' || inner[len(inner)-1] == ' ' {
			return 0, false
		}
		b.WriteString("<em>")
		r.inlineTo(b, inner, inLink)
		b.WriteString("</em>")
		return j + 1, true
	}
	return 0, false
}
