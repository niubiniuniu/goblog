package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"unicode/utf8"
)

const filesUsage = `用法:
  goblog files                     列出所有附件
  goblog files list [关键词]        列出附件（可按文件名筛选）
  goblog files delete ID或地址...   把附件移到回收站，例如 files delete 12 15 或 files delete /uploads/2026/11/xxx.pdf
  goblog files prune               把所有没有被任何文章引用的附件移到回收站
  goblog files sync                重新整理附件列表（登记手动放进 uploads 的文件）
  goblog files private ID或地址...  设为非公开：访客打不开，登录后才能查看
  goblog files public ID或地址...   设为公开

删除的附件默认进入回收站（goblog trash 查看、恢复）；加 --permanent 直接彻底删除。
删除前会要求确认，加 -y 可以跳过确认（适合脚本里使用）。
网页上打开着的“附件”页面会实时更新。
`

func cmdFiles(cfg *Config, args []string) error {
	yes, permanent := false, false
	var rest []string
	for _, a := range args {
		switch a {
		case "-y", "--yes":
			yes = true
		case "--permanent", "--purge":
			permanent = true
		default:
			rest = append(rest, a)
		}
	}
	sub := "list"
	if len(rest) > 0 {
		sub, rest = rest[0], rest[1:]
	}
	if sub == "help" || sub == "-h" || sub == "--help" {
		fmt.Print(filesUsage)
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
	if _, _, err := store.SyncAttachments(uploadDir); err != nil {
		return fmt.Errorf("整理附件列表失败: %w", err)
	}

	switch sub {
	case "list", "ls":
		list, err := store.Attachments()
		if err != nil {
			return err
		}
		kw := strings.ToLower(strings.Join(rest, " "))
		var shown []Attachment
		var total int64
		for _, a := range list {
			if kw == "" || strings.Contains(strings.ToLower(a.Name), kw) || strings.Contains(a.Path, kw) {
				shown = append(shown, a)
				total += a.Size
			}
		}
		printAttachments(shown)
		fmt.Printf("\n共 %d 个附件，%s\n", len(shown), humanSize(total))
		return nil

	case "delete", "del", "rm", "private", "public":
		if len(rest) == 0 {
			return fmt.Errorf("请指定附件 ID 或地址，例如: goblog files %s 12", sub)
		}
		var targets []Attachment
		for _, arg := range rest {
			var a Attachment
			if id, err := strconv.Atoi(arg); err == nil {
				a, err = store.AttachmentByID(id)
				if err != nil {
					return fmt.Errorf("找不到 ID 为 %d 的附件", id)
				}
			} else {
				p := strings.TrimPrefix(strings.TrimPrefix(arg, "http://"), "https://")
				if i := strings.Index(p, "/uploads/"); i >= 0 {
					p = p[i:]
				}
				a, err = store.AttachmentByPath(p)
				if err != nil {
					return fmt.Errorf("找不到附件 %s", arg)
				}
			}
			targets = append(targets, a)
		}
		if sub == "private" || sub == "public" {
			ids := make([]int, len(targets))
			for i, t := range targets {
				ids[i] = t.ID
			}
			n, err := store.SetAttachmentsPrivate(ids, sub == "private")
			if err != nil {
				return err
			}
			word := map[string]string{"private": "非公开", "public": "公开"}[sub]
			if n == 0 {
				fmt.Printf("这些附件本来就是%s的。\n", word)
				return nil
			}
			fmt.Printf("已把 %d 个附件设为%s。\n", n, word)
			notifyFilesChanged(cfg, store, "命令行把 "+strconv.Itoa(n)+" 个附件设为"+word)
			return nil
		}
		return deleteAttachments(cfg, store, uploadDir, targets, yes, permanent)

	case "prune":
		list, err := store.Attachments()
		if err != nil {
			return err
		}
		hist, err := store.historyUploads()
		if err != nil {
			return err
		}
		var unused []Attachment
		kept := 0
		for _, a := range list {
			if a.Refs > 0 {
				continue
			}
			if hist[a.Path] {
				kept++
				continue
			}
			unused = append(unused, a)
		}
		if kept > 0 {
			fmt.Printf("有 %d 个附件只在文章的历史版本里用到，已跳过（恢复旧版本时需要它们）。\n", kept)
		}
		if len(unused) == 0 {
			fmt.Println("没有需要清理的附件。")
			return nil
		}
		fmt.Println("下面这些附件没有被任何文章引用：")
		return deleteAttachments(cfg, store, uploadDir, unused, yes, permanent)

	case "sync":
		// 上面已经整理过了
		list, _ := store.Attachments()
		fmt.Printf("附件列表已整理，共 %d 个附件。\n", len(list))
		notifyFilesChanged(cfg, store, "命令行重新整理了附件列表")
		return nil
	}
	fmt.Print(filesUsage)
	return fmt.Errorf("未知的子命令 %q", sub)
}

func deleteAttachments(cfg *Config, store *Store, uploadDir string, list []Attachment, yes, permanent bool) error {
	printAttachments(list)
	var total int64
	refs := 0
	for _, a := range list {
		total += a.Size
		if a.Refs > 0 {
			refs++
		}
	}
	fmt.Println()
	if refs > 0 && permanent {
		fmt.Printf("注意：其中 %d 个附件还被文章引用着，删除后文章里的链接或图片会失效。\n", refs)
	} else if refs > 0 {
		fmt.Printf("注意：其中 %d 个附件还被文章引用着，放进回收站后文章里的链接或图片会暂时失效，恢复后重新可用。\n", refs)
	}
	prompt := fmt.Sprintf("确定把这 %d 个附件（共 %s）移到回收站吗？[y/N]: ", len(list), humanSize(total))
	if permanent {
		prompt = fmt.Sprintf("确定彻底删除这 %d 个附件（共 %s）吗？彻底删除后无法恢复 [y/N]: ", len(list), humanSize(total))
	}
	if !yes && !confirm(prompt) {
		fmt.Println("已取消。")
		return nil
	}
	trashDir := filepath.Join(cfg.DataDir, "trash")
	var names []string
	for _, a := range list {
		var err error
		if permanent {
			_, err = store.DeleteAttachment(uploadDir, a.ID)
		} else {
			_, err = store.TrashAttachment(uploadDir, trashDir, a.ID)
		}
		if err != nil && !errors.Is(err, ErrAttachmentNotFound) {
			return fmt.Errorf("删除 %s 失败: %w", a.Name, err)
		}
		names = append(names, a.Name)
		if permanent {
			fmt.Printf("已彻底删除  %s\n", a.Name)
		} else {
			fmt.Printf("已移到回收站  %s\n", a.Name)
		}
	}
	var msg string
	switch {
	case permanent && len(names) == 1:
		msg = "命令行彻底删除了“" + names[0] + "”"
	case permanent:
		msg = fmt.Sprintf("命令行彻底删除了 %d 个附件", len(names))
	case len(names) == 1:
		msg = "命令行把“" + names[0] + "”移到了回收站"
	default:
		msg = fmt.Sprintf("命令行把 %d 个附件移到了回收站", len(names))
	}
	if !permanent {
		fmt.Println("可以用 goblog trash 查看，goblog trash restore f<ID> 恢复。")
	}
	notifyFilesChanged(cfg, store, msg)
	return nil
}

// notifyFilesChanged 记录变更，并通知运行中的博客让网页实时刷新。
func notifyFilesChanged(cfg *Config, store *Store, msg string) {
	if err := store.BumpFiles("cli", msg); err != nil {
		fmt.Fprintln(os.Stderr, "提示：记录变更失败，网页可能需要手动刷新:", err)
		return
	}
	if pid, ok := runningPID(cfg); ok {
		if err := syscall.Kill(pid, syscall.SIGUSR1); err == nil {
			fmt.Println("已通知网页端刷新附件列表。")
			return
		}
	}
	// 没有权限发信号也没关系：网页端每 2 秒会自己检查一次
}

func confirm(prompt string) bool {
	fi, err := os.Stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		fmt.Println("不是在终端里运行，无法确认。如果确定要继续，请加上 -y 参数。")
		return false
	}
	fmt.Print(prompt)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes" || line == "是"
}

func truncName(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

func printAttachments(list []Attachment) {
	if len(list) == 0 {
		fmt.Println("（没有附件）")
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\t类型\t大小\t上传时间\t引用\t公开\t文件名\t地址")
	for _, a := range list {
		refs := "-"
		if a.Refs > 0 {
			refs = strconv.Itoa(a.Refs) + " 篇"
		}
		vis := "公开"
		if a.Private {
			vis = "非公开"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", a.ID, kindName(a.Kind()), humanSize(a.Size),
			a.CreatedAt.Local().Format("2006-01-02 15:04"), refs, vis, truncName(a.Name, 40), a.URL())
	}
	tw.Flush()
}
