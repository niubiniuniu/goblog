package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 回收站：删除的文章只做标记（deleted_at），附件的文件从 uploads/ 移到 trash/ 下，
// 恢复时移回原处。超过保留天数的自动彻底删除。

// TrashPost 把文章移到回收站。
func (s *Store) TrashPost(id int) (Post, error) {
	p, err := s.PostByID(id)
	if err != nil {
		return p, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.db.Exec(`UPDATE posts SET deleted_at = ? WHERE id = ? AND deleted_at = 0`, time.Now().Unix(), id)
	s.postsGen.Add(1)
	return p, err
}

// TrashedPost 返回回收站里的一篇文章。
func (s *Store) TrashedPost(id int) (Post, error) {
	return s.getOne(`p.id = ? AND p.deleted_at > 0`, id)
}

// RestorePost 从回收站恢复文章。
func (s *Store) RestorePost(id int) (Post, error) {
	p, err := s.TrashedPost(id)
	if err != nil {
		return p, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.db.Exec(`UPDATE posts SET deleted_at = 0 WHERE id = ?`, id)
	s.postsGen.Add(1)
	p.DeletedAt = time.Time{}
	return p, err
}

// PurgePost 彻底删除回收站里的文章。
func (s *Store) PurgePost(id int) (Post, error) {
	p, err := s.TrashedPost(id)
	if err != nil {
		return p, err
	}
	return p, s.DeletePost(id)
}

// TrashedPosts 返回回收站里的文章，最近删除的在前。
func (s *Store) TrashedPosts() ([]Post, error) {
	rows, err := s.db.Query(`SELECT ` + postCols + postFrom + ` WHERE p.deleted_at > 0 ORDER BY p.deleted_at DESC, p.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Post
	for rows.Next() {
		p, err := scanPost(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.attachTags(out)
}

func trashPath(trashDir, rel string) string {
	return filepath.Join(trashDir, "uploads", filepath.FromSlash(rel))
}

// moveFile 移动文件；跨分区时退回到复制再删除。
func moveFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	err = copyFile(in, dst)
	in.Close()
	if err != nil {
		return err
	}
	return os.Remove(src)
}

// TrashAttachment 把附件移到回收站：文件挪到 trash/uploads/ 下，网页上就访问不到了。
func (s *Store) TrashAttachment(uploadDir, trashDir string, id int) (Attachment, error) {
	a, err := s.AttachmentByID(id)
	if err != nil {
		return a, err
	}
	src := filepath.Join(uploadDir, filepath.FromSlash(a.Path))
	if err := moveFile(src, trashPath(trashDir, a.Path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return a, fmt.Errorf("移动文件失败: %w", err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.db.Exec(`UPDATE attachments SET deleted_at = ? WHERE id = ?`, time.Now().Unix(), id)
	return a, err
}

// TrashedAttachment 返回回收站里的一个附件。
func (s *Store) TrashedAttachment(id int) (Attachment, error) {
	return s.attachmentWhere("a.id = ? AND a.deleted_at > 0", id)
}

// RestoreAttachment 把附件从回收站移回原来的位置，原来的链接重新可用。
func (s *Store) RestoreAttachment(uploadDir, trashDir string, id int) (Attachment, error) {
	a, err := s.TrashedAttachment(id)
	if err != nil {
		return a, err
	}
	dst := filepath.Join(uploadDir, filepath.FromSlash(a.Path))
	if _, err := os.Stat(dst); err == nil {
		return a, fmt.Errorf("原位置已经有同名文件，无法恢复“%s”", a.Name)
	}
	if err := moveFile(trashPath(trashDir, a.Path), dst); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return a, fmt.Errorf("回收站里找不到“%s”的文件，无法恢复", a.Name)
		}
		return a, fmt.Errorf("移动文件失败: %w", err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.db.Exec(`UPDATE attachments SET deleted_at = 0 WHERE id = ?`, id)
	a.DeletedAt = time.Time{}
	return a, err
}

// PurgeAttachment 彻底删除回收站里的附件。
func (s *Store) PurgeAttachment(trashDir string, id int) (Attachment, error) {
	a, err := s.TrashedAttachment(id)
	if err != nil {
		return a, err
	}
	s.writeMu.Lock()
	_, err = s.db.Exec(`DELETE FROM attachments WHERE id = ?`, id)
	s.writeMu.Unlock()
	if err != nil {
		return a, err
	}
	p := trashPath(trashDir, a.Path)
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return a, fmt.Errorf("记录已删除，但删除文件失败: %w", err)
	}
	removeEmptyDirs(filepath.Dir(p), filepath.Join(trashDir, "uploads"))
	return a, nil
}

// removeEmptyDirs 从 dir 往上删除空目录，直到 stop 为止（不含 stop）。
func removeEmptyDirs(dir, stop string) {
	for dir != stop && strings.HasPrefix(dir, stop) {
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// TrashedAttachments 返回回收站里的附件，最近删除的在前。
func (s *Store) TrashedAttachments() ([]Attachment, error) {
	rows, err := s.db.Query(`SELECT ` + attCols + `, ` + attRefs + ` FROM attachments a WHERE a.deleted_at > 0 ORDER BY a.deleted_at DESC, a.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attachment
	for rows.Next() {
		a, err := scanAttachment(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// TrashCount 返回回收站里的文章数和附件数。
func (s *Store) TrashCount() (posts, files int) {
	_ = s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM posts WHERE deleted_at > 0), (SELECT COUNT(*) FROM attachments WHERE deleted_at > 0)`).Scan(&posts, &files)
	return
}

// PurgeTrash 彻底删除在 before 之前移进回收站的内容；before 为零值时清空整个回收站。
func (s *Store) PurgeTrash(trashDir string, before time.Time) (posts, files int, err error) {
	cut := int64(1<<62 - 1)
	if !before.IsZero() {
		cut = before.Unix()
	}
	var ids []int
	rows, err := s.db.Query(`SELECT id FROM posts WHERE deleted_at > 0 AND deleted_at < ?`, cut)
	if err != nil {
		return 0, 0, err
	}
	for rows.Next() {
		var id int
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if err := s.DeletePost(id); err != nil && !errors.Is(err, ErrNotFound) {
			return posts, files, err
		}
		posts++
	}
	ids = ids[:0]
	rows, err = s.db.Query(`SELECT id FROM attachments WHERE deleted_at > 0 AND deleted_at < ?`, cut)
	if err != nil {
		return posts, files, err
	}
	for rows.Next() {
		var id int
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if _, err := s.PurgeAttachment(trashDir, id); err != nil && !errors.Is(err, ErrAttachmentNotFound) {
			return posts, files, err
		}
		files++
	}
	return posts, files, nil
}

// TrashItem 是回收站列表里的一项（文章或附件）。
type TrashItem struct {
	Kind      string // post / file
	Post      Post
	File      FileView
	DeletedAt time.Time
	DaysLeft  int // 还剩几天自动清除；-1 表示不会自动清除
}

func (it TrashItem) Key() string {
	if it.Kind == "post" {
		return "p" + itoaInt(it.Post.ID)
	}
	return "f" + itoaInt(it.File.ID)
}

func itoaInt(n int) string { return fmt.Sprint(n) }

// trashItems 合并文章和附件，按删除时间从新到旧排列。
func (s *Store) trashItems(keepDays int) ([]TrashItem, error) {
	posts, err := s.TrashedPosts()
	if err != nil {
		return nil, err
	}
	files, err := s.TrashedAttachments()
	if err != nil {
		return nil, err
	}
	left := func(t time.Time) int {
		if keepDays <= 0 {
			return -1
		}
		d := keepDays - int(time.Since(t).Hours()/24)
		if d < 0 {
			d = 0
		}
		return d
	}
	var out []TrashItem
	for _, p := range posts {
		out = append(out, TrashItem{Kind: "post", Post: p, DeletedAt: p.DeletedAt, DaysLeft: left(p.DeletedAt)})
	}
	for _, f := range files {
		out = append(out, TrashItem{Kind: "file", File: fileView(f), DeletedAt: f.DeletedAt, DaysLeft: left(f.DeletedAt)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DeletedAt.After(out[j].DeletedAt) })
	return out, nil
}

// reconcileTrash 恢复备份之后，让附件文件的位置和数据库一致。
//
// 备份之后附件可能被删除或恢复过，“仅数据库”的备份又不带文件，所以数据库里说在用的附件，
// 文件可能躺在回收站里；反过来，数据库里说已删除的，文件可能还在 uploads/ 里能被访问到。
func (s *Store) reconcileTrash(uploadDir, trashDir string) error {
	// 回收站重新计时，否则刚恢复出来的旧内容可能马上因为“超过 30 天”被彻底删除
	now := time.Now().Unix()
	s.writeMu.Lock()
	_, e1 := s.db.Exec(`UPDATE attachments SET deleted_at = ? WHERE deleted_at > 0`, now)
	_, e2 := s.db.Exec(`UPDATE posts SET deleted_at = ? WHERE deleted_at > 0`, now)
	s.writeMu.Unlock()
	if err := errors.Join(e1, e2); err != nil {
		return err
	}
	states, err := s.attachmentStates()
	if err != nil {
		return err
	}
	size := func(p string) int64 {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return fi.Size()
		}
		return -1
	}
	for rel, trashed := range states {
		want, other := filepath.Join(uploadDir, filepath.FromSlash(rel)), trashPath(trashDir, rel)
		if trashed {
			want, other = other, want
		}
		w, o := size(want), size(other)
		switch {
		case o < 0 && w < 0 && trashed: // 文件早就没了，回收站里留着这条记录也恢复不了
			s.writeMu.Lock()
			_, err = s.db.Exec(`DELETE FROM attachments WHERE path = ?`, rel)
			s.writeMu.Unlock()
		case o >= 0 && w < 0:
			err = moveFile(other, want)
		case o >= 0 && w == o: // 两边都有同一个文件
			err = os.Remove(other)
		}
		if err != nil {
			return err
		}
	}
	// 回收站目录里有、数据库里没有的（备份之后上传又删除的）：登记进回收站，不然看不到也清理不掉
	root := filepath.Join(trashDir, "uploads")
	return filepath.WalkDir(root, func(fp string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel, _ := filepath.Rel(root, fp)
		rel = filepath.ToSlash(rel)
		if _, ok := states[rel]; ok {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		at, err := s.AddAttachment(Attachment{Path: rel, Name: d.Name(), Size: fi.Size(), Mime: mimeOf(fileExt(rel)), CreatedAt: fi.ModTime()})
		if err != nil {
			return err
		}
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		_, err = s.db.Exec(`UPDATE attachments SET deleted_at = ? WHERE id = ?`, now, at.ID)
		return err
	})
}
