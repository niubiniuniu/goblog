package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ============================================================
// 重复文件识别（秒传）
//
// 每个附件都记录内容的 SHA-256。上传前浏览器先算好哈希问一下服务器：
// 已经有一模一样的文件就不再上传，直接用已有的附件（在回收站里的会自动恢复）。
// 浏览器没算哈希、或者两个人同时上传同一个文件时，服务器收完后也会再比对一次，
// 不会存两份。
// ============================================================

var shaHexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// AttachmentByHash 按内容找附件：优先返回没被删除的，其次是回收站里的。
func (s *Store) AttachmentByHash(sum string, size int64) (Attachment, error) {
	if !shaHexRe.MatchString(sum) {
		return Attachment{}, ErrAttachmentNotFound
	}
	return s.attachmentWhere2("a.sha256 = ? AND a.size = ? ORDER BY a.deleted_at = 0 DESC, a.id LIMIT 1", sum, size)
}

func (s *Store) attachmentWhere2(where string, args ...any) (Attachment, error) {
	a, err := scanAttachment(s.db.QueryRow(`SELECT `+attCols+`, `+attRefs+` FROM attachments a WHERE `+where, args...), true)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrAttachmentNotFound
	}
	return a, err
}

func (s *Store) setAttachmentHash(id int, sum string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`UPDATE attachments SET sha256 = ? WHERE id = ?`, sum, id)
	return err
}

type unhashed struct {
	ID      int
	Path    string
	Trashed bool
}

