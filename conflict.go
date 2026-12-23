package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// 同一篇文章在两个地方编辑：保存时发现打开之后别处已经改过，就先不保存，列出不同让用户选择。

// ConflictError 表示文章在编辑期间被别处改过，Current 是现在的内容。
type ConflictError struct{ Current Post }

func (e *ConflictError) Error() string { return "文章在别处修改过" }

// rev 是编辑页能改的所有内容的指纹。
func (p Post) rev() string {
	h := sha256.New()
	fmt.Fprintf(h, "%q %q %q %d %d %t %t %t %t", p.Title, normText(p.Content), p.Tags,
		p.CategoryID, p.CreatedAt.Unix(), p.Draft, p.IsPage, p.Private, p.CommentsOff)
	return hex.EncodeToString(h.Sum(nil)[:12])
}

type ConflictField struct{ Name, Theirs, Mine string }

// EditConflict 是冲突提示里显示的内容。
type EditConflict struct {
	SavedAt time.Time
	Fields  []ConflictField // 正文以外不一样的地方
	Diff    []DiffLine      // 正文：从别处保存的版本到我的版本
}

func newEditConflict(theirs, mine Post, categories map[int]string) *EditConflict {
	c := &EditConflict{SavedAt: theirs.UpdatedAt}
	if mine.CreatedAt.IsZero() {
		mine.CreatedAt = theirs.CreatedAt
	}
	add := func(name, a, b string) {
		if a == b {
			return
		}
		if a == "" {
			a = "（空）"
		}
		if b == "" {
			b = "（空）"
		}
		c.Fields = append(c.Fields, ConflictField{name, a, b})
	}
	pick := func(on bool, yes, no string) string {
		if on {
			return yes
		}
		return no
	}
	cat := func(id int) string {
		if n := categories[id]; n != "" {
			return n
		}
		return "未分类"
	}
	add("标题", theirs.Title, mine.Title)
	add("标签", strings.Join(theirs.Tags, "、"), strings.Join(mine.Tags, "、"))
	add("分类", cat(theirs.CategoryID), cat(mine.CategoryID))
	add("状态", pick(theirs.Draft, "草稿", "已发布"), pick(mine.Draft, "草稿", "已发布"))
	add("谁能看", pick(theirs.Private, "登录后才能看", "公开"), pick(mine.Private, "登录后才能看", "公开"))
	add("评论", pick(theirs.CommentsOff, "关闭", "允许"), pick(mine.CommentsOff, "关闭", "允许"))
	add("类型", pick(theirs.IsPage, "独立页面", "文章"), pick(mine.IsPage, "独立页面", "文章"))
	const f = "2006-01-02 15:04"
	add("发布时间", theirs.CreatedAt.Local().Format(f), mine.CreatedAt.Local().Format(f))
	c.Diff, _, _ = buildDiff(theirs.Content, mine.Content)
	return c
}

func (a *App) categoryNames() map[int]string {
	out := map[int]string{}
	list, _ := a.store.Categories()
	for _, c := range list {
		out[c.ID] = c.Name
	}
	return out
}
