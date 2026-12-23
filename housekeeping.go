package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 日常清理：日志文件不让它一直变大；程序中途被杀掉时留下的临时文件，下次启动时删掉。

const (
	maxLogSize  = 10 << 20 // 日志超过 10 MB 时
	keepLogSize = 5 << 20  // 只留下最近的 5 MB
)

// ownsLog 判断日志是不是写到这个文件里（goblog start 启动的）。
// 容器里和直接 goblog run 时，日志输出到终端，不归这里管。
func ownsLog(logFile string) bool {
	out, err := os.Stderr.Stat()
	if err != nil || !out.Mode().IsRegular() {
		return false
	}
	fi, err := os.Stat(logFile)
	return err == nil && os.SameFile(out, fi)
}

// trimLog 日志超过 max 时只保留最后 keep 字节，从完整的一行开始。
// 原地改写而不是换新文件：进程手里打开的一直是这个文件，追加写入会自动接在后面。
func trimLog(p string, max, keep int64) error {
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() <= max {
		return err
	}
	tail, err := io.ReadAll(io.NewSectionReader(f, fi.Size()-keep, keep))
	if err != nil {
		return err
	}
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	// 用追加方式写回：这期间别的 goroutine 写的日志也不会被盖掉
	w, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	defer w.Close()
	_, err = w.Write(append([]byte(fmt.Sprintf("（日志超过 %s，更早的内容已自动清理）\n", humanSize(max))), tail...))
	return err
}

// cleanTempFiles 删除 before 之前留下的临时文件（备份、恢复、上传到一半时程序被杀掉）。
func cleanTempFiles(dataDir string, before time.Time) {
	remove := func(p string) {
		if fi, err := os.Lstat(p); err == nil && fi.ModTime().Before(before) {
			_ = os.RemoveAll(p)
		}
	}
	for _, pat := range []string{".backup-*.db*", ".restore-*", ".upload-restore-*", filepath.Join("backups", ".tmp-backup-*")} {
		list, _ := filepath.Glob(filepath.Join(dataDir, pat))
		for _, p := range list {
			remove(p)
		}
	}
	_ = filepath.WalkDir(filepath.Join(dataDir, "uploads"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.Type().IsRegular() && strings.HasPrefix(d.Name(), uploadTmpPrefix) {
			remove(p)
		}
		return nil
	})
}
