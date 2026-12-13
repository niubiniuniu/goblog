package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// ---------- 版式参数 ----------

var (
	cInk     = hexColor("1f2937")
	cInk2    = hexColor("374151")
	cMuted   = hexColor("6b7280")
	cFaint   = hexColor("9ca3af")
	cPrimary = hexColor("3366ff")
	cLine    = hexColor("e5e7eb")
	cCodeBg  = hexColor("f3f5f9")
	cQuoteBg = hexColor("f2f5ff")
	cThBg    = hexColor("f5f7fb")
	cWhite   = rgb{1, 1, 1}
)

var kindColors = map[string]string{
	"pdf": "e5484d", "doc": "2b6ce6", "sheet": "16a34a", "slide": "e8711c", "archive": "b7791f",
	"image": "8b5cf6", "video": "d946ef", "audio": "0ea5a4", "code": "475569", "text": "64748b",
	"book": "a16207", "app": "4f46e5", "disk": "0369a1", "font": "be185d", "torrent": "059669",
}

const (
	pgMarginX   = 56.0
	pgTop       = 66.0
	pgBottom    = 62.0
	bodySize    = 10.5
	bodyLH      = 1.78
	codeSize    = 8.6
	codeLH      = 1.55
	maxImagePix = 2000
)

type pstyle struct {
	size                             float64
	bold, italic, mono, code, strike bool
	color                            rgb
	link                             string
}

// ---------- 文字切分与断行 ----------

type rch struct {
	r  rune
	st *pstyle
}

type piece struct {
	text string
	font *pdfFont
	st   *pstyle
	size float64
	w    float64
}

type unit struct {
	pieces []piece
	w      float64
	space  bool
	brk    bool // 强制换行
}

type placed struct {
	piece
	x float64
}

type pline struct {
	items   []placed
	w, h    float64
	maxSize float64
}

const lineBreakRune = ' '

func isWide(r rune) bool {
	return r >= 0x2E80 && r <= 0x9FFF || r >= 0xF900 && r <= 0xFAFF || r >= 0xFE30 && r <= 0xFE4F ||
		r >= 0xFF00 && r <= 0xFFEF || r >= 0xAC00 && r <= 0xD7AF || r >= 0x20000 && r <= 0x3FFFF
}

// 不能出现在行首 / 行尾的标点（避头尾）
const noStartChars = "，。、；：？！）」』》〉】〕｝…—～·”’,.;:?!)]}%‰°℃"
const noEndChars = "（「『《〈【〔｛“‘([{"

func noStart(r rune) bool { return strings.ContainsRune(noStartChars, r) }
func noEnd(r rune) bool   { return strings.ContainsRune(noEndChars, r) }

type pdfFonts struct{ regular, bold, mono *pdfFont }

func (fs *pdfFonts) fontFor(r rune, st *pstyle) *pdfFont {
	if st.mono && r < 0x2E80 {
		if _, ok := fs.mono.tt.glyph(r); ok {
			return fs.mono
		}
	}
	f := fs.regular
	if st.bold {
		f = fs.bold
	}
	if _, ok := f.tt.glyph(r); !ok {
		if _, ok := fs.mono.tt.glyph(r); ok {
			return fs.mono
		}
	}
	return f
}

func pieceSize(st *pstyle) float64 {
	if st.code {
		return st.size * 0.9
	}
	return st.size
}

func (fs *pdfFonts) measure(f *pdfFont, s string, size float64) float64 {
	w := 0.0
	for _, r := range s {
		g, _ := f.tt.glyph(r)
		w += f.tt.width(g)
	}
	return w * size / 1000
}

// normalizeSpace 合并空白；中文之间的换行不产生空格。
func normalizeSpace(in []rch) []rch {
	out := make([]rch, 0, len(in))
	for i := 0; i < len(in); i++ {
		c := in[i]
		if c.r == lineBreakRune {
			for len(out) > 0 && out[len(out)-1].r == ' ' {
				out = out[:len(out)-1]
			}
			out = append(out, c)
			continue
		}
		if !unicode.IsSpace(c.r) || c.r == ' ' {
			out = append(out, c)
			continue
		}
		j := i
		for j < len(in) && unicode.IsSpace(in[j].r) && in[j].r != ' ' && in[j].r != lineBreakRune {
			j++
		}
		// 行首、行尾、换行符旁边、两个汉字之间：去掉
		drop := len(out) == 0 || j >= len(in) || out[len(out)-1].r == lineBreakRune || in[j].r == lineBreakRune
		if !drop && isWide(out[len(out)-1].r) && isWide(in[j].r) {
			drop = true
		}
		if !drop {
			out = append(out, rch{r: ' ', st: c.st})
		}
		i = j - 1
	}
	for len(out) > 0 && out[len(out)-1].r == ' ' {
		out = out[:len(out)-1]
	}
	return out
}

