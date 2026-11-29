package weave

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// editServer 铺好一页 published 的 wiki，并把它从 draft 发出去，让编辑用例只看编辑本身。
func editServer(t *testing.T) (*Server, string, Page) {
	t.Helper()
	srv, data := wikiWebServer(t)
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if _, err := w.PublishPrefix(""); err != nil {
		t.Fatal(err)
	}
	pg, err := w.Read("topics/nginx-502.md")
	if err != nil {
		t.Fatal(err)
	}
	return srv, data, pg
}

// pageHashOf 取当前磁盘 hash，模拟「打开编辑页时拿到的 base_hash」。
func pageHashOf(t *testing.T, data, p string) string {
	t.Helper()
	w := &Wiki{Dir: WikiDir(data), DB: nil}
	body, err := w.readFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return HashBody(body)
}

// TestWikiEditForm 校验编辑页 200，textarea 里是原样正文，并带 base_hash 与 csrf。
func TestWikiEditForm(t *testing.T) {
	srv, _, pg := editServer(t)
	code, hdr, body := get(t, srv, "/wiki/topics/nginx-502.md/edit", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /wiki/topics/nginx-502.md/edit = %d", code)
	}
	if ct := hdr.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	for _, want := range []string{
		`name="base_hash" value="` + pg.Hash + `"`,
		`name="csrf"`,
		`<textarea name="body"`,
		"上游超时导致的 502。",
		`action="/wiki/topics/nginx-502.md/edit"`,
		`href="/wiki/topics/nginx-502.md"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("编辑页缺 %q", want)
		}
	}
}

// TestWikiEditPost 校验带正确 base_hash 的提交 302 回页面，正文真的落盘。
func TestWikiEditPost(t *testing.T) {
	srv, data, pg := editServer(t)
	next := "# nginx 502\n\n上游超时导致的 502，改成人写的版本。见 [[topics/nginx-timeouts|超时与重试]]。\n"
	code, hdr, _ := postRaw(t, srv, "/wiki/topics/nginx-502.md/edit", withCSRFValues(srv, url.Values{
		"body": {next}, "base_hash": {pg.Hash},
	}), "")
	if code != http.StatusFound {
		t.Fatalf("带正确 base_hash = %d，期望 302", code)
	}
	if loc := hdr.Get("Location"); loc != "/wiki/topics/nginx-502.md" {
		t.Fatalf("Location = %q", loc)
	}
	onDisk, err := os.ReadFile(filepath.Join(WikiDir(data), "topics", "nginx-502.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != next {
		t.Fatalf("磁盘正文 = %q", onDisk)
	}
	// 人的编辑不因缺 sources 被降级：这页在编辑前已发布，编辑后仍是 published。
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if got := w.storedStatus("topics/nginx-502.md"); got != PageStatusPublished {
		t.Fatalf("编辑后状态 = %q，期望 published", got)
	}
	// git author 是人的署名。
	if logs := gitLog(t, WikiDir(data), 1); len(logs) == 0 || !strings.Contains(logs[0], wikiAuthorHuman) {
		t.Fatalf("git log = %v", logs)
	}
	// 派生表里的 updated_by 跟 git author 一致，页面顶部才不会自相矛盾。
	pg2, err := w.Read("topics/nginx-502.md")
	if err != nil {
		t.Fatal(err)
	}
	if pg2.UpdatedBy != wikiAuthorHuman {
		t.Fatalf("updated_by = %q，期望 %q", pg2.UpdatedBy, wikiAuthorHuman)
	}
}

// TestWikiEditUsesWeaveAuthor 校验 $WEAVE_AUTHOR 同时写进 git author 与 updated_by。
func TestWikiEditUsesWeaveAuthor(t *testing.T) {
	t.Setenv("WEAVE_AUTHOR", "alice")
	srv, data, pg := editServer(t)
	code, _, _ := postRaw(t, srv, "/wiki/topics/nginx-502.md/edit", withCSRFValues(srv, url.Values{
		"body": {"# nginx 502\n\nalice 改的版本。\n"}, "base_hash": {pg.Hash},
	}), "")
	if code != http.StatusFound {
		t.Fatalf("提交 = %d，期望 302", code)
	}
	if logs := gitLog(t, WikiDir(data), 1); len(logs) == 0 || !strings.Contains(logs[0], "alice") {
		t.Fatalf("git log = %v", logs)
	}
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	after, err := w.Read("topics/nginx-502.md")
	if err != nil {
		t.Fatal(err)
	}
	if after.UpdatedBy != "alice" {
		t.Fatalf("updated_by = %q，期望 alice", after.UpdatedBy)
	}
}

// TestWikiEditConflict 校验过期 base_hash 拿 409，冲突页给出两个版本。
func TestWikiEditConflict(t *testing.T) {
	srv, data, pg := editServer(t)
	// 打开编辑页之后磁盘又被改了一次。
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	theirs := "# nginx 502\n\n磁盘上更新过的版本。\n"
	if _, err := w.Write(WriteOpts{Path: "topics/nginx-502.md", Body: theirs, Force: true}); err != nil {
		t.Fatal(err)
	}
	mine := "# nginx 502\n\n我在编辑页里写的版本。\n"
	code, _, body := postRaw(t, srv, "/wiki/topics/nginx-502.md/edit", withCSRFValues(srv, url.Values{
		"body": {mine}, "base_hash": {pg.Hash},
	}), "")
	if code != http.StatusConflict {
		t.Fatalf("过期 base_hash = %d，期望 409", code)
	}
	for _, want := range []string{"被改过了", "你的版本", "当前磁盘版本", "我在编辑页里写的版本。", "磁盘上更新过的版本。",
		`name="force" value="1"`, "用我的覆盖"} {
		if !strings.Contains(body, want) {
			t.Fatalf("冲突页缺 %q", want)
		}
	}
	// 冲突不得动磁盘。
	if got := pageHashOf(t, data, "topics/nginx-502.md"); got == pg.Hash {
		t.Fatalf("磁盘被回滚成了编辑页打开时的版本")
	}
	// 页面上不该出现逐行 diff 的着色类名。
	if strings.Contains(body, `class="lnrep`) {
		t.Fatal("冲突页不该做逐行 diff")
	}
}

