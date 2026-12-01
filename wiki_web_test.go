package weave

import (
	"net/http"
	"net/url"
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

// draftPage 在临时 wiki 里写一页无 sources 的页面，返回它落成的 draft。
func draftPage(t *testing.T, srv *Server, data, p string) {
	t.Helper()
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	res, err := w.Write(WriteOpts{Path: p, Body: "# " + p + "\n\n没有 sources 的正文。\n"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PageStatusDraft {
		t.Fatalf("%s 写入后状态 = %q，期望 draft", p, res.Status)
	}
}

// publishBaseline 把铺场页面自带的 draft 先发出去，让后续断言只看到本用例写的那几页。
// wikiWebServer 的两页没有 sources，写入时同样是 draft。
func publishBaseline(t *testing.T, srv *Server, data string) {
	t.Helper()
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if _, err := w.PublishPrefix(""); err != nil {
		t.Fatal(err)
	}
	if n := w.CountDrafts(); n != 0 {
		t.Fatalf("铺场后还剩 %d 页 draft", n)
	}
}

// TestWikiPublishOnlyChangesStatus 校验发布只改 pages.status，正文与 git 都不动。
func TestWikiPublishOnlyChangesStatus(t *testing.T) {
	srv, data := wikiWebServer(t)
	publishBaseline(t, srv, data)
	draftPage(t, srv, data, "topics/p1.md")
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	before, err := w.readFile("topics/p1.md")
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.Publish("topics/p1.md")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Published || res.From != PageStatusDraft || !res.NoSources {
		t.Fatalf("发布结果 = %+v", res)
	}
	after, err := w.readFile("topics/p1.md")
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatal("发布改了正文")
	}
	if got := w.storedStatus("topics/p1.md"); got != PageStatusPublished {
		t.Fatalf("发布后 storedStatus = %q", got)
	}
	if n := w.CountDrafts(); n != 0 {
		t.Fatalf("发布后 draft 数 = %d，期望 0", n)
	}
}

// TestWikiPublishMissing 校验发布不存在的页面返回 ErrPageNotFound。
func TestWikiPublishMissing(t *testing.T) {
	srv, data := wikiWebServer(t)
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if _, err := w.Publish("topics/nope.md"); err == nil || !strings.Contains(err.Error(), "page not found") {
		t.Fatalf("发布缺失页 error = %v", err)
	}
}

// TestWikiPublishPrefix 校验 --all 只发 draft，prefix 收窄范围。
func TestWikiPublishPrefix(t *testing.T) {
	srv, data := wikiWebServer(t)
	publishBaseline(t, srv, data)
	draftPage(t, srv, data, "topics/a1.md")
	draftPage(t, srv, data, "topics/a2.md")
	draftPage(t, srv, data, "projects/b1.md")
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	list, err := w.PublishPrefix("topics/")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("prefix 发布 %d 页，期望 2", len(list))
	}
	if got := w.storedStatus("projects/b1.md"); got != PageStatusDraft {
		t.Fatalf("prefix 之外的页被发了: %q", got)
	}
	rest, err := w.PublishPrefix("")
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 1 || rest[0].Path != "projects/b1.md" {
		t.Fatalf("全量发布 = %+v", rest)
	}
}

// TestWikiDelete 校验删除清掉文件、git 里留 commit、索引里不留行。
func TestWikiDelete(t *testing.T) {
	srv, data := wikiWebServer(t)
	draftPage(t, srv, data, "topics/gone.md")
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if err := w.Delete("topics/gone.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(WikiDir(data), "topics", "gone.md")); !os.IsNotExist(err) {
		t.Fatalf("文件还在: %v", err)
	}
	logs := gitLog(t, WikiDir(data), 1)
	if len(logs) == 0 || !strings.Contains(logs[0], "delete topics/gone.md") {
		t.Fatalf("git log = %v", logs)
	}
	var n int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM pages WHERE path='topics/gone.md'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("索引里还留着 %d 行", n)
	}
	if _, err := w.Read("topics/gone.md"); err == nil {
		t.Fatal("删除后还能读到这一页")
	}
}

// TestWikiIndexDraftsOnly 校验 ?status=draft 只列 draft，标题带条数，卡片有两个动作按钮。
func TestWikiIndexDraftsOnly(t *testing.T) {
	srv, data := wikiWebServer(t)
	publishBaseline(t, srv, data)
	draftPage(t, srv, data, "topics/loose.md")
	code, _, body := get(t, srv, "/wiki?status=draft", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /wiki?status=draft = %d", code)
	}
	for _, want := range []string{
		"待确认 <span class=\"n\">· 1</span>",
		"/wiki/topics/loose.md/publish", "/wiki/topics/loose.md/delete",
		`data-confirm="`, "confirm(",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/wiki?status=draft 缺 %q", want)
		}
	}
	// published 页不该出现在待确认列表里。
	if strings.Contains(body, "/wiki/topics/nginx-502.md/publish") {
		t.Fatal("待确认列表里混进了 published 页")
	}
	// 全部页面视图不出动作按钮。
	_, _, all := get(t, srv, "/wiki", nil)
	if strings.Contains(all, "/publish") {
		t.Fatal("全部页面视图不该出现发布按钮")
	}
}