// makeUnits 把文字切成不可再分的断行单位：每个汉字一个，西文按单词，标点跟随前后的字。
func (fs *pdfFonts) makeUnits(in []rch, keepSpaces bool) []unit {
	if !keepSpaces {
		in = normalizeSpace(in)
	}
	var units []unit
	var lastRune rune
	addTo := func(u *unit, c rch) {
		f := fs.fontFor(c.r, c.st)
		size := pieceSize(c.st)
		w := fs.measure(f, string(c.r), size)
		if n := len(u.pieces); n > 0 && u.pieces[n-1].font == f && u.pieces[n-1].st == c.st {
			u.pieces[n-1].text += string(c.r)
			u.pieces[n-1].w += w
		} else {
			u.pieces = append(u.pieces, piece{text: string(c.r), font: f, st: c.st, size: size, w: w})
		}
		u.w += w
	}
	for _, c := range in {
		switch {
		case c.r == lineBreakRune:
			units = append(units, unit{brk: true})
			lastRune = 0
			continue
		case c.r == ' ' && !keepSpaces:
			u := unit{space: true}
			addTo(&u, c)
			units = append(units, u)
			lastRune = ' '
			continue
		}
		n := len(units)
		join := n > 0 && !units[n-1].space && !units[n-1].brk &&
			(noStart(c.r) || noEnd(lastRune) || (!isWide(c.r) && lastRune != 0 && !isWide(lastRune) && lastRune != ' '))
		if keepSpaces && n > 0 && !units[n-1].brk && !isWide(c.r) && !isWide(lastRune) && lastRune != 0 {
			join = true // 代码：西文和空格连成整体，只在太长时按字符断开
		}
		if join {
			addTo(&units[n-1], c)
		} else {
			var u unit
			addTo(&u, c)
			units = append(units, u)
		}
		lastRune = c.r
	}
	return units
}

// breakLines 贪心断行。
func breakLines(units []unit, width, lh, baseSize float64) []pline {
	var lines []pline
	var cur pline
	x := 0.0
	var pending *unit
	place := func(p piece) {
		if n := len(cur.items); n > 0 {
			last := &cur.items[n-1]
			if last.font == p.font && last.st == p.st && last.size == p.size && abs(last.x+last.w-x) < 0.01 {
				last.text += p.text
				last.w += p.w
				x += p.w
				return
			}
		}
		cur.items = append(cur.items, placed{piece: p, x: x})
		x += p.w
		if p.size > cur.maxSize && strings.TrimSpace(p.text) != "" {
			cur.maxSize = p.size
		}
	}
	flush := func() {
		if cur.maxSize == 0 {
			cur.maxSize = baseSize
		}
		cur.w = x
		cur.h = cur.maxSize * lh
		lines = append(lines, cur)
		cur = pline{}
		x = 0
		pending = nil
	}
	for i := range units {
		u := &units[i]
		if u.brk {
			flush()
			continue
		}
		if u.space {
			if len(cur.items) > 0 {
				pending = u
			}
			continue
		}
		sw := 0.0
		if pending != nil {
			sw = pending.w
		}
		if x+sw+u.w <= width+0.01 {
			if pending != nil {
				for _, p := range pending.pieces {
					place(p)
				}
				pending = nil
			}
			for _, p := range u.pieces {
				place(p)
			}
			continue
		}
		if len(cur.items) > 0 {
			flush()
		}
		if u.w <= width+0.01 {
			for _, p := range u.pieces {
				place(p)
			}
			continue
		}
		// 单个单位比一行还宽（长网址、长单词）：按字符断开
		for _, p := range u.pieces {
			for _, r := range p.text {
				w := measureRune(p.font, r, p.size)
				if x+w > width+0.01 && x > 0 {
					flush()
				}
				place(piece{text: string(r), font: p.font, st: p.st, size: p.size, w: w})
			}
		}
	}
	if len(cur.items) > 0 {
		flush()
	}
	return lines
}

