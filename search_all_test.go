package weave

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSearchTemp 把 body 写进 dir 下的 name，返回绝对路径。
func writeSearchTemp(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// searchWikiServer 造一个带三页 wiki 的 serve：一页正文含关键词，一页只有标题含，
// 一页完全不含；另加两条产物覆盖 name 与 title 两种命中路径。
func searchWikiServer(t *testing.T) (*Server, string) {
	t.Helper()
	srv := testServer(t)
	srv.Token = ""
	data := t.TempDir()
	srv.Data = data
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	pages := map[string]string{
		"projects/ops.md":      "# 运维手册\n\n### 2. pkill 会杀掉自己\n\n行首锚定才好使。\n",
		"topics/title-only.md": "# PKILL 专项\n\n正文里没有那个词。\n",
		"topics/unrelated.md":  "# 无关页面\n\n这里什么都没有。\n",
	}
	for p, body := range pages {
		if _, err := w.Write(WriteOpts{Path: p, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	return srv, data
}

// TestSearchWikiHitsBody 校验 wiki 段命中正文并给出可回跳的锚点。
func TestSearchWikiHitsBody(t *testing.T) {
	srv, data := searchWikiServer(t)
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	hits, err := SearchWiki(w, "pkill", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("命中 %d 条，想要 2 条: %+v", len(hits), hits)
	}
	// 路径排序固定：projects/ 在前。
	if hits[0].Path != "projects/ops.md" {
		t.Fatalf("第一条应是 projects/ops.md，得到 %q", hits[0].Path)
	}
	if !strings.Contains(hits[0].Snippet, "pkill") {
		t.Fatalf("摘要里没有关键词: %q", hits[0].Snippet)
	}
	if hits[0].Anchor == "" {
		t.Fatal("正文命中应带锚点")
	}
	// 锚点必须真的挂在页面渲染结果上，否则链接跳不过去。
	pg, err := w.Read("projects/ops.md")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, b := range wikiBlocks(wikiSourceOf(pg.Body, pg.Title)) {
		if b.Anchor == hits[0].Anchor {
			found = true
		}
	}
	if !found {
		t.Fatalf("锚点 %q 不在页面块里", hits[0].Anchor)
	}
	// 只有标题命中的那条没有锚点，摘要退回标题。
	titleOnly := hits[1]
	if titleOnly.Path != "topics/title-only.md" || titleOnly.Anchor != "" {
		t.Fatalf("标题命中形状不对: %+v", titleOnly)
	}
}

// TestSearchWikiLimit 校验 limit 生效，且 limit=0 表示不限。
func TestSearchWikiLimit(t *testing.T) {
	srv, data := searchWikiServer(t)
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	hits, err := SearchWiki(w, "pkill", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("limit=1 应只返回 1 条，得到 %d", len(hits))
	}
}

// TestSearchArtifacts 校验按 name 与 title 都能命中，且不受大小写影响。
func TestSearchArtifacts(t *testing.T) {
	srv, _ := searchWikiServer(t)
	store := &ArtifactStore{DB: srv.DB, Data: srv.Data, Now: srv.Now}
	ctx := context.Background()
	dir := t.TempDir()
	for _, f := range []struct{ name, title, body string }{
		{"demo.html", "产物演示", "<b>1</b>"},
		{"chart.html", "柱状图 DEMO", "<svg></svg>"},
		{"other.txt", "别的文件", "x"},
	} {
		p := writeSearchTemp(t, dir, f.name, f.body)
		if _, err := store.Put(ctx, p, f.title, 0); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := SearchArtifacts(ctx, srv.DB, "demo", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("命中 %d 条，想要 2 条: %+v", len(hits), hits)
	}
	if hits[0].Mime != "text/html" || hits[0].Size == 0 {
		t.Fatalf("产物字段不全: %+v", hits[0])
	}
}

// TestWebSearchSections 校验 /search 分组：会话在前、wiki 居中、产物在后，
// 且 wiki 命中链到页面锚点、产物命中链到 /a/{id}。
func TestWebSearchSections(t *testing.T) {
	srv, _ := searchWikiServer(t)
	store := &ArtifactStore{DB: srv.DB, Data: srv.Data, Now: srv.Now}
	p := writeSearchTemp(t, t.TempDir(), "pkill-report.html", "<b>x</b>")
	if _, err := store.Put(context.Background(), p, "pkill 报告", 0); err != nil {
		t.Fatal(err)
	}
	code, _, body := get(t, srv, "/search?q=pkill", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /search = %d", code)
	}
	iSess, iWiki, iArt := strings.Index(body, "<h3>会话</h3>"),
		strings.Index(body, "<h3>wiki</h3>"), strings.Index(body, "<h3>产物</h3>")
	if iWiki < 0 || iArt < 0 {
		t.Fatalf("缺少 wiki 或产物段: wiki=%d art=%d", iWiki, iArt)
	}
	// 会话段可能为空（fixture 里没有含 pkill 的事件），为空时只要 wiki 在产物之前。
	if iSess >= 0 && !(iSess < iWiki && iWiki < iArt) {
		t.Fatalf("三段顺序不对: 会话=%d wiki=%d 产物=%d", iSess, iWiki, iArt)
	}
	if iSess < 0 && iWiki > iArt {
		t.Fatalf("wiki 段应在产物段之前: wiki=%d 产物=%d", iWiki, iArt)
	}
	if !strings.Contains(body, `href="/wiki/projects/ops.md#a-`) {
		t.Fatal("wiki 命中没有链到锚点")
	}
	if !strings.Contains(body, `href="/a/`) {
		t.Fatal("产物命中没有链到 /a/{id}")
	}
}

// TestWebSearchEmptySectionsSkipped 校验没有命中的段不打印标题。
func TestWebSearchEmptySectionsSkipped(t *testing.T) {
	srv, _ := searchWikiServer(t)
	_, _, body := get(t, srv, "/search?q=pkill", nil)
	if strings.Contains(body, "<h3>产物</h3>") {
		t.Fatal("没有产物命中却打印了产物段")
	}
	_, _, body = get(t, srv, "/search?q=zzzznothing", nil)
	if !strings.Contains(body, "没有命中。") {
		t.Fatal("全空时应给出「没有命中」")
	}
}
