package main

import (
	"bytes"
	"compress/zlib"
	"crypto/md5"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// 一个极简的 PDF 写入器：只实现导出文章需要的部分
// （TrueType 中文字体子集嵌入、文字、线条、矩形、图片、链接、书签）。

const (
	a4W = 595.28
	a4H = 841.89
)

type rgb [3]float64

func hexColor(s string) rgb {
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		return rgb{}
	}
	v, _ := strconv.ParseUint(s, 16, 32)
	return rgb{float64(v>>16&0xff) / 255, float64(v>>8&0xff) / 255, float64(v&0xff) / 255}
}

type pdfDoc struct {
	pages    []*pdfPage
	fonts    []*pdfFont
	images   []*pdfImage
	outlines []pdfOutline
	title    string
	author   string
	subject  string
	created  time.Time
}

type pdfFont struct {
	tt   *ttFont
	res  string
	used map[uint16]rune
}

type pdfOutline struct {
	title string
	page  *pdfPage
	y     float64 // PDF 坐标
}

type pdfLink struct {
	x1, y1, x2, y2 float64
	uri            string
	dest           *pdfPage
	destY          float64
}

type pdfPage struct {
	bg, fg bytes.Buffer
	links  []pdfLink
	num    int // 从 1 开始，assemble 时设置
}

type pdfImage struct {
	res        string
	w, h       int
	data       []byte
	filter     string // DCTDecode / FlateDecode
	colorSpace string
	smask      []byte // 已压缩的透明度通道
}

func newPDFDoc() *pdfDoc { return &pdfDoc{created: time.Now()} }

func (d *pdfDoc) addFont(tt *ttFont) *pdfFont {
	f := &pdfFont{tt: tt, res: "F" + strconv.Itoa(len(d.fonts)+1), used: map[uint16]rune{}}
	d.fonts = append(d.fonts, f)
	return f
}

func (d *pdfDoc) addPage() *pdfPage {
	p := &pdfPage{}
	d.pages = append(d.pages, p)
	return p
}

func (d *pdfDoc) addImage(img *pdfImage) *pdfImage {
	img.res = "Im" + strconv.Itoa(len(d.images)+1)
	d.images = append(d.images, img)
	return img
}

// ---------- 绘图（坐标为 PDF 坐标：原点左下角，单位 pt） ----------