func measureRune(f *pdfFont, r rune, size float64) float64 {
	g, _ := f.tt.glyph(r)
	return f.tt.width(g) * size / 1000
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

// ---------- 页面流 ----------

type flowMark struct {
	page *pdfPage
	y    float64
}

type pdfMarker struct {
	text  string
	check int // 0 无，1 未选，2 已选
	x     float64
	size  float64
	color rgb
}

type pdfFlow struct {
	d         *pdfDoc
	fonts     *pdfFonts
	page      *pdfPage
	y         float64
	top       float64
	bottom    float64
	onNewPage func(p *pdfPage)
	marker    *pdfMarker
	base      string // 站点完整地址，用于把相对链接变成可点击的绝对链接
	uploadDir string
	images    map[string]*pdfImage
	imageDims map[string][2]int
}

func (fl *pdfFlow) newPage() {
	fl.page = fl.d.addPage()
	fl.y = fl.top
	if fl.onNewPage != nil {
		fl.onNewPage(fl.page)
	}
}

func (fl *pdfFlow) atTop() bool { return fl.y <= fl.top+0.5 }

// need 确保当前页还有 h 高的空间，不够就换页。
func (fl *pdfFlow) need(h float64) {
	if fl.y+h > a4H-fl.bottom && !fl.atTop() {
		fl.newPage()
	}
}

func (fl *pdfFlow) gap(h float64) {
	if !fl.atTop() {
		fl.y += h
	}
}

func (fl *pdfFlow) mark() flowMark { return flowMark{fl.page, fl.y} }

func (fl *pdfFlow) pageIndex(p *pdfPage) int {
	for i, q := range fl.d.pages {
		if q == p {
			return i
		}
	}
	return -1
}

// eachSegment 对 start 到 end 之间跨越的每一页调用 fn（坐标为从上往下）。
func (fl *pdfFlow) eachSegment(start, end flowMark, fn func(p *pdfPage, y0, y1 float64, first, last bool)) {
	i0, i1 := fl.pageIndex(start.page), fl.pageIndex(end.page)
	for i := i0; i <= i1 && i >= 0; i++ {
		p := fl.d.pages[i]
		y0, y1 := fl.top, a4H-fl.bottom
		if i == i0 {
			y0 = start.y
		}
		if i == i1 {
			y1 = end.y
		}
		if y1-y0 > 0.5 {
			fn(p, y0, y1, i == i0, i == i1)
		}
	}
}

func (fl *pdfFlow) absURL(href string) string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") {
		return ""
	}
	if strings.HasPrefix(href, "//") {
		return "https:" + href
	}
	if strings.HasPrefix(href, "/") {
		return fl.base + href
	}
	u, err := url.Parse(href)
	if err != nil || u.Scheme == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "mailto", "ftp":
		return href
	}
	return ""
}

// drawMarker 在第一行文字的基线处画列表符号。
func (fl *pdfFlow) drawMarker(baseline float64) {
	m := fl.marker
	if m == nil {
		return
	}
	fl.marker = nil
	p := fl.page
	if m.check > 0 {
		s := m.size * 0.82
		x, y := m.x, a4H-baseline-m.size*0.08
		c := cMuted
		var fill *rgb
		if m.check == 2 {
			fill = &cPrimary
			c = cPrimary
		}
		p.roundRect(&p.fg, x, y, s, s, 2, fill, &c, 0.8)
		if m.check == 2 {
			p.fg.WriteString("q " + cWhite.stroke() + "1.2 w 1 J 1 j " + num(x+s*0.22) + " " + num(y+s*0.5) + " m " +
				num(x+s*0.43) + " " + num(y+s*0.27) + " l " + num(x+s*0.8) + " " + num(y+s*0.74) + " l S Q\n")
		}
		return
	}
	f := fl.fonts.regular
	p.text(&p.fg, f, m.size, m.x, a4H-baseline, m.text, m.color, false)
}

// emitLine 把一行文字画在 (x, 当前 y)。
func (fl *pdfFlow) emitLine(ln pline, x float64, align string, width float64) {
	fl.need(ln.h)
	p := fl.page
	baseline := fl.y + (ln.h-ln.maxSize)/2 + ln.maxSize*0.88
	switch align {
	case "center":
		x += (width - ln.w) / 2
	case "right":
		x += width - ln.w
	}
	fl.drawMarker(baseline)
	py := a4H - baseline
	for _, it := range ln.items {
		st := it.st
		ix := x + it.x
		if st.code && strings.TrimSpace(it.text) != "" {
			p.roundRect(&p.bg, ix-1.5, py-it.size*0.3, it.w+3, it.size*1.28, 2.5, &cCodeBg, nil, 0)
		}
		col := st.color
		if st.link != "" && !st.code {
			col = cPrimary
		}
		p.text(&p.fg, it.font, it.size, ix, py, it.text, col, st.italic)
		if st.strike {
			p.line(&p.fg, ix, py+it.size*0.34, ix+it.w, py+it.size*0.34, 0.8, col, "")
		}
		if st.link != "" {
			x1, y1, x2, y2 := ix, py-it.size*0.25, ix+it.w, py+it.size*0.95
			if n := len(p.links); n > 0 {
				l := &p.links[n-1]
				if l.uri == st.link && abs(l.y1-y1) < 0.5 && abs(l.x2-x1) < 1 {
					l.x2 = x2
					continue
				}
			}
			p.linkURI(x1, y1, x2, y2, st.link)
		}
	}
	fl.y += ln.h
}

// ---------- 行内内容收集 ----------

type inlKind int

const (
	inlText inlKind = iota
	inlImage
	inlCard
)

type inlItem struct {
	kind  inlKind
	runes []rch
	node  *hnode
	st    *pstyle
}

type inlCollector struct {
	fl    *pdfFlow
	items []inlItem
	text  bool // 表格单元格：图片和附件卡片都转成文字
}

func (c *inlCollector) add(r rune, st *pstyle) {
	n := len(c.items)
	if n == 0 || c.items[n-1].kind != inlText {
		c.items = append(c.items, inlItem{kind: inlText})
		n++
	}
	c.items[n-1].runes = append(c.items[n-1].runes, rch{r, st})
}

