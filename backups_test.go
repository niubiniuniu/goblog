package main

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServerBackups(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/backups")
	csrf := csrfRe.FindStringSubmatch(page)[1]
	if !strings.Contains(page, "服务器上还没有备份") {
		t.Fatal("空列表提示")
	}
	p, _ := app.store.SavePost(Post{Title: "备份前的文章", Content: "原文"})

	// 立即备份（完整）
	code, _ := post(t, c, srv.URL+"/admin/backups/create", url.Values{"csrf": {csrf}, "files": {"1"}})
	if code != http.StatusSeeOther {
		t.Fatalf("创建备份: %d", code)
	}
	list, _ := listBackups(app.dataDir)
	if len(list) != 1 || list[0].Kind != "manual" || !list[0].WithFiles || list[0].Posts < 1 {
		t.Fatalf("备份列表: %+v", list)
	}
	name := list[0].Name
	if fi, _ := os.Stat(filepath.Join(backupsDir(app.dataDir), name)); fi.Mode().Perm() != 0o600 {
		t.Errorf("备份文件权限应为 600: %v", fi.Mode())
	}
	_, page = getPage(t, c, srv.URL+"/admin/backups")
	if !strings.Contains(page, name) || !strings.Contains(page, "手动备份") || !strings.Contains(page, "完整（含附件）") {
		t.Fatal("页面上没有这份备份")
	}

	// 下载
	code, body := getPage(t, c, srv.URL+"/admin/backups/file/"+name)
	if code != 200 || len(body) == 0 || body[0] != 0x1f {
		t.Fatalf("下载: %d", code)
	}
	// 未登录不能下载；乱写的文件名 404
	if code, _ := getPage(t, noRedirectClient(), srv.URL+"/admin/backups/file/"+name); code == 200 {
		t.Fatal("未登录也能下载备份")
	}
	for _, bad := range []string{"..%2Fblog.db", "blog.db", "goblog-full-1.tar.gz"} {
		if code, _ := getPage(t, c, srv.URL+"/admin/backups/file/"+bad); code != 404 {
			t.Errorf("%s: %d", bad, code)
		}
	}

	// 改动之后用服务器上的备份恢复
	app.store.TrashPost(p.ID)
	app.store.SavePost(Post{Title: "备份后才写的", Content: "x"})
	code, _ = post(t, c, srv.URL+"/admin/backups/file/"+name+"/restore", url.Values{"csrf": {csrf}})
	if code != http.StatusSeeOther {
		t.Fatalf("恢复: %d", code)
	}
	if _, err := app.store.PostByID(p.ID); err != nil {
		t.Fatal("恢复后应该回来:", err)
	}
	list, _ = listBackups(app.dataDir)
	var safety string
	for _, b := range list {
		if b.Kind == "safety" {
			safety = b.Name
		}
	}
	if safety == "" {
		t.Fatal("恢复前没有自动保存当前数据库")
	}
	// 恢复前保存的数据库也能再恢复回去
	code, _ = post(t, c, srv.URL+"/admin/backups/file/"+safety+"/restore", url.Values{"csrf": {csrf}})
	if code != http.StatusSeeOther {
		t.Fatalf("恢复回去: %d", code)
	}

	// 删除
	code, _ = post(t, c, srv.URL+"/admin/backups/file/"+name+"/delete", url.Values{"csrf": {csrf}})
	if code != http.StatusSeeOther {
		t.Fatalf("删除: %d", code)
	}
	if _, err := os.Stat(filepath.Join(backupsDir(app.dataDir), name)); !os.IsNotExist(err) {
		t.Fatal("没有删掉")
	}
}

func TestBackupSchedule(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	_, page := getPage(t, c, srv.URL+"/admin/backups")
	csrf := csrfRe.FindStringSubmatch(page)[1]
	if app.store.BackupSchedule().Mode != "off" {
		t.Fatal("默认应关闭")
	}
	code, _ := post(t, c, srv.URL+"/admin/backups/schedule", url.Values{"csrf": {csrf}, "mode": {"daily"}, "hour": {"3"}, "files": {"0"}, "keep": {"2"}})
	if code != http.StatusSeeOther {
		t.Fatalf("保存设置: %d", code)
	}
	b := app.store.BackupSchedule()
	if b.Mode != "daily" || b.Hour != 3 || b.Files || b.Keep != 2 || b.LastRun.IsZero() {
		t.Fatalf("设置: %+v", b)
	}
	// 刚打开时不会立刻补一次
	if app.runScheduledBackup(time.Now()) {
		t.Fatal("刚打开就备份了")
	}
	// 到了第二天 3 点以后：备份一次，同一个时刻不重复
	loc := time.Local
	day := time.Now().In(loc).AddDate(0, 0, 1)
	at := time.Date(day.Year(), day.Month(), day.Day(), 3, 5, 0, 0, loc)
	if !app.runScheduledBackup(at) {
		t.Fatal("到点没有备份")
	}
	if app.runScheduledBackup(at.Add(time.Minute)) {
		t.Fatal("同一个时刻备份了两次")
	}
	list, _ := listBackups(app.dataDir)
	if len(list) != 1 || list[0].Kind != "auto" || list[0].WithFiles {
		t.Fatalf("自动备份: %+v", list)
	}
	// 只保留 2 份
	for i := 1; i <= 3; i++ {
		time.Sleep(1100 * time.Millisecond)
		if !app.runScheduledBackup(at.AddDate(0, 0, i)) {
			t.Fatalf("第 %d 天没有备份", i+1)
		}
	}
	list, _ = listBackups(app.dataDir)
	if len(list) != 2 {
		t.Fatalf("应只保留 2 份自动备份，实际 %d", len(list))
	}
	// 手动备份不会被自动清理
	if _, err := app.createBackup(false, false); err != nil {
		t.Fatal(err)
	}
	pruneAutoBackups(backupsDir(app.dataDir), 1)
	list, _ = listBackups(app.dataDir)
	if len(list) != 2 {
		t.Fatalf("清理后应剩 1 份自动 + 1 份手动，实际 %d", len(list))
	}
	// 每周：下次时间在正确的星期几
	w := BackupSchedule{Mode: "weekly", Hour: 4, Weekday: 0, LastRun: time.Now()}
	if n := w.NextRun(time.Now()); n.Weekday() != time.Sunday || n.Hour() != 4 || !n.After(time.Now()) {
		t.Fatalf("每周下次: %v", n)
	}
	// 恢复备份不会改掉当前的自动备份设置
	old, err := app.createBackup(false, false) // 这份备份里的设置是“每天”
	if err != nil {
		t.Fatal(err)
	}
	app.store.SetBackupSchedule(BackupSchedule{Mode: "weekly", Hour: 5, Weekday: 2, Files: true, Keep: 9})
	if _, err := restoreBackup(app.store, filepath.Join(backupsDir(app.dataDir), old.Name), app.dataDir, app.uploadDir); err != nil {
		t.Fatal(err)
	}
	if b := app.store.BackupSchedule(); b.Mode != "weekly" || b.Keep != 9 {
		t.Fatalf("恢复后自动备份设置被改了: %+v", b)
	}
}
