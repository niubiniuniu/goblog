package main

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestEditConflict(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	p, _ := app.store.SavePost(Post{Title: "原标题", Content: "第一行\n第二行"})
	edit := srv.URL + "/admin/edit/1"
	revRe := regexp.MustCompile(`name="base_rev" value="([0-9a-f]+)"`)
	_, page := getPage(t, c, edit)
	csrf, rev := csrfRe.FindStringSubmatch(page)[1], revRe.FindStringSubmatch(page)[1]
	form := func(title, content, rev string) url.Values {
		return url.Values{"csrf": {csrf}, "title": {title}, "content": {content}, "base_rev": {rev}, "date": {p.CreatedAt.Local().Format("2006-01-02T15:04")},
			"has_comments_field": {"1"}, "comments_on": {"on"}}
	}
	// 手机上先保存（同一秒内也要能发现）
	if code, _ := post(t, c, edit, form("原标题", "第一行\r\n手机改的", rev)); code != http.StatusSeeOther {
		t.Fatalf("第一次保存: %d", code)
	}
	// 连点两次保存，内容一样：不算冲突
	if code, _ := post(t, c, edit, form("原标题", "第一行\r\n手机改的", rev)); code != http.StatusSeeOther {
		t.Fatalf("重复提交不该提示冲突: %d", code)
	}
	// 电脑上再保存：提示冲突，不改动已有内容
	code, body := post(t, c, edit, form("电脑标题", "第一行\r\n电脑改的", rev))
	if code != http.StatusConflict {
		t.Fatalf("应提示冲突: %d", code)
	}
	for _, want := range []string{"在别处改过", "用我的内容保存", "手机", "电脑", "原标题", `data-base="` + rev + `"`, `data-unsaved="1"`} {
		if !strings.Contains(body, want) {
			t.Errorf("冲突页缺少 %q", want)
		}
	}
	if cur, _ := app.store.PostByID(1); normText(cur.Content) != "第一行\n手机改的" {
		t.Fatalf("冲突时不该保存: %q", cur.Content)
	}
	// 标题为空的错误页也不能把指纹换成新的
	if _, body := post(t, c, edit, form("", "x", rev)); revRe.FindStringSubmatch(body)[1] != rev {
		t.Error("校验不通过时应保留原来的指纹")
	}
	// 在冲突页再点保存：用我的，别处的版本留在历史里
	if code, _ := post(t, c, edit, form("电脑标题", "第一行\r\n电脑改的", revRe.FindStringSubmatch(body)[1])); code != http.StatusSeeOther {
		t.Fatalf("确认后应保存: %d", code)
	}
	revs, _ := app.store.Revisions(1)
	found := false
	for _, r := range revs {
		if full, _ := app.store.Revision(1, r.ID); strings.Contains(full.Content, "手机改的") {
			found = true
		}
	}
	if cur, _ := app.store.PostByID(1); cur.Title != "电脑标题" || !found {
		t.Fatalf("覆盖保存不对: %q 历史里有别处的版本=%v", cur.Title, found)
	}
	// 只改了状态（批量设为非公开）也算
	_, page = getPage(t, c, edit)
	rev = revRe.FindStringSubmatch(page)[1]
	app.store.db.Exec(`UPDATE posts SET private = 1 WHERE id = 1`)
	if code, body := post(t, c, edit, form("电脑标题", "新内容", rev)); code != http.StatusConflict || !strings.Contains(body, "登录后才能看") {
		t.Errorf("状态在别处改过应提示: %d", code)
	}
}