func (c *inlCollector) addString(s string, st *pstyle) {
	for _, r := range s {
		c.add(r, st)
	}
}

func (c *inlCollector) walk(n *hnode, st *pstyle) {
	if n.tag == "" {
		c.addString(n.text, st)
		return
	}
	ns := *st
	switch n.tag {
	case "strong", "b", "th":
		ns.bold = true
	case "em", "i", "cite", "dfn":
		ns.italic = true
	case "code", "kbd", "samp", "tt":
		ns.mono, ns.code = true, true
	case "del", "s", "strike":
		ns.strike = true
	case "br":
		c.add(lineBreakRune, st)
		return
	case "input":
		return // 任务列表的复选框由列表符号画
	case "img":
		alt := strings.TrimSpace(n.attr["alt"])
		if c.text {
			if alt == "" {
				alt = "图片"
			}
			c.addString("["+alt+"]", st)
			return
		}
		c.items = append(c.items, inlItem{kind: inlImage, node: n, st: st})
		return
	case "a":
		if n.class("file-link") {
			if c.text {
				name := n.find(func(k *hnode) bool { return k.class("file-link-name") })
				t := n.textContent()
				if name != nil {
					t = name.textContent()
				}
				ns.link = c.fl.absURL(n.attr["href"])
				c.addString(t, &ns)
				return
			}
			c.items = append(c.items, inlItem{kind: inlCard, node: n, st: st})
			return
		}
		ns.link = c.fl.absURL(n.attr["href"])
	}
	for _, k := range n.kids {
		c.walk(k, &ns)
	}
}

// ---------- 块级排版 ----------

var inlineTags = map[string]bool{
	"a": true, "strong": true, "b": true, "em": true, "i": true, "code": true, "del": true, "s": true, "strike": true,
	"span": true, "img": true, "br": true, "input": true, "sub": true, "sup": true, "small": true, "mark": true,
	"u": true, "kbd": true, "abbr": true, "cite": true, "dfn": true, "samp": true, "tt": true, "q": true, "time": true,
}

func isInline(n *hnode) bool { return n.tag == "" || inlineTags[n.tag] }

func blankText(nodes []*hnode) bool {
	for _, n := range nodes {
		if n.tag != "" || strings.TrimSpace(n.text) != "" {
			return false
		}
	}
	return true
}

type bctx struct {
	color rgb
	depth int // 列表嵌套层数
}

var headingSizes = map[string]float64{"h1": 17, "h2": 14.5, "h3": 12.5, "h4": 11.5, "h5": 10.5, "h6": 10.5}
var headingGaps = map[string]float64{"h1": 18, "h2": 16, "h3": 13, "h4": 11, "h5": 10, "h6": 10}

// blocks 排一组块级节点；连续的行内节点合成一个段落。
func (fl *pdfFlow) blocks(nodes []*hnode, x, w float64, ctx bctx) {
	prev := ""
	gapBefore := func(kind string, g float64) {
		if prev != "" {
			if strings.HasPrefix(prev, "h") && len(prev) == 2 {
				g = 6
			}
			fl.gap(g)
		}
		prev = kind
	}
	for i := 0; i < len(nodes); i++ {
		n := nodes[i]
		if isInline(n) {
			j := i
			for j < len(nodes) && isInline(nodes[j]) {
				j++
			}
			group := nodes[i:j]
			i = j - 1
			if blankText(group) {
				continue
			}
			gapBefore("p", 8)
			fl.paragraph(group, x, w, &pstyle{size: bodySize, color: ctx.color}, bodyLH, "")
			continue
		}
		switch n.tag {
		case "p":
			if blankText(n.kids) && n.find(func(k *hnode) bool { return k.tag == "img" }) == nil {
				continue
			}
			gapBefore("p", 8)
			fl.paragraph(n.kids, x, w, &pstyle{size: bodySize, color: ctx.color}, bodyLH, "")
		case "h1", "h2", "h3", "h4", "h5", "h6":
			gapBefore("", headingGaps[n.tag])
			size := headingSizes[n.tag]
			fl.need(size*1.5 + bodySize*bodyLH*2) // 标题不要孤零零留在页尾
			fl.paragraph(n.kids, x, w, &pstyle{size: size, bold: true, color: cInk}, 1.45, "")
			if n.tag == "h1" || n.tag == "h2" {
				fl.y += 3
				fl.page.line(&fl.page.fg, x, a4H-fl.y, x+w, a4H-fl.y, 0.6, cLine, "")
				fl.y += 2
			}
			prev = n.tag
		case "ul", "ol":
			gapBefore("list", 8)
			fl.list(n, x, w, ctx)
		case "blockquote":
			gapBefore("quote", 10)
			fl.quote(n, x, w, ctx)
		case "pre":
			gapBefore("pre", 10)
			fl.codeBlock(n, x, w)
		case "hr":
			gapBefore("hr", 12)
			fl.need(14)
			fl.page.line(&fl.page.fg, x, a4H-fl.y-1, x+w, a4H-fl.y-1, 0.6, cLine, "")
			fl.y += 2
			prev = "hr"
		case "table":
			gapBefore("table", 10)
			fl.table(n, x, w)
		case "div", "section", "article", "figure", "figcaption", "header", "footer", "main", "details", "summary", "dl", "dd", "dt", "li", "center":
			if n.class("table-wrap") || len(n.kids) > 0 {
				if prev != "" {
					gapBefore("div", 8)
				}
				fl.blocks(n.kids, x, w, ctx)
				prev = "div"
			}
		default:
			if len(n.kids) > 0 {
				gapBefore("p", 8)
				fl.blocks(n.kids, x, w, ctx)
			}
		}
	}
}

