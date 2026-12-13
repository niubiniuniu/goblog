package main

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 批量管理：在后台列表勾选多篇后移动分类、改状态、删除；回收站里批量恢复、彻底删除。

const maxBulk = 1000

var errBulkEmpty = errors.New("请先勾选要操作的内容")

// BulkPosts 对多篇文章做同一个操作，返回实际改动的篇数。
// op：move（catID 为 0 表示未分类）、publish、draft、public、private、trash。
func (s *Store) BulkPosts(ids []int, op string, catID int) (int, error) {
	if len(ids) == 0 {
		return 0, errBulkEmpty
	}
	var set string
	var args []any
	switch op {
	case "move":
		if catID > 0 {
			if _, err := s.CategoryByID(catID); err != nil {
				return 0, ErrCategoryNotFound
			}
			set, args = "category_id = ?", []any{catID}
		} else {
			set = "category_id = NULL"
		}
	case "publish":
		set = "draft = 0"
	case "draft":
		set = "draft = 1"
	case "public":
		set = "private = 0"
	case "private":
		set = "private = 1"
	case "trash":
		set, args = "deleted_at = ?", []any{time.Now().Unix()}
	default:
		return 0, fmt.Errorf("未知的批量操作 %q", op)
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	for _, id := range ids {
		args = append(args, id)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(`UPDATE posts SET `+set+` WHERE deleted_at = 0 AND id IN (`+ph+`)`, args...)
	s.postsGen.Add(1)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// formIDs 读取表单里勾选的编号（id=1&id=2 或 ids=1,2）。
func formIDs(r *http.Request) ([]int, error) {
	var raw []string
	raw = append(raw, r.Form["id"]...)
	for _, s := range r.Form["ids"] {
		raw = append(raw, strings.Split(s, ",")...)
	}
	seen := map[int]bool{}
	var ids []int
	for _, s := range raw {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n <= 0 || seen[n] {
			continue
		}
		seen[n] = true
		ids = append(ids, n)
	}
	if len(ids) == 0 {
		return nil, errBulkEmpty
	}
	if len(ids) > maxBulk {
		return nil, fmt.Errorf("一次最多操作 %d 项", maxBulk)
	}
	return ids, nil
}

func joinIDs(ids []int, sep string) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.Itoa(id)
	}
	return strings.Join(s, sep)
}

// handleBulk 后台列表的批量操作。
func (a *App) handleBulk(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	ids, err := formIDs(r)
	if err != nil {
		a.errorPage(w, r, http.StatusBadRequest, err.Error())
		return
	}
	op := r.FormValue("action")
	catID := 0
	if op == "" || op == "apply" { // 不用 JS 时：看选了哪个下拉框
		switch {
		case r.FormValue("category_id") != "":
			op = "move"
		case r.FormValue("set") != "":
			op = r.FormValue("set")
		default:
			a.errorPage(w, r, http.StatusBadRequest, "请选择要移动到的分类或要改成的状态。")
			return
		}
	}
	if op == "set" {
		op = r.FormValue("set")
	}
	if op == "move" {
		catID, _ = strconv.Atoi(r.FormValue("category_id"))
	}
	n, err := a.store.BulkPosts(ids, op, catID)
	switch {
	case errors.Is(err, ErrCategoryNotFound):
		a.errorPage(w, r, http.StatusBadRequest, "这个分类不存在了，请刷新页面后重试。")
		return
	case err != nil && strings.HasPrefix(err.Error(), "未知的批量操作"):
		a.errorPage(w, r, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	if op == "trash" {
		http.Redirect(w, r, "/admin?ok=trashed&undo=p"+joinIDs(ids, "."), http.StatusSeeOther)
		return
	}
	q := "/admin?ok=bulk_" + op + "&n=" + strconv.Itoa(n)
	if op == "move" {
		q += "&cat=" + strconv.Itoa(catID)
	}
	http.Redirect(w, r, q, http.StatusSeeOther)
}

// bulkNotice 批量操作完成后的提示。
func (a *App) bulkNotice(r *http.Request) string {
	q := r.URL.Query()
	n, _ := strconv.Atoi(q.Get("n"))
	c := strconv.Itoa(n)
	switch q.Get("ok") {
	case "bulk_move":
		name := "未分类"
		if id, _ := strconv.Atoi(q.Get("cat")); id > 0 {
			if cat, err := a.store.CategoryByID(id); err == nil {
				name = "“" + cat.Name + "”"
			}
		}
		return "已把 " + c + " 篇移动到" + name + "。"
	case "bulk_publish":
		return "已发布 " + c + " 篇。"
	case "bulk_draft":
		return "已把 " + c + " 篇转为草稿。"
	case "bulk_public":
		return "已把 " + c + " 篇设为公开。"
	case "bulk_private":
		return "已把 " + c + " 篇设为非公开，只有登录后才能看到。"
	case "bulk_restore":
		return "已恢复 " + c + " 项。"
	case "bulk_purge":
		return "已彻底删除 " + c + " 项。"
	}
	return ""
}

// handleTrashBulk 回收站的批量恢复、彻底删除。key 形如 p12（文章）、f5（附件）。
func (a *App) handleTrashBulk(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	op := r.FormValue("action")
	if op != "restore" && op != "purge" {
		a.errorPage(w, r, http.StatusBadRequest, "请选择恢复或彻底删除。")
		return
	}
	keys := r.Form["key"]
	if len(keys) == 0 {
		a.errorPage(w, r, http.StatusBadRequest, errBulkEmpty.Error())
		return
	}
	if len(keys) > maxBulk {
		a.errorPage(w, r, http.StatusBadRequest, fmt.Sprintf("一次最多操作 %d 项", maxBulk))
		return
	}
	done, files := 0, 0
	var failed []string
	for _, k := range keys {
		if len(k) < 2 {
			continue
		}
		id, err := strconv.Atoi(k[1:])
		if err != nil {
			continue
		}
		switch {
		case k[0] == 'p' && op == "restore":
			_, err = a.store.RestorePost(id)
		case k[0] == 'p':
			_, err = a.store.PurgePost(id)
		case k[0] == 'f' && op == "restore":
			var at Attachment
			at, err = a.store.RestoreAttachment(a.uploadDir, a.trashDir, id)
			if err != nil && at.Name != "" {
				failed = append(failed, at.Name)
			}
			files++
		case k[0] == 'f':
			_, err = a.store.PurgeAttachment(a.trashDir, id)
		default:
			continue
		}
		if err == nil {
			done++
		} else if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrAttachmentNotFound) && len(failed) == 0 {
			failed = append(failed, k)
		}
	}
	if files > 0 && op == "restore" {
		a.filesChanged("web", fmt.Sprintf("从回收站恢复了 %d 个附件", files))
	}
	if len(failed) > 0 {
		a.errorPage(w, r, http.StatusConflict, fmt.Sprintf("已处理 %d 项，有 %d 项没有成功（%s），请刷新回收站查看。", done, len(failed), strings.Join(failed, "、")))
		return
	}
	back := r.FormValue("back")
	if back == "" || safeNext(back) != back {
		back = "/admin/trash"
	}
	sep := "?"
	if strings.Contains(back, "?") {
		sep = "&"
	}
	http.Redirect(w, r, back+sep+"ok=bulk_"+op+"&n="+strconv.Itoa(done), http.StatusSeeOther)
}
