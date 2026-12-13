package main

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
)

// buildExportPDF 把导出数据排成 A4 PDF：封面、带页码的目录、每篇另起一页、页眉页脚、书签。
func buildExportPDF(d *ExportData, base, uploadDir string) ([]byte, error) {
	reg, bold, mono, err := loadPDFFonts()
	if err != nil {
		return nil, err
	}
	doc := newPDFDoc()
	doc.created = d.Exported
	doc.title = d.DocTitle
	doc.author = d.Site.Author
	doc.subject = d.Site.Title
	fonts := &pdfFonts{regular: doc.addFont(reg), bold: doc.addFont(bold), mono: doc.addFont(mono)}
	fl := &pdfFlow{d: doc, fonts: fonts, top: pgTop, bottom: pgBottom, base: strings.TrimRight(base, "/"),
		uploadDir: uploadDir, images: map[string]*pdfImage{}, imageDims: map[string][2]int{}}
	x, w := pgMarginX, a4W-pgMarginX*2

	// 1. 正文。先排正文才知道每篇从第几页开始，目录要用。
	type artStart struct {
		page  *pdfPage
		title string
	}
	var starts []artStart
	for i, p := range d.Posts {
		fl.onNewPage = nil
		fl.newPage()
		starts = append(starts, artStart{fl.page, p.Title})
		title := p.Title
		fl.onNewPage = func(pg *pdfPage) { runningHeader(fonts, pg, d.Site.Title, title) }
		articleHeader(fl, p, i+1, !d.Single, x, w)
		root := parseHTML(p.Post.HTML)
		fl.blocks(root.kids, x, w, bctx{color: cInk})
	}
	body := doc.pages
	doc.pages = nil

	// 2. 封面
	if d.Cover {
		drawCover(fl, d)
	}
	// 3. 目录：先量出需要几页，再画（页码要加上封面和目录本身的页数）
	if d.TOC && len(d.Posts) > 1 {
		pageOf := map[*pdfPage]int{}
		for i, p := range body {
			pageOf[p] = i
		}
		type tocRow struct {
			lines []pline
			h     float64
			dest  *pdfPage
		}
		numW, pnW := 30.0, 34.0
		titleW := w - numW - pnW - 24
		st := &pstyle{size: 10.5, color: cInk}
		var rows []tocRow
		for _, a := range starts {
			var rs []rch
			for _, r := range a.title {
				rs = append(rs, rch{r, st})
			}
			ls := breakLines(fonts.makeUnits(rs, false), titleW, 1.5, 10.5)
			h := 14.0
			for _, l := range ls {
				h += l.h
			}
			rows = append(rows, tocRow{lines: ls, h: h, dest: a.page})
		}
		firstTop := pgTop + 56
		avail := a4H - pgBottom
		pagesNeeded, y := 1, firstTop
		for _, r := range rows {
			if y+r.h > avail {
				pagesNeeded++
				y = pgTop
			}
			y += r.h
		}
		offset := len(doc.pages) + pagesNeeded
		pg := doc.addPage()
		pg.text(&pg.fg, fonts.bold, 20, x, a4H-pgTop-20, "目录", cInk, false)
		y = firstTop
		for i, r := range rows {
			if y+r.h > avail {
				pg = doc.addPage()
				y = pgTop
			}
			top := y
			y += 7
			n := strconv.Itoa(i + 1)
			first := r.lines[0]
			base := y + (first.h-first.maxSize)/2 + first.maxSize*0.88
			pg.text(&pg.fg, fonts.bold, 10.5, x, a4H-base, n, cPrimary, false)
			lastBase, lastW := base, 0.0
			for _, ln := range r.lines {
				b := y + (ln.h-ln.maxSize)/2 + ln.maxSize*0.88
				for _, it := range ln.items {
					pg.text(&pg.fg, it.font, it.size, x+numW+it.x, a4H-b, it.text, cInk, false)
				}
				lastBase, lastW = b, ln.w
				y += ln.h
			}
			pn := strconv.Itoa(offset + pageOf[r.dest] + 1)
			pw := fonts.measure(fonts.regular, pn, 10)
			pg.text(&pg.fg, fonts.regular, 10, x+w-pw, a4H-lastBase, pn, cMuted, false)
			lx1, lx2 := x+numW+lastW+8, x+w-pw-8
			if lx2 > lx1 {
				pg.line(&pg.fg, lx1, a4H-lastBase, lx2, a4H-lastBase, 0.9, cFaint, "[0.1 2.6] 0")
			}
			y = top + r.h
			pg.line(&pg.fg, x, a4H-y, x+w, a4H-y, 0.5, cLine, "")
			pg.linkPage(x, a4H-y, x+w, a4H-top, r.dest, a4H)
		}
	}
	doc.pages = append(doc.pages, body...)

	// 4. 页脚页码、书签
	total := len(doc.pages)
	for i, p := range doc.pages {
		if d.Cover && i == 0 {
			continue
		}
		s := strconv.Itoa(i+1) + " / " + strconv.Itoa(total)
		sw := fonts.measure(fonts.regular, s, 8.5)
		p.text(&p.fg, fonts.regular, 8.5, (a4W-sw)/2, 34, s, cFaint, false)
	}
	for _, a := range starts {
		doc.outlines = append(doc.outlines, pdfOutline{title: a.title, page: a.page, y: a4H})
	}
	return doc.Bytes(), nil
}