// paragraph 排一个段落；遇到图片、附件卡片单独成块。
func (fl *pdfFlow) paragraph(nodes []*hnode, x, w float64, st *pstyle, lh float64, align string) {
	c := &inlCollector{fl: fl}
	for _, n := range nodes {
		c.walk(n, st)
	}
	first := true
	for _, it := range c.items {
		switch it.kind {
		case inlText:
			units := fl.fonts.makeUnits(it.runes, false)
			if len(units) == 0 {
				continue
			}
			if !first {
				fl.gap(4)
			}
			for _, ln := range breakLines(units, w, lh, st.size) {
				fl.emitLine(ln, x, align, w)
			}
		case inlImage:
			if !first {
				fl.gap(6)
			}
			fl.imageBlock(it.node, x, w)
		case inlCard:
			if !first {
				fl.gap(5)
			}
			fl.card(it.node, x, w)
		}
		first = false
	}
}

func (fl *pdfFlow) list(n *hnode, x, w float64, ctx bctx) {
	ordered := n.tag == "ol"
	start := 1
	if v, err := strconv.Atoi(n.attr["start"]); err == nil {
		start = v
	}
	var items []*hnode
	for _, k := range n.kids {
		if k.tag == "li" {
			items = append(items, k)
		}
	}
	indent := 18.0
	if ordered {
		mw := fl.fonts.measure(fl.fonts.regular, strconv.Itoa(start+len(items)-1)+".", bodySize)
		if mw+8 > indent {
			indent = mw + 8
		}
	}
	bullets := []string{"•", "◦", "▪"}
	for i, li := range items {
		if i > 0 {
			fl.gap(3)
		}
		m := &pdfMarker{size: bodySize, color: cMuted}
		switch {
		case li.class("task"):
			m.check = 1
			if in := li.find(func(k *hnode) bool { return k.tag == "input" }); in != nil {
				if _, ok := in.attr["checked"]; ok {
					m.check = 2
				}
			}
			m.x = x + indent - 6 - bodySize*0.82
		case ordered:
			m.text = strconv.Itoa(start+i) + "."
			m.x = x + indent - 6 - fl.fonts.measure(fl.fonts.regular, m.text, bodySize)
		default:
			m.text = bullets[ctx.depth%len(bullets)]
			m.x = x + indent - 6 - fl.fonts.measure(fl.fonts.regular, m.text, bodySize)
			m.color = cPrimary
		}
		if fl.marker != nil {
			fl.drawMarker(fl.y + bodySize*1.2)
		}
		fl.marker = m
		sub := ctx
		sub.depth++
		fl.blocks(li.kids, x+indent, w-indent, sub)
		if fl.marker != nil { // 空的列表项
			fl.need(bodySize * bodyLH)
			fl.drawMarker(fl.y + bodySize*1.2)
			fl.y += bodySize * bodyLH
		}
	}
}

func (fl *pdfFlow) quote(n *hnode, x, w float64, ctx bctx) {
	fl.need(bodySize * bodyLH * 2)
	start := fl.mark()
	fl.y += 8
	sub := ctx
	sub.color = cInk2
	fl.blocks(n.kids, x+16, w-28, sub)
	fl.y += 8
	end := fl.mark()
	fl.eachSegment(start, end, func(p *pdfPage, y0, y1 float64, first, last bool) {
		p.rect(&p.bg, x, a4H-y1, w, y1-y0, cQuoteBg)
		p.rect(&p.bg, x, a4H-y1, 3, y1-y0, cPrimary)
	})
}

