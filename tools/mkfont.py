#!/usr/bin/env python3
# 生成导出 PDF 用的内置字体（只需在更换字体时运行，编译不需要）。
# 依赖：pip install fonttools；系统里有 Noto Sans CJK（Debian: fonts-noto-cjk）和 DejaVu Sans Mono。
#   python3 tools/mkfont.py
# 生成 fonts/NotoSansSC-{Regular,Bold}.ttf.gz：GB2312 + Big5 常用字 + 常用符号，
# CFF 轮廓转换为 TrueType（glyf），程序在导出时再按实际用到的字做二次子集化。
import sys, gzip
from fontTools.ttLib import TTFont, TTCollection
from fontTools import subset
from fontTools.pens.cu2quPen import Cu2QuPen
from fontTools.pens.ttGlyphPen import TTGlyphPen
from fontTools.ttLib.tables._g_l_y_f import table__g_l_y_f
from fontTools.ttLib import newTable

def chars():
    s=set(range(0x20,0x7f))|set(range(0xa0,0x180))
    for b1 in range(0xA1,0xF8):
        for b2 in range(0xA1,0xFF):
            try: s.add(ord(bytes([b1,b2]).decode('gb2312')))
            except: pass
    for b1 in range(0xA1,0xC7):
        for b2 in list(range(0x40,0x7F))+list(range(0xA1,0xFF)):
            try: s |= {ord(c) for c in bytes([b1,b2]).decode('big5')}
            except: pass
    for a,b in [(0x2000,0x206f),(0x2100,0x218f),(0x2190,0x21ff),(0x2200,0x22ff),(0x2460,0x24ff),(0x2500,0x257f),(0x25a0,0x25ff),(0x2600,0x26ff),(0x2700,0x27bf),(0x3000,0x303f),(0x3040,0x30ff),(0x3100,0x312f),(0xff00,0xffef),(0x0370,0x03ff),(0x0400,0x04ff),(0x20a0,0x20cf)]:
        s|=set(range(a,b+1))
    return s

def build(src, idx, out, name):
    f = TTCollection(src).fonts[idx]
    # 找到 SC 字体
    opt = subset.Options(); opt.layout_features=['kern','vert','vrt2']; opt.name_IDs=['*']; opt.notdef_outline=True
    opt.hinting=False; opt.desubroutinize=True; opt.drop_tables += ['GSUB','GPOS','BASE','VORG','vmtx','vhea','GDEF']
    sub = subset.Subsetter(opt); sub.populate(unicodes=chars()); sub.subset(f)
    # CFF -> glyf
    gs = f.getGlyphSet(); order = f.getGlyphOrder()
    glyf = newTable('glyf'); glyf.glyphOrder = order; glyf.glyphs = {}
    for g in order:
        pen = TTGlyphPen(None)
        gs[g].draw(Cu2QuPen(pen, 1.0, reverse_direction=True))
        glyf.glyphs[g] = pen.glyph()
    f['glyf']=glyf; f['loca']=newTable('loca')
    del f['CFF ']
    maxp=f['maxp']; maxp.tableVersion=0x00010000
    for k in ['maxZones','maxTwilightPoints','maxStorage','maxFunctionDefs','maxInstructionDefs','maxStackElements','maxSizeOfInstructions','maxComponentElements','maxPoints','maxContours','maxCompositePoints','maxCompositeContours','maxComponentDepth']:
        setattr(maxp,k,0)
    maxp.maxZones=1
    f['head'].indexToLocFormat=1; f['head'].glyphDataFormat=0
    f.sfntVersion='\x00\x01\x00\x00'
    f['post'].formatType=3.0
    f.save(out)
    import os; print(out, os.path.getsize(out), len(order))

if __name__ == '__main__':
    import os, subprocess
    out = os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', 'fonts')
    src = '/usr/share/fonts/opentype/noto/'
    for weight in ['Regular', 'Bold']:
        ttf = '/tmp/NotoSansSC-%s.ttf' % weight
        build(src + 'NotoSansCJK-%s.ttc' % weight, 2, ttf, weight)  # 2 = Noto Sans CJK SC
        with open(ttf, 'rb') as f, gzip.open(os.path.join(out, 'NotoSansSC-%s.ttf.gz' % weight), 'wb', 9) as g:
            g.write(f.read())
    subprocess.check_call(['pyftsubset', '/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf',
        '--unicodes=U+0020-007E,U+00A0-00FF,U+2018-201D,U+2026,U+2190-2193,U+2500-257F',
        '--no-hinting', '--drop-tables+=GSUB,GPOS,GDEF,kern,FFTM', '--output-file=/tmp/mono.ttf'])
    with open('/tmp/mono.ttf', 'rb') as f, gzip.open(os.path.join(out, 'DejaVuSansMono.ttf.gz'), 'wb', 9) as g:
        g.write(f.read())
