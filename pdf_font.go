package main

import (
	"bytes"
	"compress/gzip"
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
)

// 导出 PDF 用的内置字体：思源黑体（Noto Sans CJK SC）常用字子集 + DejaVu Sans Mono。
// 生成方法见 tools/mkfont.py，许可见 fonts/LICENSE-*.txt。
//
//go:embed fonts/*.ttf.gz
var fontFS embed.FS

// ttFont 是解析后的 TrueType 字体，只读，可在多个导出任务间共享。
type ttFont struct {
	name       string // PostScript 名
	data       []byte
	tables     map[string][]byte
	unitsPerEm int
	ascent     int
	descent    int
	capHeight  int
	bbox       [4]int
	numGlyphs  int
	advance    []uint16 // 每个字形的前进宽度（字体单位）
	lsb        []int16  // 左边距；子集里必须保留，否则部分阅读器会把字形画偏
	loca       []uint32
	cmap       map[rune]uint16
}

var (
	pdfFontsOnce sync.Once
	builtinFonts struct{ regular, bold, mono *ttFont }
	pdfFontsErr  error
)

// loadPDFFonts 第一次导出时解压并解析内置字体（约 0.3 秒），之后复用。
func loadPDFFonts() (regular, bold, mono *ttFont, err error) {
	pdfFontsOnce.Do(func() {
		load := func(name string) *ttFont {
			if pdfFontsErr != nil {
				return nil
			}
			f, err := fontFS.Open("fonts/" + name)
			if err != nil {
				pdfFontsErr = err
				return nil
			}
			defer f.Close()
			zr, err := gzip.NewReader(f)
			if err != nil {
				pdfFontsErr = err
				return nil
			}
			data, err := io.ReadAll(zr)
			if err != nil {
				pdfFontsErr = err
				return nil
			}
			ft, err := parseTTF(data)
			if err != nil {
				pdfFontsErr = fmt.Errorf("解析字体 %s: %w", name, err)
				return nil
			}
			return ft
		}
		builtinFonts.regular = load("NotoSansSC-Regular.ttf.gz")
		builtinFonts.bold = load("NotoSansSC-Bold.ttf.gz")
		builtinFonts.mono = load("DejaVuSansMono.ttf.gz")
	})
	return builtinFonts.regular, builtinFonts.bold, builtinFonts.mono, pdfFontsErr
}

var errBadFont = errors.New("字体文件格式不正确")