func (fl *pdfFlow) codeBlock(n *hnode, x, w float64) {
	text := strings.TrimRight(n.textContent(), "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	st := &pstyle{size: codeSize, mono: true, color: cInk}
	padX, padY := 10.0, 8.0
	var lines []pline
	for _, raw := range strings.Split(text, "\n") {
		var rs []rch
		for _, r := range raw {
			rs = append(rs, rch{r, st})
		}
		units := fl.fonts.makeUnits(rs, true)
		if len(units) == 0 {
			lines = append(lines, pline{h: codeSize * codeLH, maxSize: codeSize})
			continue
		}
		lines = append(lines, breakLines(units, w-padX*2, codeLH, codeSize)...)
	}
	lh := codeSize * codeLH
	if len(lines) <= 6 {
		fl.need(float64(len(lines))*lh + padY*2)
	} else {
		fl.need(lh*3 + padY)
	}
	start := fl.mark()
	fl.y += padY
	for _, ln := range lines {
		if fl.y+ln.h > a4H-fl.bottom {
			fl.newPage()
			fl.y += padY / 2
		}
		fl.emitLine(ln, x+padX, "", w)
	}
	fl.y += padY
	end := fl.mark()
	fl.eachSegment(start, end, func(p *pdfPage, y0, y1 float64, first, last bool) {
		if first && last {
			p.roundRect(&p.bg, x, a4H-y1, w, y1-y0, 6, &cCodeBg, nil, 0)
		} else {
			p.rect(&p.bg, x, a4H-y1, w, y1-y0, cCodeBg)
		}
	})
}

// ---------- 图片 ----------

func (fl *pdfFlow) loadImage(src string) (*pdfImage, int, int) {
	if img, ok := fl.images[src]; ok {
		d := fl.imageDims[src]
		return img, d[0], d[1]
	}
	img, w, h := fl.decodeImage(src)
	fl.images[src] = img
	fl.imageDims[src] = [2]int{w, h}
	return img, w, h
}

// uploadPath 把 /uploads/... 映射到磁盘路径；不是本站上传的文件返回空。
func (fl *pdfFlow) uploadPath(src string) string {
	if fl.base != "" && strings.HasPrefix(src, fl.base+"/uploads/") {
		src = strings.TrimPrefix(src, fl.base)
	}
	if !strings.HasPrefix(src, "/uploads/") || fl.uploadDir == "" {
		return ""
	}
	rel, err := url.PathUnescape(strings.TrimPrefix(src, "/uploads/"))
	if err != nil {
		return ""
	}
	if i := strings.IndexAny(rel, "?#"); i >= 0 {
		rel = rel[:i]
	}
	rel = path.Clean("/" + rel)[1:]
	if rel == "" || strings.HasPrefix(rel, ".") {
		return ""
	}
	return filepath.Join(fl.uploadDir, filepath.FromSlash(rel))
}

func (fl *pdfFlow) decodeImage(src string) (*pdfImage, int, int) {
	p := fl.uploadPath(src)
	if p == "" {
		return nil, 0, 0
	}
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 40<<20 {
		return nil, 0, 0
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, 0, 0
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > 60_000_000 {
		return nil, 0, 0
	}
	if format == "jpeg" {
		switch cfg.ColorModel {
		case color.YCbCrModel:
			return fl.d.addImage(&pdfImage{w: cfg.Width, h: cfg.Height, data: data, filter: "DCTDecode", colorSpace: "DeviceRGB"}), cfg.Width, cfg.Height
		case color.GrayModel:
			return fl.d.addImage(&pdfImage{w: cfg.Width, h: cfg.Height, data: data, filter: "DCTDecode", colorSpace: "DeviceGray"}), cfg.Width, cfg.Height
		}
	}
	im, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0
	}
	im = downscale(im, maxImagePix)
	b := im.Bounds()
	w, h := b.Dx(), b.Dy()
	pix := make([]byte, 0, w*h*3)
	alpha := make([]byte, 0, w*h)
	opaque := true
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(im.At(x, y)).(color.NRGBA)
			pix = append(pix, c.R, c.G, c.B)
			alpha = append(alpha, c.A)
			if c.A != 255 {
				opaque = false
			}
		}
	}
	img := &pdfImage{w: w, h: h, filter: "FlateDecode", colorSpace: "DeviceRGB"}
	if opaque && w*h > 250_000 {
		// 大图且不透明（多半是照片）：转成 JPEG 更小
		var buf bytes.Buffer
		if jpeg.Encode(&buf, im, &jpeg.Options{Quality: 88}) == nil {
			img.data, img.filter = buf.Bytes(), "DCTDecode"
		}
	}
	if img.data == nil {
		img.data = flate(pix)
		if !opaque {
			img.smask = flate(alpha)
		}
	}
	return fl.d.addImage(img), w, h
}

// downscale 用区域平均把图片缩到最长边不超过 max。
func downscale(im image.Image, max int) image.Image {
	b := im.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= max && h <= max {
		return im
	}
	scale := float64(max) / float64(w)
	if h > w {
		scale = float64(max) / float64(h)
	}
	nw, nh := int(float64(w)*scale+0.5), int(float64(h)*scale+0.5)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	out := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		sy0, sy1 := b.Min.Y+y*h/nh, b.Min.Y+(y+1)*h/nh
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for x := 0; x < nw; x++ {
			sx0, sx1 := b.Min.X+x*w/nw, b.Min.X+(x+1)*w/nw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var r, g, bl, a, n uint32
			for yy := sy0; yy < sy1; yy++ {
				for xx := sx0; xx < sx1; xx++ {
					c := color.NRGBAModel.Convert(im.At(xx, yy)).(color.NRGBA)
					r += uint32(c.R)
					g += uint32(c.G)
					bl += uint32(c.B)
					a += uint32(c.A)
					n++
				}
			}
			out.SetNRGBA(x, y, color.NRGBA{uint8(r / n), uint8(g / n), uint8(bl / n), uint8(a / n)})
		}
	}
	return out
}

