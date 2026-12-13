package main

import (
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrCategoryNotFound  = errors.New("分类不存在")
	ErrCategoryDuplicate = errors.New("已经有同名的分类了")
	ErrCategoryName      = errors.New("分类名称不能为空，且不超过 30 个字")
)

// Category 是一个文章分类。
type Category struct {
	ID        int
	Name      string
	Published int // 已发布文章数（未登录的访客看到的是 Public）
	Public    int // 已发布且公开的文章数
	Total     int // 全部文章数（含草稿）
}

// cleanCategoryName 去掉首尾空白和控制字符，并检查长度。
func cleanCategoryName(name string) (string, error) {
	name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)), " ")
	if name == "" || utf8.RuneCountInString(name) > 30 {
		return "", ErrCategoryName
	}
	return name, nil
}

// Categories 返回所有分类及文章数，按创建先后排列。
func (s *Store) Categories() ([]Category, error) {
	rows, err := s.db.Query(`SELECT c.id, c.name,
		COALESCE(SUM(CASE WHEN p.draft = 0 AND p.is_page = 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN p.draft = 0 AND p.is_page = 0 AND p.private = 0 THEN 1 ELSE 0 END), 0),
		COUNT(p.id)
		FROM categories c LEFT JOIN posts p ON p.category_id = c.id AND p.deleted_at = 0
		GROUP BY c.id ORDER BY c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Category
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.ID, &c.Name, &c.Published, &c.Public, &c.Total); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CategoryByID(id int) (Category, error) {
	var c Category
	err := s.db.QueryRow(`SELECT c.id, c.name,
		COALESCE(SUM(CASE WHEN p.draft = 0 AND p.is_page = 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN p.draft = 0 AND p.is_page = 0 AND p.private = 0 THEN 1 ELSE 0 END), 0), COUNT(p.id)
		FROM categories c LEFT JOIN posts p ON p.category_id = c.id AND p.deleted_at = 0
		WHERE c.id = ? GROUP BY c.id`, id).Scan(&c.ID, &c.Name, &c.Published, &c.Public, &c.Total)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrCategoryNotFound
	}
	return c, err
}

// nameTakenLocked 检查名称是否已被其他分类使用（不区分英文大小写）。
func (s *Store) nameTakenLocked(name string, exceptID int) (bool, error) {
	var id int
	err := s.db.QueryRow(`SELECT id FROM categories WHERE name = ? COLLATE NOCASE AND id <> ?`, name, exceptID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// CreateCategory 新建分类；重名时返回 ErrCategoryDuplicate。
func (s *Store) CreateCategory(name string) (Category, error) {
	name, err := cleanCategoryName(name)
	if err != nil {
		return Category{}, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if taken, err := s.nameTakenLocked(name, 0); err != nil {
		return Category{}, err
	} else if taken {
		return Category{}, ErrCategoryDuplicate
	}
	res, err := s.db.Exec(`INSERT INTO categories (name, created_at) VALUES (?, ?)`, name, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return Category{}, ErrCategoryDuplicate
		}
		return Category{}, err
	}
	id, _ := res.LastInsertId()
	return Category{ID: int(id), Name: name}, nil
}

// RenameCategory 修改分类名称；重名时返回 ErrCategoryDuplicate。
func (s *Store) RenameCategory(id int, name string) error {
	name, err := cleanCategoryName(name)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if taken, err := s.nameTakenLocked(name, id); err != nil {
		return err
	} else if taken {
		return ErrCategoryDuplicate
	}
	res, err := s.db.Exec(`UPDATE categories SET name = ? WHERE id = ?`, name, id)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return ErrCategoryDuplicate
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrCategoryNotFound
	}
	return nil
}

// DeleteCategory 删除分类，其中的文章变为“未分类”（文章本身不会删除）。返回受影响的文章数。
func (s *Store) DeleteCategory(id int) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE posts SET category_id = NULL WHERE category_id = ?`, id)
	if err != nil {
		return 0, err
	}
	moved, _ := res.RowsAffected()
	res, err = tx.Exec(`DELETE FROM categories WHERE id = ?`, id)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrCategoryNotFound
	}
	return int(moved), tx.Commit()
}
