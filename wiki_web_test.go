package weave

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// wikiWebServer 在临时数据目录里铺好两页互相引用的 wiki。
func wikiWebServer(t *testing.T) (*Server, string) {
	t.Helper()
	srv := testServer(t)
	srv.Token = ""
	data := t.TempDir()
	srv.Data = data
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if _, err := w.Write(WriteOpts{Path: "topics/nginx-502.md",
		Body: "# nginx 502\n\n上游超时导致的 502。见 [[topics/nginx-timeouts|超时与重试]]。\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(WriteOpts{Path: "topics/nginx-timeouts.md",
		Body: "# 超时与重试\n\n返回 [[topics/nginx-502]]，也看看 [[topics/nowhere]]。\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(WikiDir(data), "topics", "nginx-502.md")); err != nil {
		t.Fatal(err)
	}
	return srv, data
}

// TestWikiWebIndex 校验 /wiki 按目录分组并列出页面。
func TestWikiWebIndex(t *testing.T) {
	srv, _ := wikiWebServer(t)
	code, _, body := get(t, srv, "/wiki", nil)
	if code != 200 {
		t.Fatalf("GET /wiki = %d", code)
	}
	for _, want := range []string{"共 2 页", "/wiki/topics/nginx-502.md", "最近修改", "nginx 502"} {
		if !strings.Contains(body, want) {
			t.Fatalf("/wiki 缺 %q", want)
		}
	}
}

// TestWikiWebPage 校验 /wiki/{path} 渲染正文、反链与 sources。
func TestWikiWebPage(t *testing.T) {
	srv, _ := wikiWebServer(t)
	code, hdr, body := get(t, srv, "/wiki/topics/nginx-502.md", nil)
	if code != 200 {
		t.Fatalf("GET /wiki/topics/nginx-502.md = %d", code)
	}
	if ct := hdr.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	for _, want := range []string{
		"<h1>nginx 502</h1>", "被引用 · 1", "/wiki/topics/nginx-timeouts.md",
		`href="/wiki/topics/nginx-timeouts.md"`, "超时与重试",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/wiki/topics/nginx-502.md 缺 %q", want)
		}
	}
	// 页面顶部标题与正文首个 h1 重复时，正文那一个不渲染。
	if n := strings.Count(body, "<h1"); n != 1 {
		t.Fatalf("页面有 %d 个 h1，应该只有页面标题一个", n)
	}
	// 被引用区块在正文之后。
	if i, j := strings.Index(body, `class="box md"`), strings.Index(body, "被引用 ·"); i < 0 || j < i {
		t.Fatalf("被引用区块没有排在正文之下: md=%d back=%d", i, j)
	}
	if strings.Contains(body, `class="md`+" broken") {
		t.Fatal("不应把页面渲染失败")
	}
}

// TestWikiWebRenderLink 校验 [[...]] 渲染成站内链接、代码块里的方括号保持原样。
func TestWikiWebRenderLink(t *testing.T) {
	srv, _ := wikiWebServer(t)
	code, _, body := get(t, srv, "/wiki/topics/nginx-timeouts.md", nil)
	if code != 200 {
		t.Fatalf("GET 超时页 = %d", code)
	}
	if !strings.Contains(body, `<a href="/wiki/topics/nginx-502.md">topics/nginx-502</a>`) {
		t.Fatalf("[[...]] 没有渲染成链接")
	}
	if !strings.Contains(body, `/wiki/topics/nowhere.md`) {
		t.Fatalf("broken 链接也应指向目标地址")
	}
	out := replaceWikiLinks("行内 `[[not-a-link]]` 与围栏:\n```\n[[also-not]]\n```\n")
	if strings.Contains(out, "/wiki/") {
		t.Fatalf("代码里的方括号被误替换: %q", out)
	}
}

// TestWikiWebMissing 校验不存在的页面走 404 页面。
func TestWikiWebMissing(t *testing.T) {
	srv, _ := wikiWebServer(t)
	code, _, body := get(t, srv, "/wiki/topics/nope.md", nil)
	if code != 404 {
		t.Fatalf("GET 缺失页 = %d", code)
	}
	if !strings.Contains(body, "不存在") {
		t.Fatalf("404 页面正文 = %q", body)
	}
}

// TestWikiWebSources 校验 sources 渲染成会话页链接。
func TestWikiWebSources(t *testing.T) {
	srv, data := wikiWebServer(t)
	var sid int64
	if err := srv.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	ref := itoa(sid) + ":0-1"
	if _, err := w.Write(WriteOpts{Path: "topics/src.md",
		Body: "<!-- weave:sources " + ref + ",9999:9 -->\n# 来源页\n"}); err != nil {
		t.Fatal(err)
	}
	code, _, body := get(t, srv, "/wiki/topics/src.md", nil)
	if code != 200 {
		t.Fatalf("GET sources 页 = %d", code)
	}
	// sources 是可回跳的链接：/s/<id>?seq=<起始序号>#e<起始序号>。
	if !strings.Contains(body, `href="/s/`+itoa(sid)+`?seq=0#e0"`) || !strings.Contains(body, ref) {
		t.Fatalf("sources 未链接到 /s/{id}?seq=…#e…")
	}
	if !strings.Contains(body, "来源会话 · 2") {
		t.Fatalf("sources 区块没有带条数的标题")
	}
	if !strings.Contains(body, "broken-source") {
		t.Fatalf("缺失来源应标 broken-source")
	}
}

