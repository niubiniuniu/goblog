package main

import (
	"html"
	"strings"
)

// hnode 是一个很小的 HTML 树，只用来把本程序自己渲染出的文章 HTML 排成 PDF。
type hnode struct {
	tag  string // 文本节点为空
	attr map[string]string
	kids []*hnode
	text string
}

func (n *hnode) class(c string) bool {
	for _, f := range strings.Fields(n.attr["class"]) {
		if f == c {
			return true
		}
	}
	return false
}

// textContent 返回节点内的全部文字。
func (n *hnode) textContent() string {
	if n.tag == "" {
		return n.text
	}
	var b strings.Builder
	for _, k := range n.kids {
		b.WriteString(k.textContent())
	}
	return b.String()
}

func (n *hnode) find(pred func(*hnode) bool) *hnode {
	for _, k := range n.kids {
		if pred(k) {
			return k
		}
		if f := k.find(pred); f != nil {
			return f
		}
	}
	return nil
}

var voidTags = map[string]bool{"br": true, "hr": true, "img": true, "input": true, "meta": true, "link": true, "wbr": true, "source": true, "col": true}

// parseHTML 解析 HTML 片段。容错：多余的结束标签忽略，未闭合的标签在末尾自动闭合；
// svg、script、style 整段跳过。
func parseHTML(s string) *hnode {
	root := &hnode{tag: "#root"}
	stack := []*hnode{root}
	top := func() *hnode { return stack[len(stack)-1] }
	addText := func(t string) {
		if t == "" {
			return
		}
		t = html.UnescapeString(t)
		p := top()
		if n := len(p.kids); n > 0 && p.kids[n-1].tag == "" {
			p.kids[n-1].text += t
			return
		}
		p.kids = append(p.kids, &hnode{text: t})
	}
	i := 0
	for i < len(s) {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			addText(s[i:])
			break
		}
		addText(s[i : i+lt])
		i += lt
		if strings.HasPrefix(s[i:], "<!--") {
			end := strings.Index(s[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		gt := strings.IndexByte(s[i:], '>')
		if gt < 0 {
			addText(s[i:])
			break
		}
		raw := s[i+1 : i+gt]
		i += gt + 1
		if strings.HasPrefix(raw, "/") {
			name := strings.ToLower(strings.TrimSpace(raw[1:]))
			for j := len(stack) - 1; j > 0; j-- {
				if stack[j].tag == name {
					stack = stack[:j]
					break
				}
			}
			continue
		}
		if strings.HasPrefix(raw, "!") || strings.HasPrefix(raw, "?") {
			continue
		}
		selfClose := strings.HasSuffix(raw, "/")
		raw = strings.TrimSuffix(raw, "/")
		name, attrs := parseTag(raw)
		if name == "" {
			continue
		}
		if name == "svg" || name == "script" || name == "style" {
			if selfClose {
				continue
			}
			end := strings.Index(strings.ToLower(s[i:]), "</"+name+">")
			if end < 0 {
				break
			}
			i += end + len(name) + 3
			continue
		}
		n := &hnode{tag: name, attr: attrs}
		top().kids = append(top().kids, n)
		if !voidTags[name] && !selfClose {
			stack = append(stack, n)
		}
	}
	return root
}

func parseTag(raw string) (string, map[string]string) {
	raw = strings.TrimSpace(raw)
	end := strings.IndexAny(raw, " \t\n\r")
	if end < 0 {
		return strings.ToLower(raw), map[string]string{}
	}
	name := strings.ToLower(raw[:end])
	attrs := map[string]string{}
	r := raw[end:]
	for {
		r = strings.TrimLeft(r, " \t\n\r")
		if r == "" {
			break
		}
		k := strings.IndexAny(r, "= \t\n\r")
		if k < 0 {
			attrs[strings.ToLower(r)] = ""
			break
		}
		key := strings.ToLower(r[:k])
		r = strings.TrimLeft(r[k:], " \t\n\r")
		if !strings.HasPrefix(r, "=") {
			attrs[key] = ""
			continue
		}
		r = strings.TrimLeft(r[1:], " \t\n\r")
		var val string
		if r != "" && (r[0] == '"' || r[0] == '\'') {
			q := r[0]
			e := strings.IndexByte(r[1:], q)
			if e < 0 {
				val, r = r[1:], ""
			} else {
				val, r = r[1:1+e], r[2+e:]
			}
		} else {
			e := strings.IndexAny(r, " \t\n\r")
			if e < 0 {
				val, r = r, ""
			} else {
				val, r = r[:e], r[e:]
			}
		}
		attrs[key] = html.UnescapeString(val)
	}
	return name, attrs
}
