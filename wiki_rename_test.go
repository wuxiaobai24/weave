package weave

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// renameFixture 铺一页被引用的页面与三种链接形态的引用页。
func renameFixture(t *testing.T) (*Wiki, func()) {
	t.Helper()
	w, closer := wikiFixture(t)
	if _, err := w.Write(WriteOpts{Path: "topics/a.md", Body: "# A 页\n\n正文。\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(WriteOpts{Path: "topics/b.md", Body: strings.Join([]string{
		"# B 页",
		"",
		"原样: [[topics/a]]",
		"别名: [[topics/a|A 页别名]]",
		"锚点: [[topics/a#小节]]",
		"行内代码: `[[topics/a]]`",
		"",
		"```md",
		"围栏里的示例: [[topics/a]]",
		"```",
		"",
		"指向别处: [[topics/c]]",
		"",
	}, "\n")}); err != nil {
		t.Fatal(err)
	}
	return w, closer
}

// TestRenameRewritesThreeForms 校验三种链接形态都被改写，行内代码与围栏示例保持原样。
func TestRenameRewritesThreeForms(t *testing.T) {
	w, closer := renameFixture(t)
	defer closer()

	res, err := w.Rename("topics/a.md", "topics/archived/a.md", RenameOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Old != "topics/a.md" || res.New != "topics/archived/a.md" || !res.Stub {
		t.Fatalf("rename result = %+v", res)
	}
	// 普通行里的三种形态各一处，共 3 处；只有一个页面被改到。
	if res.Links != 3 || res.Pages != 1 {
		t.Fatalf("links=%d pages=%d，想要 3 与 1", res.Links, res.Pages)
	}
	body, err := w.readFile("topics/b.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"[[topics/archived/a]]",
		"[[topics/archived/a|A 页别名]]",
		"[[topics/archived/a#小节]]",
		"原样: [[topics/archived/a]]",
		"`[[topics/a]]`",
		"围栏里的示例: [[topics/a]]",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("topics/b.md 缺 %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "原样: [[topics/a]]") {
		t.Fatal("普通行里的旧链接没有被改写")
	}
	// 页面本身移过去了，磁盘上只有新路径有它。
	if _, err := os.Stat(filepath.Join(w.Dir, "topics", "archived", "a.md")); err != nil {
		t.Fatal(err)
	}
}

// TestRenameStub 校验旧路径留下跳转页，且 links 表指向新路径。
func TestRenameStub(t *testing.T) {
	w, closer := renameFixture(t)
	defer closer()

	if _, err := w.Rename("topics/a.md", "topics/archived/a.md", RenameOpts{}); err != nil {
		t.Fatal(err)
	}
	stub, err := w.readFile("topics/a.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# 已移动到 [[topics/archived/a.md|A 页]]", "被重命名，旧链接仍然有效", "2026-01-02"} {
		if !strings.Contains(stub, want) {
			t.Fatalf("跳转页缺 %q:\n%s", want, stub)
		}
	}
	pg, err := w.Read("topics/b.md")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range pg.Links {
		got = append(got, l.To)
	}
	for _, want := range []string{"topics/archived/a.md", "topics/archived/a#小节.md", "topics/c.md"} {
		if !contains(got, want) {
			t.Fatalf("出链 %v 里没有 %q", got, want)
		}
	}
	if !contains(got, "topics/a.md") {
		t.Fatal("跳转页不在出链里")
	}
	back, err := w.Backlinks("topics/archived/a.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(back) == 0 {
		t.Fatal("新路径没有反链，links 表没跟着改")
	}
	for _, l := range back {
		if l.From == "topics/a.md" {
			continue
		}
		if l.To != "topics/archived/a.md" {
			t.Fatalf("反链指向 = %q", l.To)
		}
	}
}

// TestRenameNoRedirect 校验 --no-redirect 不留跳转页，但链接照样被改写。
func TestRenameNoRedirect(t *testing.T) {
	w, closer := renameFixture(t)
	defer closer()

	res, err := w.Rename("topics/a.md", "topics/archived/a.md", RenameOpts{NoRedirect: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stub || res.Links != 3 || res.Pages != 1 {
		t.Fatalf("result = %+v，想要 Stub=false links=3 pages=1", res)
	}
	if _, err := w.readFile("topics/a.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("旧路径应当不存在，实际 err=%v", err)
	}
	body, err := w.readFile("topics/b.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "[[topics/archived/a#小节]]") {
		t.Fatalf("链接没有改写到新路径:\n%s", body)
	}
}

// TestRenameTargetExists 校验目标已存在时拒绝覆盖，磁盘上两份内容都还在。
func TestRenameTargetExists(t *testing.T) {
	w, closer := renameFixture(t)
	defer closer()

	_, err := w.Rename("topics/a.md", "topics/b.md", RenameOpts{})
	if !errors.Is(err, ErrTargetExists) {
		t.Fatalf("err = %v，想要 ErrTargetExists", err)
	}
	body, err := w.readFile("topics/b.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "# B 页") {
		t.Fatal("目标页面被覆盖了")
	}
	if _, err := w.readFile("topics/a.md"); err != nil {
		t.Fatalf("源页面不该被动: %v", err)
	}
}

// TestRenameBadPath 校验上跳与绝对路径都按非法路径拒绝。
func TestRenameBadPath(t *testing.T) {
	w, closer := renameFixture(t)
	defer closer()

	for _, bad := range []string{"../evil.md", "/abs/evil.md"} {
		if _, err := w.Rename("topics/a.md", bad, RenameOpts{}); err == nil {
			t.Fatalf("Rename 到 %q 应当失败", bad)
		}
	}
	// 源路径不合法同样拒绝。
	if _, err := w.Rename("../evil.md", "topics/x.md", RenameOpts{}); err == nil {
		t.Fatal("非法源路径应当失败")
	}
}

// TestRenameKeepsStatus 校验改名不改页面状态：draft 移过去还是 draft。
func TestRenameKeepsStatus(t *testing.T) {
	w, closer := renameFixture(t)
	defer closer()

	if _, err := w.Write(WriteOpts{Path: "topics/d.md", Body: "# D 页\n\n无来源。\n"}); err != nil {
		t.Fatal(err)
	}
	if got := w.storedStatus("topics/d.md"); got != PageStatusDraft {
		t.Fatalf("写入后状态 = %q，想要 draft", got)
	}
	if _, err := w.Rename("topics/d.md", "topics/moved/d.md", RenameOpts{NoRedirect: true}); err != nil {
		t.Fatal(err)
	}
	if got := w.storedStatus("topics/moved/d.md"); got != PageStatusDraft {
		t.Fatalf("改名后状态 = %q，想要 draft", got)
	}
}


// TestWikiWebRename 校验编辑页上的改名入口：302 到新页，失败按 400 回原页。
func TestWikiWebRename(t *testing.T) {
	srv, data := wikiWebServer(t)
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}

	// 编辑页要有改名输入框，默认值是当前路径。
	code, _, body := get(t, srv, "/wiki/topics/nginx-502.md/edit", nil)
	if code != http.StatusOK {
		t.Fatalf("GET 编辑页 = %d", code)
	}
	for _, want := range []string{`action="/wiki/topics/nginx-502.md/rename"`, `name="new_path"`,
		`value="topics/nginx-502.md"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("编辑页缺 %q", want)
		}
	}

	code, hdr, _ := postFormBody(t, srv, "/wiki/topics/nginx-502.md/rename",
		url.Values{"new_path": {"topics/archived/nginx-502.md"}})
	if code != http.StatusFound || hdr.Get("Location") != "/wiki/topics/archived/nginx-502.md" {
		t.Fatalf("改名 = %d Location=%q", code, hdr.Get("Location"))
	}
	if _, err := os.Stat(filepath.Join(WikiDir(data), "topics", "archived", "nginx-502.md")); err != nil {
		t.Fatal(err)
	}
	pg, err := w.Read("topics/nginx-timeouts.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(pg.Links) == 0 || pg.Links[0].To != "topics/archived/nginx-502.md" {
		t.Fatalf("引用页的链接 = %+v", pg.Links)
	}

	// 目标已存在：400，页面留在原路径，错误原因写在编辑页上。
	code, _, body = postFormBody(t, srv, "/wiki/topics/archived/nginx-502.md/rename",
		url.Values{"new_path": {"topics/nginx-timeouts.md"}})
	if code != http.StatusBadRequest {
		t.Fatalf("撞名 = %d，想要 400", code)
	}
	if !strings.Contains(body, "目标路径上已经有页面") {
		t.Fatalf("400 页没有给出原因: %s", body)
	}
	if _, err := os.Stat(filepath.Join(WikiDir(data), "topics", "nginx-timeouts.md")); err != nil {
		t.Fatal("撞名时目标页被动过了")
	}

	// 非法路径同样是 400。
	code, _, _ = postFormBody(t, srv, "/wiki/topics/archived/nginx-502.md/rename",
		url.Values{"new_path": {"../escape.md"}})
	if code != http.StatusBadRequest {
		t.Fatalf("上跳路径 = %d，想要 400", code)
	}
}