// TestWikiWebBacklinksEmpty 校验无被引用时给出灰字提示、标题计数为 0。
func TestWikiWebBacklinksEmpty(t *testing.T) {
	srv, data := wikiWebServer(t)
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if _, err := w.Write(WriteOpts{Path: "topics/lonely.md", Body: "# 孤页\n\n没人引用。\n"}); err != nil {
		t.Fatal(err)
	}
	code, _, body := get(t, srv, "/wiki/topics/lonely.md", nil)
	if code != 200 {
		t.Fatalf("GET 孤页 = %d", code)
	}
	for _, want := range []string{"被引用 · 0", "暂无页面引用此处"} {
		if !strings.Contains(body, want) {
			t.Fatalf("孤页缺 %q", want)
		}
	}
}

// TestWikiWebDraftBadge 校验 draft 在列表、详情与反链上的可见标记。
func TestWikiWebDraftBadge(t *testing.T) {
	srv, data := wikiWebServer(t)
	var sid int64
	if err := srv.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if _, err := w.Write(WriteOpts{Path: "topics/verified.md",
		Body: "<!-- weave:sources " + itoa(sid) + ":0-1 -->\n# 已验证\n\n有来源的结论。\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(WriteOpts{Path: "topics/loose.md",
		Body: "# 没来源\n\n引用 [[topics/verified]]。\n"}); err != nil {
		t.Fatal(err)
	}

	// 列表：三页无来源都是 draft，每页标题后一个残章。
	code, _, body := get(t, srv, "/wiki", nil)
	if code != 200 {
		t.Fatalf("GET /wiki = %d", code)
	}
	if n := strings.Count(body, `<span class="tag draft">未验证</span>`); n != 3 {
		t.Fatalf("/wiki 上未验证徽章 %d 个，期望 3", n)
	}

	// 详情：顶部状态徽标变 draft，正文之上多一行提示。
	code, _, body = get(t, srv, "/wiki/topics/loose.md", nil)
	if code != 200 {
		t.Fatalf("GET 草稿页 = %d", code)
	}
	for _, want := range []string{`<span class="tag draft">draft</span>`,
		`<p class="unverified">此页未标注来源，结论未经对话验证。</p>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("草稿详情缺 %q", want)
		}
	}

	// published 页不能出现未验证字样，徽章走原来的样式。
	_, _, body = get(t, srv, "/wiki/topics/verified.md", nil)
	if strings.Contains(body, "未经对话验证") || strings.Contains(body, "未验证") {
		t.Fatal("published 页不应带未验证标记")
	}
	if !strings.Contains(body, `<span class="tag p">published</span>`) {
		t.Fatal("published 页缺顶部状态徽章")
	}
	// 反链里的 draft 源页用灰字，不给链接。
	if !strings.Contains(body, "被引用 · 1") ||
		!strings.Contains(body, `<span class="n">topics/loose.md</span> <span class="n">«topics/verified»</span>`) {
		t.Fatalf("反链里的 draft 页未灰显: %q", body)
	}
}

// TestDropDuplicateH1 校验只去掉与页面标题相同的首个 h1，围栏里的不动。
func TestDropDuplicateH1(t *testing.T) {
	body := "# 标题\n\n正文\n\n## 小节\n"
	if out := string(renderWikiTitle(body, "标题")); strings.Contains(out, "<h1") {
		t.Fatalf("重复 h1 未去除: %q", out)
	}
	if out := string(renderWikiTitle(body, "别的标题")); !strings.Contains(out, ">标题</h1>") {
		t.Fatalf("标题不同的 h1 不该被去掉: %q", out)
	}
	fencedOnly := "```\n# 标题\n```\n\n正文\n"
	if out := string(renderWikiTitle(fencedOnly, "标题")); !strings.Contains(out, "# 标题") {
		t.Fatalf("围栏内的 h1 被误删: %q", out)
	}
	if out := string(renderWikiTitle("```\n# 标题\n```\n\n# 标题\n", "标题")); strings.Contains(out, "<h1") ||
		!strings.Contains(out, "# 标题") {
		t.Fatalf("围栏正文与围栏外的 h1 没分开处理: %q", out)
	}
}

// TestWikiExtract 校验生成的 HTML 里没有未替换的模板占位符。
func TestWikiExtract(t *testing.T) {
	srv, _ := wikiWebServer(t)
	_, _, body := get(t, srv, "/wiki", nil)
	if m := regexp.MustCompile(`\{\{[^}]*\}\}`).FindString(body); m != "" {
		t.Fatalf("页面残留模板占位符 %q", m)
	}
}