func (fl *pdfFlow) imageBlock(n *hnode, x, w float64) {
	src := n.attr["src"]
	alt := strings.TrimSpace(n.attr["alt"])
	img, pw, ph := fl.loadImage(src)
	if img == nil {
		// 外部图片或无法识别的格式：用一行带链接的文字代替
		label := "[图片]"
		if alt != "" {
			label = "[图片：" + alt + "]"
		}
		st := &pstyle{size: 9.5, color: cMuted, link: fl.absURL(src)}
		var rs []rch
		for _, r := range label {
			rs = append(rs, rch{r, st})
		}
		for _, ln := range breakLines(fl.fonts.makeUnits(rs, false), w, 1.6, 9.5) {
			fl.emitLine(ln, x, "", w)
		}
		return
	}
	dw, dh := float64(pw)*0.75, float64(ph)*0.75
	maxH := (a4H - fl.top - fl.bottom) * 0.78
	if dw > w {
		dh, dw = dh*w/dw, w
	}
	if dh > maxH {
		dw, dh = dw*maxH/dh, maxH
	}
	fl.need(dh)
	fl.drawMarker(fl.y + bodySize)
	ix := x + (w-dw)/2
	fl.page.image(&fl.page.fg, img, ix, a4H-fl.y-dh, dw, dh, 4)
	fl.y += dh
}

// card 画附件下载卡片：类型色块 + 文件名 + 说明，整块可点击。
func (fl *pdfFlow) card(n *hnode, x, w float64) {
	href := n.attr["href"]
	name := n.textContent()
	if k := n.find(func(k *hnode) bool { return k.class("file-link-name") }); k != nil {
		name = k.textContent()
	}
	kindText := ""
	if k := n.find(func(k *hnode) bool { return k.class("file-link-kind") }); k != nil {
		kindText = k.textContent()
	}
	name = strings.TrimSpace(name)
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(href)), ".")
	label := strings.ToUpper(ext)
	if label == "" || len(label) > 5 {
		label = "FILE"
	}
	col := hexColor("64748b")
	if c, ok := kindColors[fileKind(ext)]; ok {
		col = hexColor(c)
	}
	nameSt := &pstyle{size: 10, bold: true, color: cInk}
	kindSt := &pstyle{size: 8, color: cMuted}
	h := 38.0
	inner := w - 58
	nameW := fl.fonts.measure(fl.fonts.bold, name, 10)
	if nameW > inner {
		// 文件名太长：截断
		rs := []rune(name)
		for len(rs) > 1 && fl.fonts.measure(fl.fonts.bold, string(rs)+"…", 10) > inner {
			rs = rs[:len(rs)-1]
		}
		name = string(rs) + "…"
		nameW = fl.fonts.measure(fl.fonts.bold, name, 10)
	}
	kw := fl.fonts.measure(fl.fonts.regular, kindText, 8)
	cw := nameW
	if kw > cw {
		cw = kw
	}
	cardW := cw + 58
	if cardW < 200 {
		cardW = 200
	}
	if cardW > w {
		cardW = w
	}
	fl.need(h)
	fl.drawMarker(fl.y + bodySize)
	p := fl.page
	top := a4H - fl.y
	p.roundRect(&p.bg, x, top-h, cardW, h, 7, &cThBg, &cLine, 0.6)
	// 类型色块
	bx, by := x+10, top-h+8
	p.roundRect(&p.fg, bx, by, 26, 22, 4, &col, nil, 0)
	ls := 7.0
	if len(label) > 3 {
		ls = 5.6
	}
	lw := fl.fonts.measure(fl.fonts.bold, label, ls)
	p.text(&p.fg, fl.fonts.bold, ls, bx+(26-lw)/2, by+11-ls*0.36, label, cWhite, false)
	p.text(&p.fg, fl.fonts.bold, 10, x+46, top-17, name, nameSt.color, false)
	p.text(&p.fg, fl.fonts.regular, 8, x+46, top-30, kindText, kindSt.color, false)
	p.linkURI(x, top-h, x+cardW, top, fl.absURL(href))
	fl.y += h
}

// ---------- 表格 ----------

type tcell struct {
	node   *hnode
	header bool
	align  string
	units  []unit
	minW   float64
	maxW   float64
}