func parseTTF(data []byte) (*ttFont, error) {
	if len(data) < 12 {
		return nil, errBadFont
	}
	if v := binary.BigEndian.Uint32(data); v != 0x00010000 && v != 0x74727565 {
		return nil, fmt.Errorf("%w：不是 TrueType 轮廓", errBadFont)
	}
	n := int(binary.BigEndian.Uint16(data[4:]))
	f := &ttFont{data: data, tables: map[string][]byte{}}
	for i := 0; i < n; i++ {
		rec := 12 + 16*i
		if rec+16 > len(data) {
			return nil, errBadFont
		}
		tag := string(data[rec : rec+4])
		off := int(binary.BigEndian.Uint32(data[rec+8:]))
		ln := int(binary.BigEndian.Uint32(data[rec+12:]))
		if off < 0 || ln < 0 || off+ln > len(data) {
			return nil, errBadFont
		}
		f.tables[tag] = data[off : off+ln]
	}
	for _, t := range []string{"head", "hhea", "maxp", "hmtx", "loca", "glyf", "cmap"} {
		if f.tables[t] == nil {
			return nil, fmt.Errorf("%w：缺少 %s 表", errBadFont, t)
		}
	}
	u16 := func(b []byte, o int) int { return int(binary.BigEndian.Uint16(b[o:])) }
	i16 := func(b []byte, o int) int { return int(int16(binary.BigEndian.Uint16(b[o:]))) }

	head := f.tables["head"]
	if len(head) < 54 {
		return nil, errBadFont
	}
	f.unitsPerEm = u16(head, 18)
	f.bbox = [4]int{i16(head, 36), i16(head, 38), i16(head, 40), i16(head, 42)}
	longLoca := i16(head, 50) == 1

	f.numGlyphs = u16(f.tables["maxp"], 4)
	hhea := f.tables["hhea"]
	f.ascent, f.descent = i16(hhea, 4), i16(hhea, 6)
	nh := u16(hhea, 34)
	hmtx := f.tables["hmtx"]
	if nh == 0 || len(hmtx) < nh*4 {
		return nil, errBadFont
	}
	f.advance = make([]uint16, f.numGlyphs)
	f.lsb = make([]int16, f.numGlyphs)
	for g := 0; g < f.numGlyphs; g++ {
		if g < nh {
			f.advance[g] = binary.BigEndian.Uint16(hmtx[g*4:])
			f.lsb[g] = int16(binary.BigEndian.Uint16(hmtx[g*4+2:]))
		} else {
			f.advance[g] = f.advance[nh-1]
			if o := nh*4 + (g-nh)*2; o+2 <= len(hmtx) {
				f.lsb[g] = int16(binary.BigEndian.Uint16(hmtx[o:]))
			}
		}
	}

	loca := f.tables["loca"]
	f.loca = make([]uint32, f.numGlyphs+1)
	for g := 0; g <= f.numGlyphs; g++ {
		if longLoca {
			if len(loca) < g*4+4 {
				return nil, errBadFont
			}
			f.loca[g] = binary.BigEndian.Uint32(loca[g*4:])
		} else {
			if len(loca) < g*2+2 {
				return nil, errBadFont
			}
			f.loca[g] = uint32(binary.BigEndian.Uint16(loca[g*2:])) * 2
		}
	}

	f.capHeight = f.ascent * 7 / 10
	if os2 := f.tables["OS/2"]; len(os2) >= 90 && u16(os2, 0) >= 2 {
		f.capHeight = i16(os2, 88)
	}
	f.name = "Font"
	if nm := f.tables["name"]; nm != nil {
		if s := ttName(nm, 6); s != "" {
			f.name = s
		}
	}
	cm, err := parseCmap(f.tables["cmap"])
	if err != nil {
		return nil, err
	}
	f.cmap = cm
	return f, nil
}

// ttName 读 name 表里的 ASCII/UTF-16 名称。
func ttName(nm []byte, id int) string {
	if len(nm) < 6 {
		return ""
	}
	count := int(binary.BigEndian.Uint16(nm[2:]))
	strOff := int(binary.BigEndian.Uint16(nm[4:]))
	for i := 0; i < count; i++ {
		r := 6 + 12*i
		if r+12 > len(nm) {
			break
		}
		pid := binary.BigEndian.Uint16(nm[r:])
		nid := int(binary.BigEndian.Uint16(nm[r+6:]))
		ln := int(binary.BigEndian.Uint16(nm[r+8:]))
		off := strOff + int(binary.BigEndian.Uint16(nm[r+10:]))
		if nid != id || off+ln > len(nm) {
			continue
		}
		raw := nm[off : off+ln]
		var out []byte
		if pid == 3 || pid == 0 {
			for j := 0; j+1 < len(raw); j += 2 {
				out = append(out, raw[j+1])
			}
		} else {
			out = raw
		}
		clean := bytes.Map(func(r rune) rune {
			if r > 32 && r < 127 && r != '(' && r != ')' && r != '/' && r != '[' && r != ']' && r != '<' && r != '>' && r != '%' {
				return r
			}
			return -1
		}, out)
		if len(clean) > 0 {
			return string(clean)
		}
	}
	return ""
}