// 别人反复请求、输错验证码，不能让主人登不进去。
func TestLoginNotBlockedByOthers(t *testing.T) {
	m := newOTPManager()
	now := time.Now()
	m.now = func() time.Time { return now }
	const mail = "a@x.com"
	owner, bad := otpClient{token: "own", source: "1.1.1.1"}, otpClient{token: "bad", source: "9.9.9.9"}
	code, _, err := m.issue(mail, owner, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.issue(mail, bad, 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		m.verify(mail, bad, "000000")
	}
	if m.verify(mail, bad, code) {
		t.Fatal("验证码不能在别的浏览器里用")
	}
	if !m.verify(mail, owner, code) {
		t.Fatal("别人输错后，主人的验证码应仍然有效")
	}
	// 一个来源最多 5 次，主人还能请求
	n := 1
	for i := 0; i < 10; i++ {
		now = now.Add(61 * time.Second)
		if _, _, err := m.issue(mail, bad, time.Minute); err == nil {
			n++
		}
	}
	if n != otpPerClientHour {
		t.Fatalf("同一来源发了 %d 次", n)
	}
	if _, _, err := m.issue(mail, owner, time.Minute); err != nil {
		t.Fatal("主人应能再请求")
	}
	// 很多来源一起刷满总数：登录过的设备仍然可以
	for i := 0; i < 20; i++ {
		m.issue(mail, otpClient{token: "x", source: "s" + itoaInt(i)}, time.Minute)
	}
	if _, _, err := m.issue(mail, otpClient{token: "y", source: "new"}, time.Minute); err != errOTPTooSoon {
		t.Fatal("陌生设备合计应有上限")
	}
	if _, _, err := m.issue(mail, otpClient{token: "z", source: "device:1", known: true}, time.Minute); err != nil {
		t.Fatal("登录过的设备不应受影响")
	}
}

func TestKnownDevice(t *testing.T) {
	app, srv, sent, _ := newTestApp(t)
	c, _ := login(t, srv.URL, sent, false, "test")
	u, _ := url.Parse(srv.URL)
	req := func(email string) bool {
		r, _ := http.NewRequest("GET", srv.URL, nil)
		r.RemoteAddr = "127.0.0.1:1"
		for _, ck := range c.Jar.Cookies(u) {
			r.AddCookie(ck)
		}
		return app.loginClient(r, email).known
	}
	if !req("admin@example.com") || req("other@example.com") {
		t.Fatal("只对登录过的邮箱有效")
	}
	// 本机 IP 被锁，登录过的设备不受影响，陌生浏览器仍然被拦
	for i := 0; i < 5; i++ {
		app.limiter.fail("127.0.0.1")
	}
	c.Jar.SetCookies(u, []*http.Cookie{{Name: sessionCookie, Value: "", MaxAge: -1, Path: "/"}})
	send := func(c *http.Client) int {
		r, err := c.PostForm(srv.URL+"/login/code", url.Values{"email": {"admin@example.com"}})
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if a, b := send(c), send(noRedirectClient()); a != 200 || b != 429 {
		t.Fatalf("登录过的设备 %d，陌生浏览器 %d", a, b)
	}
	for in, want := range map[string]string{"1.2.3.4": "1.2.3.4", "2001:db8:1:2:3::4": "2001:db8:1:2::/64", "::ffff:1.2.3.4": "::ffff:1.2.3.4", "x": "x"} {
		if got := ipBucket(in); got != want {
			t.Errorf("ipBucket(%s) = %s", in, got)
		}
	}
}

func TestNewerDatabase(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.SavePost(Post{Title: "升级前", Content: "x"})
	old := filepath.Join(backupsDir(dir), upgradePrefix+"20260101-000000.000.db")
	os.MkdirAll(filepath.Dir(old), 0o750)
	if err := s.BackupTo(old); err != nil {
		t.Fatal(err)
	}
	s.SavePost(Post{Title: "升级后", Content: "y"})
	if _, err := s.db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = OpenStore(dir)
	if !errors.Is(err, errNewerSchema) || !strings.Contains(err.Error(), old) {
		t.Fatalf("应拒绝打开并提示怎么办: %v", err)
	}
	cfg := defaultConfig()
	cfg.DataDir, cfg.PidFile = dir, filepath.Join(dir, "none.pid")

	// 备份文件不对：恢复失败，原来的数据库要换回来
	junk := filepath.Join(dir, "junk.db")
	os.WriteFile(junk, []byte("不是备份"), 0o600)
	if err := cmdRestore(cfg, []string{junk, "-y"}); err == nil {
		t.Fatal("应该失败")
	}
	if _, err = OpenStore(dir); !errors.Is(err, errNewerSchema) {
		t.Fatalf("恢复失败后应保持原来的数据库: %v", err)
	}
	// 按提示恢复
	if err := cmdRestore(cfg, []string{old, "-y"}); err != nil {
		t.Fatal(err)
	}
	if s, err = OpenStore(dir); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n, _, _, _ := s.Stats(); n != 1 {
		t.Fatalf("应只有升级前的 1 篇，得到 %d", n)
	}
	ents, _ := filepath.Glob(filepath.Join(backupsDir(dir), safetyPrefix+"*.db"))
	if len(ents) < 2 {
		t.Fatalf("新版数据库应另存一份: %v", ents)
	}
}

func TestRestoreDBOnlyWithMovedFiles(t *testing.T) {
	app, srv, _, _ := newTestApp(t)
	s := app.store
	for _, n := range []string{"used.txt", "trashed.txt", "lost.txt"} {
		putUpload(t, app, n, n)
	}
	s.SyncAttachments(app.uploadDir)
	id := func(p string) int {
		var id int
		s.db.QueryRow(`SELECT id FROM attachments WHERE path = ?`, p).Scan(&id)
		return id
	}
	must := func(_ Attachment, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.TrashAttachment(app.uploadDir, app.trashDir, id("trashed.txt")))
	must(s.TrashAttachment(app.uploadDir, app.trashDir, id("lost.txt")))
	s.db.Exec(`UPDATE attachments SET deleted_at = 1000 WHERE deleted_at > 0`) // 很久以前删的
	backup := filepath.Join(t.TempDir(), "b.db")
	if err := s.BackupTo(backup); err != nil {
		t.Fatal(err)
	}
	// 备份之后：在用的删了，删了的恢复了，一个彻底删除，又上传并删除了一个新的
	must(s.TrashAttachment(app.uploadDir, app.trashDir, id("used.txt")))
	must(s.RestoreAttachment(app.uploadDir, app.trashDir, id("trashed.txt")))
	must(s.PurgeAttachment(app.trashDir, id("lost.txt")))
	putUpload(t, app, "later.txt", "later")
	s.SyncAttachments(app.uploadDir)
	must(s.TrashAttachment(app.uploadDir, app.trashDir, id("later.txt")))

	if _, err := restoreBackup(s, backup, app.dataDir, app.uploadDir); err != nil {
		t.Fatal(err)
	}
	app.purgeExpiredTrash()
	list, _ := s.Attachments()
	if len(list) != 1 || list[0].Path != "used.txt" {
		t.Fatalf("附件列表: %+v", list)
	}
	tr, _ := s.TrashedAttachments()
	got := map[string]bool{}
	for _, a := range tr {
		got[a.Path] = true
		if _, err := os.Stat(trashPath(app.trashDir, a.Path)); err != nil {
			t.Errorf("回收站里的 %s 没有文件", a.Path)
		}
	}
	if len(got) != 2 || !got["trashed.txt"] || !got["later.txt"] {
		t.Fatalf("回收站: %v", got)
	}
	for n, want := range map[string]int{"used.txt": 200, "trashed.txt": 404, "later.txt": 404} {
		if c, _ := statusOf(t, noRedirectClient(), srv.URL+"/uploads/"+n); c != want {
			t.Errorf("%s: %d，应为 %d", n, c, want)
		}
	}
}