// TestWikiEditForce 校验 force=1 不带 base_hash 时强制覆盖成功。
func TestWikiEditForce(t *testing.T) {
	srv, data, _ := editServer(t)
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if _, err := w.Write(WriteOpts{Path: "topics/nginx-502.md", Body: "# nginx 502\n\n别人后来的版本。\n", Force: true}); err != nil {
		t.Fatal(err)
	}
	forced := "# nginx 502\n\n强制覆盖上去的版本。\n"
	code, hdr, _ := postRaw(t, srv, "/wiki/topics/nginx-502.md/edit", withCSRFValues(srv, url.Values{
		"body": {forced}, "force": {"1"},
	}), "")
	if code != http.StatusFound {
		t.Fatalf("force=1 = %d，期望 302", code)
	}
	if loc := hdr.Get("Location"); loc != "/wiki/topics/nginx-502.md" {
		t.Fatalf("Location = %q", loc)
	}
	onDisk, err := os.ReadFile(filepath.Join(WikiDir(data), "topics", "nginx-502.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != forced {
		t.Fatalf("强制覆盖后磁盘正文 = %q", onDisk)
	}
}

// TestWikiEditRequiresLogin 校验未登录时编辑页跳登录，带上 next。
func TestWikiEditRequiresLogin(t *testing.T) {
	srv := testServer(t)
	srv.Data = t.TempDir()
	if srv.Token == "" {
		t.Fatal("这个用例需要鉴权开着")
	}
	code, hdr, _ := get(t, srv, "/wiki/topics/nginx-502.md/edit", nil)
	if code != http.StatusFound {
		t.Fatalf("未登录 GET 编辑页 = %d，期望 302", code)
	}
	want := "/login?next=" + url.QueryEscape("/wiki/topics/nginx-502.md/edit")
	if loc := hdr.Get("Location"); loc != want {
		t.Fatalf("Location = %q，期望 %q", loc, want)
	}
	// 未登录的 POST 同样先跳登录，不会落到写入口。
	code, _, _ = postRaw(t, srv, "/wiki/topics/nginx-502.md/edit", url.Values{"body": {"x"}}, "")
	if code != http.StatusFound && code != http.StatusForbidden {
		t.Fatalf("未登录 POST 编辑页 = %d", code)
	}
}

// TestWikiEditRejectsEmptyBody 校验空正文 400，并提示改用删除。
func TestWikiEditRejectsEmptyBody(t *testing.T) {
	srv, data, pg := editServer(t)
	before := pageHashOf(t, data, "topics/nginx-502.md")
	code, _, body := postRaw(t, srv, "/wiki/topics/nginx-502.md/edit", withCSRFValues(srv, url.Values{
		"body": {"   \n\t\n"}, "base_hash": {pg.Hash},
	}), "")
	if code != http.StatusBadRequest {
		t.Fatalf("空正文 = %d，期望 400", code)
	}
	if !strings.Contains(body, "正文不能为空") {
		t.Fatalf("400 页缺提示：%q", strings.TrimSpace(body))
	}
	if got := pageHashOf(t, data, "topics/nginx-502.md"); got != before {
		t.Fatal("空正文提交不该改动磁盘")
	}
}

// TestWikiEditKeepsAutoRegion 校验 auto 区块内的文字永远取磁盘版本，区块外取提交的版本。
func TestWikiEditKeepsAutoRegion(t *testing.T) {
	srv, data := wikiWebServer(t)
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	old := "# 带区块的页\n\n人手写的第一段。\n\n" + wikiAutoStart + "\nagent 的旧内容。\n" + wikiAutoEnd + "\n"
	if _, err := w.Write(WriteOpts{Path: "topics/auto.md", Body: old}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.PublishPrefix(""); err != nil {
		t.Fatal(err)
	}
	pg, err := w.Read("topics/auto.md")
	if err != nil {
		t.Fatal(err)
	}
	// 人在编辑页里改了区块外，同时把区块内的字也换掉了。
	submitted := "# 带区块的页\n\n人手写的第一段，改过了。\n\n" + wikiAutoStart + "\n人把区块内改坏了。\n" + wikiAutoEnd + "\n"
	code, _, _ := postRaw(t, srv, "/wiki/topics/auto.md/edit", withCSRFValues(srv, url.Values{
		"body": {submitted}, "base_hash": {pg.Hash},
	}), "")
	if code != http.StatusFound {
		t.Fatalf("带区块的提交 = %d，期望 302", code)
	}
	onDisk, err := os.ReadFile(filepath.Join(WikiDir(data), "topics", "auto.md"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(onDisk)
	if !strings.Contains(got, "人手写的第一段，改过了。") {
		t.Fatalf("区块外的人写内容没落盘：%q", got)
	}
	// 正文里有 auto 标记时人的整页写入不该被 ErrHumanRegion 拦下。
	if got == old {
		t.Fatal("提交根本没落盘")
	}
	if !strings.Contains(got, "agent 的旧内容。") {
		t.Fatalf("auto 区块被人的版本覆盖了：%q", got)
	}
	if strings.Contains(got, "人把区块内改坏了。") {
		t.Fatalf("人的区块内文字被写进磁盘了：%q", got)
	}
	// 人把区块整段删掉时按删除处理。
	pg2, err := w.Read("topics/auto.md")
	if err != nil {
		t.Fatal(err)
	}
	code, _, _ = postRaw(t, srv, "/wiki/topics/auto.md/edit", withCSRFValues(srv, url.Values{
		"body": {"# 带区块的页\n\n区块被删掉了。\n"}, "base_hash": {pg2.Hash},
	}), "")
	if code != http.StatusFound {
		t.Fatalf("删区块的提交 = %d，期望 302", code)
	}
	onDisk, err = os.ReadFile(filepath.Join(WikiDir(data), "topics", "auto.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(onDisk), wikiAutoStart) {
		t.Fatalf("人删掉的区块又回来了：%q", onDisk)
	}
}

// TestWikiEditTooLarge 校验超过 512KB 的正文拿 413。
func TestWikiEditTooLarge(t *testing.T) {
	srv, _, pg := editServer(t)
	code, _, body := postRaw(t, srv, "/wiki/topics/nginx-502.md/edit", withCSRFValues(srv, url.Values{
		"body": {strings.Repeat("a", wikiEditMaxBody+1)}, "base_hash": {pg.Hash},
	}), "")
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超大正文 = %d，期望 413", code)
	}
	if !strings.Contains(body, "512KB") {
		t.Fatalf("413 页缺提示：%q", strings.TrimSpace(body))
	}
}

// TestWikiPageActions 校验登录后页面右上角露出编辑与删除，draft 页多一个发布。
func TestWikiPageActions(t *testing.T) {
	srv, data := wikiWebServer(t)
	// wikiWebServer 的两页都没 sources，写入时就是 draft。
	_, _, page := get(t, srv, "/wiki/topics/nginx-502.md", nil)
	for _, want := range []string{
		`href="/wiki/topics/nginx-502.md/edit">编辑`,
		`action="/wiki/topics/nginx-502.md/delete"`,
		`action="/wiki/topics/nginx-502.md/publish"`,
		`class="del">删除`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("draft 页缺 %q", want)
		}
	}
	// 发布之后不再出现发布按钮。
	if _, err := (&Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}).PublishPrefix(""); err != nil {
		t.Fatal(err)
	}
	_, _, page = get(t, srv, "/wiki/topics/nginx-502.md", nil)
	if strings.Contains(page, "/publish") {
		t.Fatal("published 页不该有发布按钮")
	}
	if !strings.Contains(page, `href="/wiki/topics/nginx-502.md/edit">编辑`) {
		t.Fatal("published 页缺编辑入口")
	}
}