func parseCmap(cm []byte) (map[rune]uint16, error) {
	if len(cm) < 4 {
		return nil, errBadFont
	}
	n := int(binary.BigEndian.Uint16(cm[2:]))
	best, bestScore := -1, -1
	for i := 0; i < n; i++ {
		r := 4 + 8*i
		if r+8 > len(cm) {
			break
		}
		pid, eid := binary.BigEndian.Uint16(cm[r:]), binary.BigEndian.Uint16(cm[r+2:])
		off := int(binary.BigEndian.Uint32(cm[r+4:]))
		if off+2 > len(cm) {
			continue
		}
		format := binary.BigEndian.Uint16(cm[off:])
		score := -1
		switch {
		case format == 12 && (pid == 3 && eid == 10 || pid == 0):
			score = 3
		case format == 4 && (pid == 3 && eid == 1 || pid == 0):
			score = 2
		}
		if score > bestScore {
			best, bestScore = off, score
		}
	}
	if best < 0 {
		return nil, fmt.Errorf("%w：没有 Unicode 字符映射", errBadFont)
	}
	m := map[rune]uint16{}
	t := cm[best:]
	switch binary.BigEndian.Uint16(t) {
	case 4:
		if len(t) < 14 {
			return nil, errBadFont
		}
		segX2 := int(binary.BigEndian.Uint16(t[6:]))
		need := 16 + segX2*4
		if len(t) < need {
			return nil, errBadFont
		}
		ends, starts := t[14:], t[16+segX2:]
		deltas, ranges := t[16+segX2*2:], t[16+segX2*3:]
		for s := 0; s < segX2/2; s++ {
			end := int(binary.BigEndian.Uint16(ends[s*2:]))
			start := int(binary.BigEndian.Uint16(starts[s*2:]))
			delta := int(binary.BigEndian.Uint16(deltas[s*2:]))
			ro := int(binary.BigEndian.Uint16(ranges[s*2:]))
			for c := start; c <= end && c != 0xFFFF; c++ {
				var g int
				if ro == 0 {
					g = (c + delta) & 0xFFFF
				} else {
					p := 16 + segX2*3 + s*2 + ro + (c-start)*2
					if p+2 > len(t) {
						continue
					}
					g = int(binary.BigEndian.Uint16(t[p:]))
					if g != 0 {
						g = (g + delta) & 0xFFFF
					}
				}
				if g != 0 {
					m[rune(c)] = uint16(g)
				}
			}
		}
	case 12:
		if len(t) < 16 {
			return nil, errBadFont
		}
		groups := int(binary.BigEndian.Uint32(t[12:]))
		if len(t) < 16+groups*12 {
			return nil, errBadFont
		}
		for i := 0; i < groups; i++ {
			g := t[16+i*12:]
			start, end := binary.BigEndian.Uint32(g), binary.BigEndian.Uint32(g[4:])
			gid := binary.BigEndian.Uint32(g[8:])
			if end < start || end-start > 0x10FFFF {
				continue
			}
			for c := start; c <= end; c++ {
				m[rune(c)] = uint16(gid + (c - start))
			}
		}
	}
	return m, nil
}

// glyph 返回字符的字形号和是否存在。
func (f *ttFont) glyph(r rune) (uint16, bool) {
	g, ok := f.cmap[r]
	return g, ok
}

// width 返回字形宽度（千分之一 em）。
func (f *ttFont) width(g uint16) float64 {
	if int(g) >= len(f.advance) {
		return 0
	}
	return float64(f.advance[g]) * 1000 / float64(f.unitsPerEm)
}

func (f *ttFont) glyphData(g uint16) []byte {
	if int(g) >= f.numGlyphs {
		return nil
	}
	a, b := f.loca[g], f.loca[g+1]
	glyf := f.tables["glyf"]
	if b <= a || int(b) > len(glyf) {
		return nil
	}
	return glyf[a:b]
}

