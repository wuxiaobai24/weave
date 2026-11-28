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
		"<h1>nginx 502</h1>", "反链 backlinks", "/wiki/topics/nginx-timeouts.md",
		`href="/wiki/topics/nginx-timeouts.md"`, "超时与重试",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/wiki/topics/nginx-502.md 缺 %q", want)
		}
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
	if !strings.Contains(body, `href="/s/`+itoa(sid)+`"`) || !strings.Contains(body, ref) {
		t.Fatalf("sources 未链接到 /s/{id}")
	}
	if !strings.Contains(body, "broken-source") {
		t.Fatalf("缺失来源应标 broken-source")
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
