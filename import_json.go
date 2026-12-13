package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// 旧版本（JSON 文件存储）的数据格式，仅用于自动导入。
type legacyPost struct {
	ID        int       `json:"id"`
	Slug      string    `json:"slug"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Tags      []string  `json:"tags"`
	Draft     bool      `json:"draft"`
	IsPage    bool      `json:"is_page"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type legacyDB struct {
	Settings struct {
		Title        string `json:"title"`
		Subtitle     string `json:"subtitle"`
		Author       string `json:"author"`
		BaseURL      string `json:"base_url"`
		Footer       string `json:"footer"`
		PostsPerPage int    `json:"posts_per_page"`
	} `json:"settings"`
	Auth struct {
		SessionSecret string `json:"session_secret"`
	} `json:"auth"`
	Posts []legacyPost `json:"posts"`
}

// importLegacyJSON：如果数据目录里有旧版 blog.json，且数据库还是空的，就把数据导入，
// 导入成功后把 blog.json 改名为 blog.json.imported（不会删除）。
func (s *Store) importLegacyJSON(dir string) error {
	path := filepath.Join(dir, "blog.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM posts`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		log.Printf("发现 %s，但数据库里已有数据，跳过导入", path)
		return nil
	}
	var old legacyDB
	if err := json.Unmarshal(data, &old); err != nil {
		return err
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	st := old.Settings
	kv := map[string]string{
		"title": st.Title, "subtitle": st.Subtitle, "author": st.Author,
		"base_url": st.BaseURL, "footer": st.Footer, "posts_per_page": strconv.Itoa(st.PostsPerPage),
	}
	if len(old.Auth.SessionSecret) >= 32 {
		kv["session_secret"] = old.Auth.SessionSecret
	}
	if st.Title == "" {
		delete(kv, "title")
	}
	for k, v := range kv {
		if err := setSetting(tx, k, v); err != nil {
			return err
		}
	}
	for _, p := range old.Posts {
		h, sum := renderPost(p.Content)
		if p.CreatedAt.IsZero() {
			p.CreatedAt = time.Now()
		}
		if p.UpdatedAt.IsZero() {
			p.UpdatedAt = p.CreatedAt
		}
		slug := p.Slug
		if slug == "" {
			slug = strconv.Itoa(p.ID)
		}
		if _, err := tx.Exec(`INSERT INTO posts (id, slug, title, content, html, summary, draft, is_page, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, slug, p.Title, p.Content, h, sum, p.Draft, p.IsPage, p.CreatedAt.Unix(), p.UpdatedAt.Unix()); err != nil {
			return err
		}
		if err := writeTags(tx, p.ID, p.Tags); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := os.Rename(path, path+".imported"); err != nil {
		log.Printf("导入完成，但重命名 %s 失败: %v", path, err)
	}
	log.Printf("已从旧版 blog.json 导入 %d 篇内容到 SQLite（原文件已改名为 blog.json.imported）", len(old.Posts))
	return nil
}
