package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

const trashUsage = `用法:
  goblog trash                      列出回收站里的文章和附件
  goblog trash restore 编号...      恢复，例如 trash restore p12 f5（p 开头是文章，f 开头是附件）
  goblog trash delete 编号...       彻底删除指定内容
  goblog trash empty                清空回收站

彻底删除前会要求确认，加 -y 可以跳过确认。
`

func cmdTrash(cfg *Config, args []string) error {
	yes := false
	var rest []string
	for _, a := range args {
		if a == "-y" || a == "--yes" {
			yes = true
		} else {
			rest = append(rest, a)
		}
	}
	sub := "list"
	if len(rest) > 0 {
		sub, rest = rest[0], rest[1:]
	}
	if sub == "help" || sub == "-h" || sub == "--help" {
		fmt.Print(trashUsage)
		return nil
	}
	if err := dropPrivileges(cfg); err != nil {
		return err
	}
	store, err := OpenStore(cfg.DataDir)
	if err != nil {
		return err
	}
	defer store.Close()
	uploadDir := filepath.Join(cfg.DataDir, "uploads")
	trashDir := filepath.Join(cfg.DataDir, "trash")

	switch sub {
	case "list", "ls":
		items, err := store.trashItems(cfg.TrashDays)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			fmt.Println("回收站是空的。")
			return nil
		}
		printTrash(items)
		p, f := store.TrashCount()
		fmt.Printf("\n共 %d 篇文章、%d 个附件。", p, f)
		if cfg.TrashDays > 0 {
			fmt.Printf("超过 %d 天的会自动彻底删除。", cfg.TrashDays)
		}
		fmt.Println()
		return nil

	case "restore", "delete", "del", "rm":
		if len(rest) == 0 {
			return fmt.Errorf("请指定编号，例如: goblog trash %s p12 f5", sub)
		}
		type target struct {
			file bool
			id   int
		}
		var targets []target
		for _, a := range rest {
			a = strings.ToLower(a)
			if len(a) < 2 || (a[0] != 'p' && a[0] != 'f') {
				return fmt.Errorf("编号 %q 不正确：文章写 p 加数字，附件写 f 加数字（goblog trash 可以看到编号）", a)
			}
			id, err := strconv.Atoi(a[1:])
			if err != nil {
				return fmt.Errorf("编号 %q 不正确", a)
			}
			targets = append(targets, target{a[0] == 'f', id})
		}
		purge := sub != "restore"
		if purge && !yes && !confirm(fmt.Sprintf("确定彻底删除这 %d 项吗？彻底删除后无法恢复 [y/N]: ", len(targets))) {
			fmt.Println("已取消。")
			return nil
		}
		changedFiles := 0
		var lastName string
		for _, t := range targets {
			var name string
			var err error
			switch {
			case t.file && purge:
				var a Attachment
				a, err = store.PurgeAttachment(trashDir, t.id)
				name = a.Name
			case t.file:
				var a Attachment
				a, err = store.RestoreAttachment(uploadDir, trashDir, t.id)
				name = a.Name
			case purge:
				var p Post
				p, err = store.PurgePost(t.id)
				name = "《" + p.Title + "》"
			default:
				var p Post
				p, err = store.RestorePost(t.id)
				name = "《" + p.Title + "》"
			}
			code := "p" + strconv.Itoa(t.id)
			if t.file {
				code = "f" + strconv.Itoa(t.id)
			}
			if errors.Is(err, ErrNotFound) || errors.Is(err, ErrAttachmentNotFound) {
				fmt.Fprintf(os.Stderr, "回收站里没有 %s\n", code)
				continue
			}
			if err != nil {
				return fmt.Errorf("%s: %w", code, err)
			}
			if purge {
				fmt.Printf("已彻底删除  %s %s\n", code, name)
			} else {
				fmt.Printf("已恢复  %s %s\n", code, name)
			}
			if t.file && !purge {
				changedFiles++
				lastName = name
			}
		}
		if changedFiles == 1 {
			notifyFilesChanged(cfg, store, "命令行从回收站恢复了“"+lastName+"”")
		} else if changedFiles > 1 {
			notifyFilesChanged(cfg, store, fmt.Sprintf("命令行从回收站恢复了 %d 个附件", changedFiles))
		}
		return nil

	case "empty", "clear":
		p, f := store.TrashCount()
		if p+f == 0 {
			fmt.Println("回收站是空的。")
			return nil
		}
		if !yes && !confirm(fmt.Sprintf("确定清空回收站（%d 篇文章、%d 个附件）吗？彻底删除后无法恢复 [y/N]: ", p, f)) {
			fmt.Println("已取消。")
			return nil
		}
		p, f, err := store.PurgeTrash(trashDir, time.Time{})
		if err != nil {
			return err
		}
		fmt.Printf("已清空回收站：彻底删除 %d 篇文章、%d 个附件。\n", p, f)
		return nil
	}
	fmt.Print(trashUsage)
	return fmt.Errorf("未知的子命令 %q", sub)
}

func printTrash(items []TrashItem) {
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "编号\t类型\t删除时间\t剩余\t名称")
	for _, it := range items {
		kind, name := "文章", it.Post.Title
		if it.Kind == "file" {
			kind, name = "附件", it.File.Name+"（"+it.File.SizeText+"）"
		} else if it.Post.IsPage {
			kind = "页面"
		} else if it.Post.Draft {
			kind = "草稿"
		}
		left := "—"
		if it.DaysLeft >= 0 {
			left = strconv.Itoa(it.DaysLeft) + " 天"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", it.Key(), kind, it.DeletedAt.Local().Format("2006-01-02 15:04"), left, truncName(name, 40))
	}
	tw.Flush()
}