// runningHeader 正文续页的页眉：左边站名，右边文章标题。
func runningHeader(fonts *pdfFonts, p *pdfPage, site, title string) {
	x, w := pgMarginX, a4W-pgMarginX*2
	y := a4H - 40
	p.text(&p.fg, fonts.regular, 8, x, y, site, cFaint, false)
	sw := fonts.measure(fonts.regular, site, 8)
	maxW := w - sw - 30
	t := title
	if fonts.measure(fonts.regular, t, 8) > maxW {
		rs := []rune(t)
		for len(rs) > 1 && fonts.measure(fonts.regular, string(rs)+"…", 8) > maxW {
			rs = rs[:len(rs)-1]
		}
		t = string(rs) + "…"
	}
	tw := fonts.measure(fonts.regular, t, 8)
	p.text(&p.fg, fonts.regular, 8, x+w-tw, y, t, cFaint, false)
	p.line(&p.fg, x, y-7, x+w, y-7, 0.5, cLine, "")
}

func articleHeader(fl *pdfFlow, p ExportPost, n int, numbered bool, x, w float64) {
	fonts := fl.fonts
	if numbered {
		fl.page.text(&fl.page.fg, fonts.bold, 9, x, a4H-fl.y-9, "第 "+strconv.Itoa(n)+" 篇", cPrimary, false)
		fl.y += 18
	}
	st := &pstyle{size: 20, bold: true, color: cInk}
	var rs []rch
	for _, r := range p.Title {
		rs = append(rs, rch{r, st})
	}
	for _, ln := range breakLines(fonts.makeUnits(rs, false), w, 1.35, 20) {
		fl.emitLine(ln, x, "", w)
	}
	fl.y += 6
	meta := &pstyle{size: 9, color: cMuted}
	draft := &pstyle{size: 9, color: hexColor("b45309"), bold: true}
	rs = rs[:0]
	add := func(s string, st *pstyle) {
		if len(rs) > 0 {
			for _, r := range "\u00a0\u00a0\u00a0\u00a0" {
				rs = append(rs, rch{r, meta})
			}
		}
		for _, r := range s {
			rs = append(rs, rch{r, st})
		}
	}
	add("发布于 "+p.CreatedAt.Local().Format("2006年1月2日 15:04"), meta)
	if p.Edited() {
		add("编辑于 "+p.EditedAt.Local().Format("2006年1月2日 15:04"), meta)
	}
	if p.CategoryName != "" {
		add(p.CategoryName, meta)
	}
	for _, t := range p.Tags {
		add("#"+t, meta)
	}
	if p.Draft {
		add("草稿", draft)
	}
	if p.Private {
		add("非公开", draft)
	}
	for _, ln := range breakLines(fonts.makeUnits(rs, false), w, 1.6, 9) {
		fl.emitLine(ln, x, "", w)
	}
	fl.y += 10
	fl.page.line(&fl.page.fg, x, a4H-fl.y, x+w, a4H-fl.y, 0.6, cLine, "")
	fl.y += 20
}

