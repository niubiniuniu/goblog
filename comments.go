package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 评论：访客不用登录就能评论，可以回复（只嵌套一层，回复的回复挂在同一楼下）。
// 状态：0 待审核，1 已通过，2 垃圾评论。

const (
	CommentPending = 0
	CommentOK      = 1
	CommentSpam    = 2
)

var ErrCommentNotFound = errors.New("评论不存在")

type Comment struct {
	ID        int
	PostID    int
	ParentID  int    // 所在楼层的第一条评论；0 表示它自己就是一楼
	ReplyTo   string // 回复的是谁
	Name      string
	Email     string
	URL       string
	Content   string
	Status    int
	IsAdmin   bool
	IP        string
	UA        string
	CreatedAt time.Time

	// 列表里用
	PostTitle string
	PostSlug  string
	Replies   []Comment
}

const commentCols = `c.id, c.post_id, c.parent_id, c.reply_to, c.name, c.email, c.url, c.content, c.status, c.is_admin, c.ip, c.ua, c.created_at`

func scanComment(sc interface{ Scan(...any) error }, extra ...any) (Comment, error) {
	var c Comment
	var created int64
	dest := append([]any{&c.ID, &c.PostID, &c.ParentID, &c.ReplyTo, &c.Name, &c.Email, &c.URL, &c.Content, &c.Status, &c.IsAdmin, &c.IP, &c.UA, &created}, extra...)
	err := sc.Scan(dest...)
	c.CreatedAt = time.Unix(created, 0)
	return c, err
}

// AddComment 保存一条评论。回复别人的回复时，挂到同一楼下。
func (s *Store) AddComment(c Comment) (Comment, error) {
	if c.ParentID > 0 {
		parent, err := s.CommentByID(c.ParentID)
		if err != nil || parent.PostID != c.PostID {
			return c, ErrCommentNotFound
		}
		c.ReplyTo = parent.Name
		if parent.ParentID > 0 {
			c.ParentID = parent.ParentID
		}
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(`INSERT INTO comments (post_id, parent_id, reply_to, name, email, url, content, status, is_admin, ip, ua, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.PostID, c.ParentID, c.ReplyTo, c.Name, c.Email, c.URL, c.Content,
		c.Status, c.IsAdmin, c.IP, c.UA, c.CreatedAt.Unix())
	if err != nil {
		return c, err
	}
	id, _ := res.LastInsertId()
	c.ID = int(id)
	return c, nil
}

func (s *Store) CommentByID(id int) (Comment, error) {
	var title, slug string
	c, err := scanComment(s.db.QueryRow(`SELECT `+commentCols+`, p.title, p.slug FROM comments c JOIN posts p ON p.id = c.post_id WHERE c.id = ?`, id), &title, &slug)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrCommentNotFound
	}
	c.PostTitle, c.PostSlug = title, slug
	return c, err
}

// PostComments 返回一篇文章的评论，按楼层组织。withPending 为 true 时（博主登录）也包含待审核的。
func (s *Store) PostComments(postID int, withPending bool) ([]Comment, int, error) {
	q := `SELECT ` + commentCols + ` FROM comments c WHERE c.post_id = ? AND c.status = 1`
	if withPending {
		q = `SELECT ` + commentCols + ` FROM comments c WHERE c.post_id = ? AND c.status IN (0, 1)`
	}
	rows, err := s.db.Query(q+` ORDER BY c.created_at, c.id`, postID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var roots []Comment
	index := map[int]int{}
	var orphans []Comment
	total := 0
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, 0, err
		}
		total++
		if c.ParentID == 0 {
			index[c.ID] = len(roots)
			roots = append(roots, c)
		} else if i, ok := index[c.ParentID]; ok {
			roots[i].Replies = append(roots[i].Replies, c)
		} else {
			orphans = append(orphans, c) // 一楼还没通过审核或被删了：单独显示
		}
	}
	for _, c := range orphans {
		roots = append(roots, c)
	}
	return roots, total, rows.Err()
}

// CommentQuery 后台评论列表的筛选。
type CommentQuery struct {
	Status int // -1 表示全部（不含垃圾）
	Limit  int
	Offset int
}

func (s *Store) Comments(q CommentQuery) ([]Comment, int, error) {
	where, args := "", []any{}
	if q.Status >= 0 {
		where, args = " WHERE c.status = ?", append(args, q.Status)
	} else {
		where = " WHERE c.status IN (0, 1)"
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM comments c`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	rows, err := s.db.Query(`SELECT `+commentCols+`, p.title, p.slug FROM comments c JOIN posts p ON p.id = c.post_id`+where+
		` ORDER BY c.created_at DESC, c.id DESC LIMIT ? OFFSET ?`, append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Comment
	for rows.Next() {
		var title, slug string
		c, err := scanComment(rows, &title, &slug)
		if err != nil {
			return nil, 0, err
		}
		c.PostTitle, c.PostSlug = title, slug
		out = append(out, c)
	}
	return out, total, rows.Err()
}

// CommentCounts 返回待审核、已通过、垃圾评论的数量。
func (s *Store) CommentCounts() (pending, ok, spam int) {
	_ = s.db.QueryRow(`SELECT
		COALESCE(SUM(status = 0), 0), COALESCE(SUM(status = 1), 0), COALESCE(SUM(status = 2), 0) FROM comments`).Scan(&pending, &ok, &spam)
	return
}

// SetCommentStatus 批量修改状态。
func (s *Store) SetCommentStatus(ids []int, status int) (int, error) {
	return s.commentExec(`UPDATE comments SET status = `+fmt.Sprint(status)+` WHERE id IN (%s)`, ids)
}

// DeleteComments 删除评论；删除一楼时，楼下的回复一起删除。
func (s *Store) DeleteComments(ids []int) (int, error) {
	n, err := s.commentExec(`DELETE FROM comments WHERE parent_id IN (%s)`, ids)
	if err != nil {
		return 0, err
	}
	m, err := s.commentExec(`DELETE FROM comments WHERE id IN (%s)`, ids)
	return n + m, err
}

func (s *Store) commentExec(q string, ids []int) (int, error) {
	if len(ids) == 0 {
		return 0, errBulkEmpty
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(fmt.Sprintf(q, strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")), args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// RecentDuplicate 判断同一篇文章一天内是否已有完全相同的评论（防止重复提交）。
func (s *Store) RecentDuplicate(postID int, content string) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM comments WHERE post_id = ? AND content = ? AND created_at > ?`,
		postID, content, time.Now().Add(-24*time.Hour).Unix()).Scan(&n)
	return n > 0
}