// TestWikiNavDraftBadge 校验导航角标带 draft 数字，清零后不再出现。
func TestWikiNavDraftBadge(t *testing.T) {
	srv, data := wikiWebServer(t)
	_, _, body := get(t, srv, "/wiki", nil)
	if !strings.Contains(body, `<a class="on" href="/wiki">wiki<span class="badge">2</span></a>`) {
		t.Fatalf("/wiki 导航角标缺失")
	}
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if _, err := w.PublishPrefix(""); err != nil {
		t.Fatal(err)
	}
	_, _, body = get(t, srv, "/wiki", nil)
	if strings.Contains(body, `<span class="badge">`) {
		t.Fatal("draft 清零后导航角标还在")
	}
}

// TestWikiPublishPost 校验 POST 发布：CSRF 拦得住，通过后 302 回待确认列表。
func TestWikiPublishPost(t *testing.T) {
	srv, data := wikiWebServer(t)
	draftPage(t, srv, data, "topics/loose.md")
	target := "/wiki/topics/loose.md/publish"

	if code, _, _ := postRaw(t, srv, target, url.Values{}, ""); code != http.StatusForbidden {
		t.Fatalf("无令牌 = %d，期望 403", code)
	}
	code, hdr, _ := postRaw(t, srv, target, withCSRFValues(srv, nil), "")
	if code != http.StatusFound {
		t.Fatalf("带令牌 = %d，期望 302", code)
	}
	if loc := hdr.Get("Location"); !strings.HasPrefix(loc, "/wiki?status=draft") {
		t.Fatalf("Location = %q", loc)
	}
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	if got := w.storedStatus("topics/loose.md"); got != PageStatusPublished {
		t.Fatalf("POST 后状态 = %q", got)
	}
}

// TestWikiDeletePost 校验 POST 删除：CSRF 拦得住，通过后文件与索引一起消失。
func TestWikiDeletePost(t *testing.T) {
	srv, data := wikiWebServer(t)
	draftPage(t, srv, data, "topics/gone.md")
	target := "/wiki/topics/gone.md/delete"

	if code, _, _ := postRaw(t, srv, target, url.Values{}, ""); code != http.StatusForbidden {
		t.Fatalf("无令牌 = %d，期望 403", code)
	}
	code, hdr, _ := postRaw(t, srv, target, withCSRFValues(srv, nil), "")
	if code != http.StatusFound || hdr.Get("Location") != "/wiki" {
		t.Fatalf("删除 = %d %q", code, hdr.Get("Location"))
	}
	if _, err := os.Stat(filepath.Join(WikiDir(data), "topics", "gone.md")); !os.IsNotExist(err) {
		t.Fatalf("文件还在: %v", err)
	}
	logs := gitLog(t, WikiDir(data), 1)
	if len(logs) == 0 || !strings.Contains(logs[0], "delete topics/gone.md") {
		t.Fatalf("git log = %v", logs)
	}
}

// TestWikiWebConfirm 校验「确认结论」按钮与确认后的展示。
func TestWikiWebConfirm(t *testing.T) {
	srv, data := wikiWebServer(t)
	var sid int64
	if err := srv.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	var fp string
	if err := srv.DB.QueryRow(`SELECT fp FROM events WHERE sid=? AND seq=0`, sid).Scan(&fp); err != nil {
		t.Fatal(err)
	}
	ref := itoa(sid) + ":0@" + fp[:8]
	if _, err := w.Write(WriteOpts{Path: "topics/strong.md",
		Body: "<!-- weave:sources " + ref + " -->\n# 强引用\n\n有指纹的结论。\n"}); err != nil {
		t.Fatal(err)
	}

	// published 未确认：露出确认按钮与「未确认」标记。
	code, _, body := get(t, srv, "/wiki/topics/strong.md", nil)
	if code != 200 {
		t.Fatalf("GET 强引用页 = %d", code)
	}
	for _, want := range []string{"/wiki/topics/strong.md/confirm", "确认结论", "未确认"} {
		if !strings.Contains(body, want) {
			t.Fatalf("未确认的 published 页缺 %q", want)
		}
	}

	code, _ = postForm(t, srv, "/wiki/topics/strong.md/confirm", url.Values{})
	if code != http.StatusFound {
		t.Fatalf("POST confirm = %d", code)
	}
	_, _, body = get(t, srv, "/wiki/topics/strong.md", nil)
	if !strings.Contains(body, "确认") || strings.Contains(body, ">未确认<") {
		t.Fatalf("确认后页面没有换成已确认标记")
	}
	if got := w.storedStatus("topics/strong.md"); got != PageStatusPublished {
		t.Fatalf("确认不该改状态: %q", got)
	}

	// draft 页上没有确认按钮：还没到「人可以认可」这一步。
	get(t, srv, "/wiki/topics/nginx-502.md", nil)
	_, _, draftBody := get(t, srv, "/wiki/topics/nginx-502.md", nil)
	if strings.Contains(draftBody, "/confirm") {
		t.Fatal("draft 页不该出现确认按钮")
	}

	// 有漂移引用时拒绝确认。
	if _, err := w.Write(WriteOpts{Path: "topics/drifted.md",
		Body: "<!-- weave:sources " + itoa(sid) + ":0@deadbeef -->\n# 漂了\n", ForcePublish: true}); err != nil {
		t.Fatal(err)
	}
	code, _ = postForm(t, srv, "/wiki/topics/drifted.md/confirm", url.Values{})
	if code != http.StatusConflict {
		t.Fatalf("漂移页确认 = %d，期望 409", code)
	}
}
