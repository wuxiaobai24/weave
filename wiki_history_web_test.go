package weave

import (
	"strings"
	"testing"
)

// wikiHistoryServer 在临时数据目录里把同一页写两次，造出两个 commit。
func wikiHistoryServer(t *testing.T) (*Server, string) {
	t.Helper()
	srv := testServer(t)
	srv.Token = ""
	data := t.TempDir()
	srv.Data = data
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if _, err := w.Write(WriteOpts{Path: "projects/weave/ops.md",
		Body: "# ops\n\n## 部署\n\n第一版部署说明。\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(WriteOpts{Path: "projects/weave/ops.md",
		Body: "# ops\n\n## 部署\n\n改过的部署说明，加了一条端口提示。\n"}); err != nil {
		t.Fatal(err)
	}
	return srv, data
}

// TestWikiHistoryPage 校验历史页列出真实 commit、给出 +N/−M，并把 diff 行带上着色 class。
func TestWikiHistoryPage(t *testing.T) {
	srv, _ := wikiHistoryServer(t)
	code, _, body := get(t, srv, "/wiki/projects/weave/ops.md/history", nil)
	if code != 200 {
		t.Fatalf("GET history = %d", code)
	}
	if !strings.Contains(body, "历史 · 2 次提交") {
		t.Fatalf("历史页提交数不对: %s", between(body, `<span class="n">`, "</span>"))
	}
	// 两次写入的 commit message 由 Wiki.commit 生成。
	for _, want := range []string{"create projects/weave/ops.md", "write projects/weave/ops.md"} {
		if !strings.Contains(body, want) {
			t.Fatalf("历史页缺 commit %q", want)
		}
	}
	// 增删行数与 diff 着色都来自 review 已有的 diff 渲染。
	for _, want := range []string{`class="a">+`, `class="d">−`,
		`class="lnrep l-add"`, `class="lnrep l-del"`, `class="lnrep l-ctx"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("历史页缺 %q", want)
		}
	}
}

// TestWikiHistoryEntry 校验「历史」入口只在文件至少两个 commit 时露出。
func TestWikiHistoryEntry(t *testing.T) {
	srv, data := wikiHistoryServer(t)
	_, _, page := get(t, srv, "/wiki/projects/weave/ops.md", nil)
	if !strings.Contains(page, `class="hist" href="/wiki/projects/weave/ops.md/history"`) {
		t.Fatal("两次提交的页面没有历史入口")
	}
	// 只写一次的另一页不该有入口。
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if _, err := w.Write(WriteOpts{Path: "topics/once.md", Body: "# 只写一次\n\n一句话。\n"}); err != nil {
		t.Fatal(err)
	}
	_, _, once := get(t, srv, "/wiki/topics/once.md", nil)
	if strings.Contains(once, `class="hist"`) {
		t.Fatal("单次提交的页面不该有历史入口")
	}
}