func num(f float64) string {
	s := strconv.FormatFloat(f, 'f', 2, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "-0" || s == "" {
		return "0"
	}
	return s
}

func (c rgb) fill() string   { return num(c[0]) + " " + num(c[1]) + " " + num(c[2]) + " rg\n" }
func (c rgb) stroke() string { return num(c[0]) + " " + num(c[1]) + " " + num(c[2]) + " RG\n" }

// text 输出一段同字体、同字号的文字。skew 用于模拟斜体。
func (p *pdfPage) text(buf *bytes.Buffer, f *pdfFont, size, x, y float64, s string, c rgb, skew bool) {
	if s == "" {
		return
	}
	var hex strings.Builder
	for _, r := range s {
		g, ok := f.tt.glyph(r)
		if ok {
			if f.used[g] == 0 {
				f.used[g] = r
			}
		} else {
			g = 0 // 字体里没有这个字，显示为方框
			if _, seen := f.used[0]; !seen {
				f.used[0] = 0
			}
		}
		fmt.Fprintf(&hex, "%04X", g)
	}
	buf.WriteString("BT\n")
	buf.WriteString(c.fill())
	buf.WriteString("/" + f.res + " " + num(size) + " Tf\n")
	if skew {
		buf.WriteString("1 0 0.2 1 " + num(x) + " " + num(y) + " Tm\n")
	} else {
		buf.WriteString("1 0 0 1 " + num(x) + " " + num(y) + " Tm\n")
	}
	buf.WriteString("<" + hex.String() + "> Tj\nET\n")
}

func (p *pdfPage) rect(buf *bytes.Buffer, x, y, w, h float64, c rgb) {
	buf.WriteString(c.fill())
	buf.WriteString(num(x) + " " + num(y) + " " + num(w) + " " + num(h) + " re f\n")
}

func roundRectPath(x, y, w, h, r float64) string {
	if r > w/2 {
		r = w / 2
	}
	if r > h/2 {
		r = h / 2
	}
	k := r * 0.5523
	var b strings.Builder
	b.WriteString(num(x+r) + " " + num(y) + " m\n")
	b.WriteString(num(x+w-r) + " " + num(y) + " l\n")
	b.WriteString(num(x+w-r+k) + " " + num(y) + " " + num(x+w) + " " + num(y+r-k) + " " + num(x+w) + " " + num(y+r) + " c\n")
	b.WriteString(num(x+w) + " " + num(y+h-r) + " l\n")
	b.WriteString(num(x+w) + " " + num(y+h-r+k) + " " + num(x+w-r+k) + " " + num(y+h) + " " + num(x+w-r) + " " + num(y+h) + " c\n")
	b.WriteString(num(x+r) + " " + num(y+h) + " l\n")
	b.WriteString(num(x+r-k) + " " + num(y+h) + " " + num(x) + " " + num(y+h-r+k) + " " + num(x) + " " + num(y+h-r) + " c\n")
	b.WriteString(num(x) + " " + num(y+r) + " l\n")
	b.WriteString(num(x) + " " + num(y+r-k) + " " + num(x+r-k) + " " + num(y) + " " + num(x+r) + " " + num(y) + " c\nh\n")
	return b.String()
}

func (p *pdfPage) roundRect(buf *bytes.Buffer, x, y, w, h, r float64, fillC *rgb, strokeC *rgb, lw float64) {
	buf.WriteString("q\n")
	op := "f"
	if fillC != nil {
		buf.WriteString(fillC.fill())
	}
	if strokeC != nil {
		buf.WriteString(strokeC.stroke() + num(lw) + " w\n")
		op = "S"
		if fillC != nil {
			op = "B"
		}
	}
	buf.WriteString(roundRectPath(x, y, w, h, r) + op + "\nQ\n")
}

func (p *pdfPage) line(buf *bytes.Buffer, x1, y1, x2, y2, lw float64, c rgb, dash string) {
	buf.WriteString("q\n" + c.stroke() + num(lw) + " w\n")
	if dash != "" {
		buf.WriteString(dash + " d 1 J\n")
	}
	buf.WriteString(num(x1) + " " + num(y1) + " m " + num(x2) + " " + num(y2) + " l S\nQ\n")
}

func (p *pdfPage) image(buf *bytes.Buffer, img *pdfImage, x, y, w, h, radius float64) {
	buf.WriteString("q\n")
	if radius > 0 {
		buf.WriteString(roundRectPath(x, y, w, h, radius) + "W n\n")
	}
	buf.WriteString(num(w) + " 0 0 " + num(h) + " " + num(x) + " " + num(y) + " cm\n/" + img.res + " Do\nQ\n")
}

func (p *pdfPage) linkURI(x1, y1, x2, y2 float64, uri string) {
	if uri == "" {
		return
	}
	p.links = append(p.links, pdfLink{x1: x1, y1: y1, x2: x2, y2: y2, uri: uri})
}

func (p *pdfPage) linkPage(x1, y1, x2, y2 float64, dest *pdfPage, destY float64) {
	p.links = append(p.links, pdfLink{x1: x1, y1: y1, x2: x2, y2: y2, dest: dest, destY: destY})
}

// ---------- 序列化 ----------

func pdfString(s string) string {
	// 纯 ASCII 用字面量，其他用 UTF-16BE
	ascii := true
	for _, r := range s {
		if r >= 127 || r < 32 {
			ascii = false
			break
		}
	}
	if ascii {
		r := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`)
		return "(" + r.Replace(s) + ")"
	}
	var b strings.Builder
	b.WriteString("<FEFF")
	for _, u := range utf16.Encode([]rune(s)) {
		fmt.Fprintf(&b, "%04X", u)
	}
	b.WriteString(">")
	return b.String()
}

func flate(data []byte) []byte {
	var b bytes.Buffer
	w, _ := zlib.NewWriterLevel(&b, zlib.BestCompression)
	w.Write(data)
	w.Close()
	return b.Bytes()
}

type pdfWriter struct {
	objs [][]byte
}

func (w *pdfWriter) alloc() int {
	w.objs = append(w.objs, nil)
	return len(w.objs)
}

func (w *pdfWriter) set(id int, body string) { w.objs[id-1] = []byte(body) }

func (w *pdfWriter) stream(id int, dict string, data []byte) {
	var b bytes.Buffer
	b.WriteString("<<" + dict + " /Length " + strconv.Itoa(len(data)) + ">>\nstream\n")
	b.Write(data)
	b.WriteString("\nendstream")
	w.objs[id-1] = b.Bytes()
}

func ref(id int) string { return strconv.Itoa(id) + " 0 R" }

// Bytes 生成完整的 PDF 文件。
func (d *pdfDoc) Bytes() []byte {
	w := &pdfWriter{}
	catalog := w.alloc()
	pagesID := w.alloc()
	resID := w.alloc()

	pageIDs := make(map[*pdfPage]int, len(d.pages))
	for i, p := range d.pages {
		p.num = i + 1
		pageIDs[p] = w.alloc()
	}

	// 字体
	var fontRes strings.Builder
	for _, f := range d.fonts {
		if len(f.used) == 0 {
			continue
		}
		id := d.writeFont(w, f)
		fontRes.WriteString("/" + f.res + " " + ref(id) + " ")
	}
	// 图片
	var imgRes strings.Builder
	for _, img := range d.images {
		id := w.alloc()
		dict := fmt.Sprintf(" /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /%s /BitsPerComponent 8 /Filter /%s",
			img.w, img.h, img.colorSpace, img.filter)
		if img.smask != nil {
			sm := w.alloc()
			w.stream(sm, fmt.Sprintf(" /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode", img.w, img.h), img.smask)
			dict += " /SMask " + ref(sm)
		}
		w.stream(id, dict, img.data)
		imgRes.WriteString("/" + img.res + " " + ref(id) + " ")
	}
	w.set(resID, "<< /ProcSet [/PDF /Text /ImageB /ImageC] /Font << "+fontRes.String()+">> /XObject << "+imgRes.String()+">> >>")

	// 页面
	var kids strings.Builder
	for _, p := range d.pages {
		cid := w.alloc()
		content := append(append([]byte{}, p.bg.Bytes()...), p.fg.Bytes()...)
		w.stream(cid, " /Filter /FlateDecode", flate(content))
		var annots strings.Builder
		for _, l := range p.links {
			rect := "[" + num(l.x1) + " " + num(l.y1) + " " + num(l.x2) + " " + num(l.y2) + "]"
			if l.dest != nil {
				annots.WriteString("<< /Type /Annot /Subtype /Link /Border [0 0 0] /Rect " + rect +
					" /Dest [" + ref(pageIDs[l.dest]) + " /XYZ 0 " + num(l.destY) + " null] >> ")
			} else {
				annots.WriteString("<< /Type /Annot /Subtype /Link /Border [0 0 0] /Rect " + rect +
					" /A << /S /URI /URI " + pdfString(l.uri) + " >> >> ")
			}
		}
		dict := "<< /Type /Page /Parent " + ref(pagesID) + " /MediaBox [0 0 " + num(a4W) + " " + num(a4H) + "] /Resources " + ref(resID) + " /Contents " + ref(cid)
		if annots.Len() > 0 {
			dict += " /Annots [" + annots.String() + "]"
		}
		w.set(pageIDs[p], dict+" >>")
		kids.WriteString(ref(pageIDs[p]) + " ")
	}
	w.set(pagesID, "<< /Type /Pages /Kids ["+kids.String()+"] /Count "+strconv.Itoa(len(d.pages))+" >>")

	// 书签
	cat := "<< /Type /Catalog /Pages " + ref(pagesID) + " /ViewerPreferences << /DisplayDocTitle true >> /Lang (zh-CN)"
	if len(d.outlines) > 0 {
		root := w.alloc()
		ids := make([]int, len(d.outlines))
		for i := range d.outlines {
			ids[i] = w.alloc()
		}
		for i, o := range d.outlines {
			s := "<< /Title " + pdfString(o.title) + " /Parent " + ref(root) +
				" /Dest [" + ref(pageIDs[o.page]) + " /XYZ 0 " + num(o.y) + " null]"
			if i > 0 {
				s += " /Prev " + ref(ids[i-1])
			}
			if i < len(ids)-1 {
				s += " /Next " + ref(ids[i+1])
			}
			w.set(ids[i], s+" >>")
		}
		w.set(root, "<< /Type /Outlines /First "+ref(ids[0])+" /Last "+ref(ids[len(ids)-1])+" /Count "+strconv.Itoa(len(ids))+" >>")
		cat += " /Outlines " + ref(root) + " /PageMode /UseOutlines"
	}
	w.set(catalog, cat+" >>")

	info := w.alloc()
	_, off := d.created.Zone()
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	date := fmt.Sprintf("D:%s%s%02d'%02d'", d.created.Format("20060102150405"), sign, off/3600, off%3600/60)
	w.set(info, "<< /Title "+pdfString(d.title)+" /Author "+pdfString(d.author)+" /Subject "+pdfString(d.subject)+
		" /Creator (GoBlog) /Producer (GoBlog) /CreationDate ("+date+") /ModDate ("+date+") >>")

	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, len(w.objs))
	for i, o := range w.objs {
		offsets[i] = out.Len()
		out.WriteString(strconv.Itoa(i+1) + " 0 obj\n")
		out.Write(o)
		out.WriteString("\nendobj\n")
	}
	xref := out.Len()
	out.WriteString("xref\n0 " + strconv.Itoa(len(w.objs)+1) + "\n0000000000 65535 f \n")
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	sum := md5.Sum(out.Bytes()[:min(out.Len(), 4096)])
	id := fmt.Sprintf("%X", sum)
	out.WriteString("trailer\n<< /Size " + strconv.Itoa(len(w.objs)+1) + " /Root " + ref(catalog) + " /Info " + ref(info) +
		" /ID [<" + id + "> <" + id + ">] >>\nstartxref\n" + strconv.Itoa(xref) + "\n%%EOF\n")
	return out.Bytes()
}

func (d *pdfDoc) writeFont(w *pdfWriter, f *pdfFont) int {
	gids := make([]int, 0, len(f.used))
	usedSet := make(map[uint16]bool, len(f.used))
	for g := range f.used {
		gids = append(gids, int(g))
		usedSet[g] = true
	}
	sort.Ints(gids)
	// 子集标签：6 个大写字母，由字形集合决定
	h := md5.New()
	for _, g := range gids {
		h.Write([]byte{byte(g >> 8), byte(g)})
	}
	h.Write([]byte(f.res))
	sum := h.Sum(nil)
	tag := make([]byte, 6)
	for i := range tag {
		tag[i] = 'A' + sum[i]%26
	}
	base := string(tag) + "+" + f.tt.name

	fileID := w.alloc()
	raw := f.tt.subset(usedSet)
	w.stream(fileID, " /Length1 "+strconv.Itoa(len(raw))+" /Filter /FlateDecode", flate(raw))

	sc := func(v int) string { return strconv.Itoa(v * 1000 / f.tt.unitsPerEm) }
	descID := w.alloc()
	w.set(descID, "<< /Type /FontDescriptor /FontName /"+base+" /Flags 4 /FontBBox ["+
		sc(f.tt.bbox[0])+" "+sc(f.tt.bbox[1])+" "+sc(f.tt.bbox[2])+" "+sc(f.tt.bbox[3])+"] /ItalicAngle 0 /Ascent "+
		sc(f.tt.ascent)+" /Descent "+sc(f.tt.descent)+" /CapHeight "+sc(f.tt.capHeight)+" /StemV 80 /FontFile2 "+ref(fileID)+" >>")

	var wArr strings.Builder
	for i := 0; i < len(gids); {
		j := i
		for j+1 < len(gids) && gids[j+1] == gids[j]+1 {
			j++
		}
		wArr.WriteString(strconv.Itoa(gids[i]) + " [")
		for k := i; k <= j; k++ {
			wArr.WriteString(strconv.Itoa(int(f.tt.width(uint16(gids[k])) + 0.5)))
			if k < j {
				wArr.WriteString(" ")
			}
		}
		wArr.WriteString("] ")
		i = j + 1
	}
	cidID := w.alloc()
	w.set(cidID, "<< /Type /Font /Subtype /CIDFontType2 /BaseFont /"+base+
		" /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /FontDescriptor "+ref(descID)+
		" /DW 1000 /W ["+wArr.String()+"] /CIDToGIDMap /Identity >>")

	// ToUnicode：复制、搜索文字时用
	var cm strings.Builder
	cm.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	var pairs []string
	for _, g := range gids {
		r := f.used[uint16(g)]
		if r == 0 {
			continue
		}
		var u strings.Builder
		for _, c := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&u, "%04X", c)
		}
		pairs = append(pairs, fmt.Sprintf("<%04X> <%s>", g, u.String()))
	}
	for i := 0; i < len(pairs); i += 100 {
		end := min(i+100, len(pairs))
		cm.WriteString(strconv.Itoa(end-i) + " beginbfchar\n" + strings.Join(pairs[i:end], "\n") + "\nendbfchar\n")
	}
	cm.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
	tuID := w.alloc()
	w.stream(tuID, " /Filter /FlateDecode", flate([]byte(cm.String())))

	id := w.alloc()
	w.set(id, "<< /Type /Font /Subtype /Type0 /BaseFont /"+base+" /Encoding /Identity-H /DescendantFonts ["+ref(cidID)+"] /ToUnicode "+ref(tuID)+" >>")
	return id
}