func (fl *pdfFlow) table(n *hnode, x, w float64) {
	var rows [][]*tcell
	var collect func(k *hnode, header bool)
	collect = func(k *hnode, header bool) {
		for _, c := range k.kids {
			switch c.tag {
			case "thead":
				collect(c, true)
			case "tbody", "tfoot":
				collect(c, false)
			case "tr":
				var row []*tcell
				for _, td := range c.kids {
					if td.tag != "td" && td.tag != "th" {
						continue
					}
					cell := &tcell{node: td, header: header || td.tag == "th"}
					for _, a := range []string{"center", "right"} {
						if td.class("align-" + a) {
							cell.align = a
						}
					}
					row = append(row, cell)
				}
				if len(row) > 0 {
					rows = append(rows, row)
				}
			}
		}
	}
	collect(n, false)
	if len(rows) == 0 {
		return
	}
	cols := 0
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	const size, lh, padX, padY = 9.5, 1.5, 7.0, 5.0
	minW := make([]float64, cols)
	maxW := make([]float64, cols)
	for _, r := range rows {
		for i, c := range r {
			col := &inlCollector{fl: fl, text: true}
			st := &pstyle{size: size, color: cInk, bold: c.header}
			for _, k := range c.node.kids {
				col.walk(k, st)
			}
			var rs []rch
			for _, it := range col.items {
				rs = append(rs, it.runes...)
			}
			c.units = fl.fonts.makeUnits(rs, false)
			line := 0.0
			for _, u := range c.units {
				line += u.w
				if !u.space && u.w > c.minW {
					c.minW = u.w
				}
				if u.brk {
					line = 0
				}
				if line > c.maxW {
					c.maxW = line
				}
			}
			if c.minW+padX*2 > minW[i] {
				minW[i] = c.minW + padX*2
			}
			if c.maxW+padX*2 > maxW[i] {
				maxW[i] = c.maxW + padX*2
			}
		}
	}
	colW := make([]float64, cols)
	sumMin, sumMax := 0.0, 0.0
	for i := range colW {
		if minW[i] > 120 {
			minW[i] = 120 // 很长的单词允许在单元格里按字符断开
		}
		if minW[i] < 28 {
			minW[i] = 28
		}
		if maxW[i] < minW[i] {
			maxW[i] = minW[i]
		}
		sumMin += minW[i]
		sumMax += maxW[i]
	}
	switch {
	case sumMax <= w:
		copy(colW, maxW)
		// 内容不多时把表格拉满整行，看起来更整齐
		extra := (w - sumMax) / float64(cols)
		for i := range colW {
			colW[i] += extra
		}
	case sumMin >= w:
		for i := range colW {
			colW[i] = minW[i] * w / sumMin
		}
	default:
		for i := range colW {
			colW[i] = minW[i] + (maxW[i]-minW[i])*(w-sumMin)/(sumMax-sumMin)
		}
	}

	type rowLayout struct {
		cells  [][]pline
		h      float64
		header bool
	}
	layoutRow := func(r []*tcell) rowLayout {
		rl := rowLayout{cells: make([][]pline, cols), header: true}
		for i := 0; i < cols; i++ {
			if i >= len(r) {
				continue
			}
			c := r[i]
			if !c.header {
				rl.header = false
			}
			rl.cells[i] = breakLines(c.units, colW[i]-padX*2, lh, size)
			ch := 0.0
			for _, l := range rl.cells[i] {
				ch += l.h
			}
			if ch > rl.h {
				rl.h = ch
			}
		}
		if rl.h == 0 {
			rl.h = size * lh
		}
		rl.h += padY * 2
		return rl
	}
	drawRow := func(r []*tcell, rl rowLayout, top bool) {
		fl.need(rl.h)
		p := fl.page
		y0 := fl.y
		if rl.header {
			p.rect(&p.bg, x, a4H-y0-rl.h, w, rl.h, cThBg)
		}
		if top || fl.atTop() {
			p.line(&p.fg, x, a4H-y0, x+w, a4H-y0, 0.7, cLine, "")
		}
		cx := x
		for i := 0; i < cols; i++ {
			if i < len(r) {
				fl.y = y0 + padY
				for _, ln := range rl.cells[i] {
					fl.emitLine(ln, cx+padX, r[i].align, colW[i]-padX*2)
				}
			}
			cx += colW[i]
		}
		p = fl.page
		fl.y = y0 + rl.h
		p.line(&p.fg, x, a4H-fl.y, x+w, a4H-fl.y, 0.7, cLine, "")
	}
	var header []*tcell
	var headerL rowLayout
	if len(rows) > 0 && func() bool {
		for _, c := range rows[0] {
			if !c.header {
				return false
			}
		}
		return true
	}() {
		header = rows[0]
		headerL = layoutRow(header)
	}
	for i, r := range rows {
		rl := layoutRow(r)
		if i == 0 && header != nil {
			rl = headerL
		}
		if fl.y+rl.h > a4H-fl.bottom && !fl.atTop() {
			fl.newPage()
			if header != nil && i > 0 {
				drawRow(header, headerL, true) // 换页后重复表头
			}
		}
		drawRow(r, rl, i == 0)
	}
}

// String 方便调试。
func (l pline) String() string {
	var b strings.Builder
	for _, it := range l.items {
		b.WriteString(it.text)
	}
	return fmt.Sprintf("%q(%.1f)", b.String(), l.w)
}