// subset 生成只含指定字形的字体文件，字形编号保持不变（PDF 里用 Identity 映射）。
func (f *ttFont) subset(used map[uint16]bool) []byte {
	keep := map[uint16]bool{0: true}
	var add func(g uint16, depth int)
	add = func(g uint16, depth int) {
		if keep[g] && g != 0 || depth > 8 {
			return
		}
		keep[g] = true
		d := f.glyphData(g)
		if len(d) < 10 || int16(binary.BigEndian.Uint16(d)) >= 0 {
			return
		}
		// 复合字形：把组件也带上
		p := 10
		for p+4 <= len(d) {
			flags := binary.BigEndian.Uint16(d[p:])
			comp := binary.BigEndian.Uint16(d[p+2:])
			add(comp, depth+1)
			p += 4
			if flags&0x0001 != 0 {
				p += 4
			} else {
				p += 2
			}
			switch {
			case flags&0x0008 != 0:
				p += 2
			case flags&0x0040 != 0:
				p += 4
			case flags&0x0080 != 0:
				p += 8
			}
			if flags&0x0020 == 0 {
				break
			}
		}
	}
	for g := range used {
		add(g, 0)
	}

	var glyf bytes.Buffer
	loca := make([]byte, (f.numGlyphs+1)*4)
	for g := 0; g < f.numGlyphs; g++ {
		binary.BigEndian.PutUint32(loca[g*4:], uint32(glyf.Len()))
		if keep[uint16(g)] {
			glyf.Write(f.glyphData(uint16(g)))
			for glyf.Len()%4 != 0 {
				glyf.WriteByte(0)
			}
		}
	}
	binary.BigEndian.PutUint32(loca[f.numGlyphs*4:], uint32(glyf.Len()))

	head := append([]byte(nil), f.tables["head"]...)
	binary.BigEndian.PutUint32(head[8:], 0)  // checkSumAdjustment 稍后填
	binary.BigEndian.PutUint16(head[50:], 1) // 长 loca
	hhea := append([]byte(nil), f.tables["hhea"]...)
	binary.BigEndian.PutUint16(hhea[34:], uint16(f.numGlyphs))
	hmtx := make([]byte, f.numGlyphs*4)
	for g := 0; g < f.numGlyphs; g++ {
		if keep[uint16(g)] {
			binary.BigEndian.PutUint16(hmtx[g*4:], f.advance[g])
			binary.BigEndian.PutUint16(hmtx[g*4+2:], uint16(f.lsb[g]))
		}
	}
	maxp := f.tables["maxp"]

	tables := map[string][]byte{"head": head, "hhea": hhea, "hmtx": hmtx, "loca": loca, "glyf": glyf.Bytes(), "maxp": maxp}
	for _, t := range []string{"cvt ", "fpgm", "prep"} {
		if d := f.tables[t]; d != nil {
			tables[t] = d
		}
	}
	return buildSFNT(tables)
}

func buildSFNT(tables map[string][]byte) []byte {
	tags := make([]string, 0, len(tables))
	for t := range tables {
		tags = append(tags, t)
	}
	sort.Strings(tags)
	n := len(tags)
	es := 0
	for 1<<(es+1) <= n {
		es++
	}
	var out bytes.Buffer
	hdr := make([]byte, 12)
	binary.BigEndian.PutUint32(hdr, 0x00010000)
	binary.BigEndian.PutUint16(hdr[4:], uint16(n))
	binary.BigEndian.PutUint16(hdr[6:], uint16(16<<es))
	binary.BigEndian.PutUint16(hdr[8:], uint16(es))
	binary.BigEndian.PutUint16(hdr[10:], uint16(n*16-(16<<es)))
	out.Write(hdr)
	off := 12 + 16*n
	dir := make([]byte, 16*n)
	headOff := 0
	for i, t := range tags {
		d := tables[t]
		copy(dir[i*16:], t)
		binary.BigEndian.PutUint32(dir[i*16+4:], ttChecksum(d))
		binary.BigEndian.PutUint32(dir[i*16+8:], uint32(off))
		binary.BigEndian.PutUint32(dir[i*16+12:], uint32(len(d)))
		if t == "head" {
			headOff = off
		}
		off += (len(d) + 3) &^ 3
	}
	out.Write(dir)
	for _, t := range tags {
		d := tables[t]
		out.Write(d)
		for i := len(d); i%4 != 0; i++ {
			out.WriteByte(0)
		}
	}
	b := out.Bytes()
	if headOff > 0 {
		binary.BigEndian.PutUint32(b[headOff+8:], 0xB1B0AFBA-ttChecksum(b))
	}
	return b
}

func ttChecksum(d []byte) uint32 {
	var sum uint32
	for i := 0; i < len(d); i += 4 {
		var w [4]byte
		copy(w[:], d[i:])
		sum += binary.BigEndian.Uint32(w[:])
	}
	return sum
}
