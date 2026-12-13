package main

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"
)

func (a *App) handleTrash(w http.ResponseWriter, r *http.Request) {
	d := a.adminBase(r)
	d.Title = "回收站"
	d.TrashDays = a.cfg().TrashDays
	items, err := a.store.trashItems(d.TrashDays)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	d.TrashKind = r.URL.Query().Get("type")
	if d.TrashKind != "post" && d.TrashKind != "file" {
		d.TrashKind = ""
	}
	for _, it := range items {
		if it.Kind == "post" {
			d.TrashPosts++
		} else {
			d.TrashFiles++
		}
		if d.TrashKind == "" || d.TrashKind == it.Kind {
			d.TrashItems = append(d.TrashItems, it)
		}
	}
	a.render(w, http.StatusOK, "trash.html", d)
}

// trashBack 操作完成后回到哪里：撤销时回到原页面，否则回到回收站。
func trashBack(r *http.Request, ok string) string {
	back := r.FormValue("back")
	if back == "" || safeNext(back) != back {
		back = "/admin/trash"
		if t := r.FormValue("type"); t == "post" || t == "file" {
			back += "?type=" + t + "&ok=" + ok
			return back
		}
	}
	return back + "?ok=" + ok
}

func (a *App) trashError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrAttachmentNotFound) {
		http.Redirect(w, r, "/admin/trash", http.StatusSeeOther) // 已经被恢复或删除了
		return
	}
	a.errorPage(w, r, http.StatusConflict, err.Error())
}

func (a *App) handleRestorePost(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	if _, err := a.store.RestorePost(id); err != nil {
		a.trashError(w, r, err)
		return
	}
	http.Redirect(w, r, trashBack(r, "post_restored"), http.StatusSeeOther)
}

func (a *App) handlePurgePost(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	if _, err := a.store.PurgePost(id); err != nil {
		a.trashError(w, r, err)
		return
	}
	http.Redirect(w, r, trashBack(r, "purged"), http.StatusSeeOther)
}

func (a *App) handleRestoreFile(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	at, err := a.store.RestoreAttachment(a.uploadDir, a.trashDir, id)
	if err != nil {
		a.trashError(w, r, err)
		return
	}
	a.filesChanged("web", "从回收站恢复了“"+at.Name+"”")
	http.Redirect(w, r, trashBack(r, "file_restored"), http.StatusSeeOther)
}

func (a *App) handlePurgeFile(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	if _, err := a.store.PurgeAttachment(a.trashDir, id); err != nil {
		a.trashError(w, r, err)
		return
	}
	http.Redirect(w, r, trashBack(r, "purged"), http.StatusSeeOther)
}

func (a *App) handleEmptyTrash(w http.ResponseWriter, r *http.Request) {
	p, f, err := a.store.PurgeTrash(a.trashDir, time.Time{})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	log.Printf("清空回收站：彻底删除 %d 篇文章、%d 个附件", p, f)
	http.Redirect(w, r, "/admin/trash?ok=trash_emptied", http.StatusSeeOther)
}

// purgeExpiredTrash 彻底删除超过保留天数的内容（后台每小时执行一次）。
func (a *App) purgeExpiredTrash() {
	days := a.cfg().TrashDays
	if days <= 0 {
		return
	}
	p, f, err := a.store.PurgeTrash(a.trashDir, time.Now().AddDate(0, 0, -days))
	if err != nil {
		log.Printf("自动清理回收站失败: %v", err)
		return
	}
	if p+f > 0 {
		log.Printf("自动清理回收站：彻底删除了 %d 篇文章、%d 个附件（超过 %d 天）", p, f, days)
	}
}
