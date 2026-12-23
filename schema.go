package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 退回旧版程序：数据库已经被新版升级过，旧版不认识新的结构，硬写可能弄坏数据，所以不启动并说明怎么办。

var errNewerSchema = errors.New("数据库来自更新版本的 GoBlog")

func (s *Store) checkSchema(dir string) error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v <= len(migrations) {
		return nil
	}
	msg := fmt.Sprintf("（数据库 v%d，这个程序最高支持 v%d），为避免弄坏数据没有打开。数据没有改动。\n"+
		"  办法一（推荐）：换回新版程序。\n", v, len(migrations))
	if p := latestUpgradeBackup(dir); p != "" {
		msg += "  办法二：继续用这个旧版，恢复升级前自动保存的数据库。升级之后写的内容不会在里面，现在的数据库会先另存一份：\n"
		if os.Getenv("GOBLOG_IN_CONTAINER") != "" {
			msg += "    先停掉博客容器，再执行 podman run --rm -v 你的数据目录:/data 旧版镜像 restore " + p + " -y"
		} else {
			msg += "    goblog restore " + p + " -y"
		}
	} else {
		msg += "  办法二：继续用这个旧版，用 goblog restore 恢复一份升级之前的备份。"
	}
	return fmt.Errorf("%w%s", errNewerSchema, msg)
}

// latestUpgradeBackup 返回最近一份升级前自动保存、并且这个版本打得开的数据库。
func latestUpgradeBackup(dir string) string {
	ents, _ := os.ReadDir(backupsDir(dir)) // 按文件名排序，也就是按时间
	for i := len(ents) - 1; i >= 0; i-- {
		n := ents[i].Name()
		p := filepath.Join(backupsDir(dir), n)
		if strings.HasPrefix(n, upgradePrefix) && strings.HasSuffix(n, ".db") && checkBackupDB(p) == nil {
			return p
		}
	}
	return ""
}

// openForRestore 打开数据库准备恢复备份。现在的数据库版本太新打不开时，先把它另存到 backups/，
// 换成一个空的；undo 用于恢复失败时换回原来的数据库。
func openForRestore(cfg *Config) (store *Store, undo func() error, err error) {
	undo = func() error { return nil }
	store, err = OpenStore(cfg.DataDir)
	if !errors.Is(err, errNewerSchema) {
		return store, undo, err
	}
	if pid, ok := runningPID(cfg); ok {
		return nil, undo, fmt.Errorf("数据库是新版程序在用的，新版还在运行（PID %d），请先停掉它", pid)
	}
	db := filepath.Join(cfg.DataDir, "blog.db")
	saved := filepath.Join(backupsDir(cfg.DataDir), safetyPrefix+time.Now().Format("20060102-150405.000")+".db")
	if err := os.MkdirAll(filepath.Dir(saved), 0o750); err != nil {
		return nil, undo, err
	}
	if err := copyDatabase(db, saved); err != nil {
		os.Remove(saved)
		return nil, undo, fmt.Errorf("另存现在的数据库失败，已取消恢复: %w", err)
	}
	remove := func() error {
		var errs []error
		for _, s := range []string{"-wal", "-shm", ""} {
			if err := os.Remove(db + s); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	undo = func() error {
		if err := remove(); err != nil {
			return err
		}
		return copyDatabase(saved, db)
	}
	if err := remove(); err != nil {
		return nil, undo, errors.Join(err, undo())
	}
	fmt.Println("现在的数据库是新版程序的，已另存到", saved)
	if store, err = OpenStore(cfg.DataDir); err != nil {
		return nil, undo, errors.Join(err, undo())
	}
	return store, undo, nil
}