// drawCover 封面：站点标志、标题、篇数字数时间、作者和导出日期。
func drawCover(fl *pdfFlow, d *ExportData) *pdfPage {
	fonts := fl.fonts
	p := fl.d.addPage()
	x, w := pgMarginX, a4W-pgMarginX*2
	// 标志
	ly := a4H - 72 - 40
	drawn := false
	if d.Site.Avatar != "" {
		if img, _, _ := fl.loadImage(d.Site.Avatar); img != nil {
			p.image(&p.fg, img, x, ly, 40, 40, 10)
			drawn = true
		}
	}
	if !drawn {
		p.roundRect(&p.fg, x, ly, 40, 40, 10, &cPrimary, nil, 0)
		ch, _ := utf8.DecodeRuneInString(strings.TrimSpace(d.Site.Title))
		if ch == utf8.RuneError {
			ch = 'B'
		}
		s := string(ch)
		cw := fonts.measure(fonts.bold, s, 20)
		p.text(&p.fg, fonts.bold, 20, x+(40-cw)/2, ly+13, s, cWhite, false)
	}
	p.text(&p.fg, fonts.bold, 13, x+52, ly+15, d.Site.Title, cInk2, false)

	// 标题
	title, sub := d.Site.Title, "文章合集"
	if d.Single {
		title, sub = d.Posts[0].Title, d.Posts[0].CategoryName
	}
	st := &pstyle{size: 30, bold: true, color: cInk}
	var rs []rch
	for _, r := range title {
		rs = append(rs, rch{r, st})
	}
	y := 330.0
	for _, ln := range breakLines(fonts.makeUnits(rs, false), w, 1.3, 30) {
		b := y + (ln.h-ln.maxSize)/2 + ln.maxSize*0.88
		for _, it := range ln.items {
			p.text(&p.fg, it.font, it.size, x+it.x, a4H-b, it.text, cInk, false)
		}
		y += ln.h
	}
	if sub != "" {
		y += 14
		p.rect(&p.fg, x, a4H-y-22, 3.5, 22, cPrimary)
		p.text(&p.fg, fonts.regular, 15, x+14, a4H-y-16, sub, cInk2, false)
		y += 22
	}
	// 数据
	y += 46
	type fact struct{ k, v string }
	var facts []fact
	if !d.Single {
		facts = append(facts, fact{"篇数", strconv.Itoa(len(d.Posts)) + " 篇"})
	}
	facts = append(facts, fact{"字数", "约 " + formatInt(d.Words) + " 字"})
	when := d.FirstDate.Local().Format("2006年1月2日")
	if d.FirstDate.Local().Format("20060102") != d.LastDate.Local().Format("20060102") {
		when += " 至 " + d.LastDate.Local().Format("2006年1月2日")
	}
	k := "时间"
	if d.Single {
		k = "发布"
	}
	facts = append(facts, fact{k, when})
	fx := x
	for _, f := range facts {
		p.text(&p.fg, fonts.regular, 9, fx, a4H-y, f.k, cMuted, false)
		p.text(&p.fg, fonts.bold, 12, fx, a4H-y-20, f.v, cInk, false)
		fx += fonts.measure(fonts.bold, f.v, 12) + 40
	}
	// 底部
	by := 78.0
	p.line(&p.fg, x, by+16, x+w, by+16, 0.6, cLine, "")
	var parts []string
	if d.Site.Author != "" {
		parts = append(parts, d.Site.Author)
	}
	parts = append(parts, "导出于 "+d.Exported.Local().Format("2006年1月2日"))
	if d.Site.BaseURL != "" {
		parts = append(parts, d.Site.BaseURL)
	}
	bx := x
	for _, s := range parts {
		p.text(&p.fg, fonts.regular, 9, bx, by, s, cMuted, false)
		bx += fonts.measure(fonts.regular, s, 9) + 22
	}
	return p
}

func formatInt(n int) string {
	s := strconv.Itoa(n)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// pdfPageCount 粗略统计页数（只用于日志）。
func pdfPageCount(data []byte) int {
	return bytes.Count(data, []byte("/Type /Page /Parent"))
}