func (s *Store) unhashedAttachments() ([]unhashed, error) {
	rows, err := s.db.Query(`SELECT id, path, deleted_at > 0 FROM attachments WHERE sha256 = '' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []unhashed
	for rows.Next() {
		var u unhashed
		if err := rows.Scan(&u.ID, &u.Path, &u.Trashed); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// backfillHashes 给还没有哈希的附件（旧版本上传的、从旧备份恢复的）补算哈希。
// 在后台慢慢做，同一时间只跑一个。
func (a *App) backfillHashes() {
	if !a.hashing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer a.hashing.Store(false)
		list, err := a.store.unhashedAttachments()
		if err != nil {
			log.Printf("读取附件失败: %v", err)
			return
		}
		done := 0
		for _, u := range list {
			p := filepath.Join(a.uploadDir, filepath.FromSlash(u.Path))
			if u.Trashed {
				p = trashPath(a.trashDir, u.Path)
			}
			sum, err := hashFile(p)
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					log.Printf("计算附件哈希失败（%s）: %v", u.Path, err)
				}
				continue
			}
			if err := a.store.setAttachmentHash(u.ID, sum); err != nil {
				log.Printf("保存附件哈希失败: %v", err)
				return
			}
			done++
		}
		if done > 0 {
			log.Printf("已为 %d 个附件补算 SHA-256（用于识别重复文件）", done)
		}
	}()
}

// reuseAttachment 用已有的附件代替新上传的同一个文件；回收站里的先恢复。
func (a *App) reuseAttachment(at Attachment) (Attachment, bool, error) {
	if at.DeletedAt.IsZero() {
		return at, false, nil
	}
	restored, err := a.store.RestoreAttachment(a.uploadDir, a.trashDir, at.ID)
	if err != nil {
		return at, false, err
	}
	return restored, true, nil
}

func uploadResultOf(at Attachment) uploadResult {
	return uploadResult{ID: at.ID, URL: at.URL(), Name: at.Name, Size: humanSize(at.Size), IsImage: isImageExt(at.Ext()), Private: at.Private}
}

func (a *App) handleFilesVisibility(w http.ResponseWriter, r *http.Request, private bool) {
	isFetch := r.Header.Get("X-Requested-With") == "fetch"
	fail := func(code int, msg string) {
		if isFetch {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
			return
		}
		a.errorPage(w, r, code, msg)
	}
	ids, err := formIDs(r)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, errBulkEmpty) {
			msg = "先勾选要设置的附件。"
		}
		fail(http.StatusBadRequest, msg)
		return
	}
	n, err := a.store.SetAttachmentsPrivate(ids, private)
	if err != nil {
		log.Printf("设置附件可见性失败: %v", err)
		fail(http.StatusInternalServerError, "保存失败，请稍后再试。")
		return
	}
	word := "公开"
	if private {
		word = "非公开"
	}
	if n > 0 {
		a.filesChanged("web", "把 "+strconv.Itoa(n)+" 个附件设为"+word)
	}
	if isFetch {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "changed": n, "private": private})
		return
	}
	ok := "files_public"
	if private {
		ok = "files_private"
	}
	http.Redirect(w, r, "/admin/files?ok="+ok, http.StatusSeeOther)
}

// handleUploadCheck POST /admin/upload/check
// 请求：{"files":[{"name":"a.png","size":123,"sha256":"…"}]}
// 回复：{"files":[null | {已有附件…, "dup":true}]}，顺序与请求一致；null 表示需要上传。
func (a *App) handleUploadCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		Files []struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || len(req.Files) > maxBulk {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "请求格式不对"})
		return
	}
	a.uploadMu.Lock()
	defer a.uploadMu.Unlock()
	out := make([]*uploadResult, len(req.Files))
	var names []string
	restored := 0
	for i, f := range req.Files {
		sum := strings.ToLower(strings.TrimSpace(f.SHA256))
		if f.Size <= 0 || !shaHexRe.MatchString(sum) {
			continue
		}
		at, err := a.store.AttachmentByHash(sum, f.Size)
		if err != nil {
			continue
		}
		// 文件得真的还在，避免记录还在、文件已经被手工删掉的情况
		p := filepath.Join(a.uploadDir, filepath.FromSlash(at.Path))
		if !at.DeletedAt.IsZero() {
			p = trashPath(a.trashDir, at.Path)
		}
		if st, err := os.Stat(p); err != nil || st.Size() != f.Size {
			continue
		}
		at, wasTrashed, err := a.reuseAttachment(at)
		if err != nil {
			log.Printf("秒传时恢复附件失败: %v", err)
			continue
		}
		res := uploadResultOf(at)
		res.Dup, res.Restored = true, wasTrashed
		out[i] = &res
		names = append(names, at.Name)
		if wasTrashed {
			restored++
		}
	}
	if restored > 0 {
		a.filesChanged("web", "从回收站恢复了 "+strconv.Itoa(restored)+" 个附件（重复上传）")
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"files": out})
}

// ============================================================
// 附件批量操作：POST /admin/files/bulk  action=trash|private|public  id=1&id=2…
// 带 X-Requested-With: fetch 的请求（页面上的按钮）回复 JSON，不跳转。
// ============================================================

func (a *App) handleFilesBulk(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	action := r.FormValue("action")
	if action == "private" || action == "public" {
		a.handleFilesVisibility(w, r, action == "private")
		return
	}
	if action != "trash" {
		a.errorPage(w, r, http.StatusBadRequest, "不支持的操作。")
		return
	}
	ids, err := formIDs(r)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, errBulkEmpty) {
			msg = "先勾选要删除的附件。"
		}
		a.errorPage(w, r, http.StatusBadRequest, msg)
		return
	}
	var done []int
	var failed []string
	for _, id := range ids {
		at, err := a.store.TrashAttachment(a.uploadDir, a.trashDir, id)
		if err != nil {
			if !errors.Is(err, ErrAttachmentNotFound) {
				log.Printf("删除附件失败: %v", err)
				failed = append(failed, at.Name)
			}
			continue
		}
		done = append(done, id)
	}
	if len(done) > 0 {
		a.filesChanged("web", "把 "+strconv.Itoa(len(done))+" 个附件移到了回收站")
	}
	if len(failed) > 0 {
		a.errorPage(w, r, http.StatusInternalServerError, "有 "+strconv.Itoa(len(failed))+" 个附件删除失败："+strings.Join(failed, "、"))
		return
	}
	if len(done) == 0 {
		http.Redirect(w, r, "/admin/files", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin/files?ok=trashed&undo=f"+joinIDs(done, "."), http.StatusSeeOther)
}
