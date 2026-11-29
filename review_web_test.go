package weave

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// reviewWebServer 在临时库里开一轮针对未提交改动的 review，并把时钟与免鉴权状态固定好。
// 返回的 Server 与 review id 供页面测试使用；repo 用于改动文件后重采。
func reviewWebServer(t *testing.T, files map[string]string, change map[string]string) (*Server, string, string) {
	t.Helper()
	st, repo, closer := reviewFixture(t, files)
	t.Cleanup(closer)
	w := reviewWebServerOn(t, st)
	writeFiles(t, repo, change)
	st.GitDir = repo
	rv, err := st.Open("HEAD..WORKTREE")
	if err != nil {
		t.Fatal(err)
	}
	return w, rv.ID, repo
}

// reviewWebServerOn 把同一个库接到 Server 上，免鉴权、时钟固定。
func reviewWebServerOn(t *testing.T, st *ReviewStore) *Server {
	t.Helper()
	st.Now = func() time.Time { return time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC) }
	srv := &Server{DB: st.DB, Token: ""}
	srv.Now = st.Now
	return srv
}

// postForm 发一次表单 POST，返回状态码与响应头。
func postForm(t *testing.T, srv *Server, target string, form url.Values) (int, http.Header) {
	t.Helper()
	return postFormAs(t, srv, target, form, nil)
}

// postFormAs 同上，但允许给请求加 cookie 等前置状态。
func postFormAs(t *testing.T, srv *Server, target string, form url.Values, mutate func(*http.Request)) (int, http.Header) {
	t.Helper()
	form = withCSRF(srv, form, mutate)
	req := httptest.NewRequest("POST", target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Header()
}

// TestReviewWebParse 校验 patch 按文件分段、行号与批注挂载。
func TestReviewWebParse(t *testing.T) {
	patch := "diff --git a/f.txt b/f.txt\n" +
		"--- a/f.txt\n+++ b/f.txt\n" +
		"@@ -1,2 +1,3 @@\n" +
		" line1\n" +
		"-line2\n" +
		"+line2b\n" +
		"+line3\n"
	d := &Diff{Patch: patch}
	cs := []Comment{
		{ID: "c1", Path: "f.txt", Side: "new", Line: 3, Disposition: DispositionBlocking, Status: CommentOpen, Body: "改一下"},
		{ID: "c2", Path: "f.txt", Side: "old", Line: 2, Disposition: DispositionNit, Status: CommentOpen, Body: "旧侧"},
		{ID: "c3", Path: "f.txt", Side: "new", Line: 99, Disposition: DispositionNit, Status: CommentOutdated, Body: "挂不上"},
	}
	files, orphans := parsePatchView(d, cs)
	if len(files) != 1 || files[0].Path != "f.txt" {
		t.Fatalf("files=%+v", files)
	}
	if files[0].Add != 2 || files[0].Del != 1 {
		t.Fatalf("add=%d del=%d", files[0].Add, files[0].Del)
	}
	if len(files[0].Hunks) != 1 || len(files[0].Hunks[0].Lines) != 4 {
		t.Fatalf("hunks=%+v", files[0].Hunks)
	}
	lines := files[0].Hunks[0].Lines
	if lines[0].Old != 1 || lines[0].New != 1 || lines[0].Text != "line1" {
		t.Fatalf("上下文行 = %+v", lines[0])
	}
	if lines[1].Sign != "-" || lines[1].Old != 2 || lines[1].New != 0 || lines[1].Text != "line2" {
		t.Fatalf("删除行 = %+v", lines[1])
	}
	if len(lines[1].Comments) != 1 || lines[1].Comments[0].ID != "c2" {
		t.Fatalf("old 侧批注没挂上删除行: %+v", lines[1].Comments)
	}
	if lines[2].Sign != "+" || lines[2].New != 2 || lines[2].Text != "line2b" {
		t.Fatalf("新增行 = %+v", lines[2])
	}
	if len(lines[3].Comments) != 1 || lines[3].Comments[0].ID != "c1" {
		t.Fatalf("new 侧批注没挂上新增行: %+v", lines[3].Comments)
	}
	if len(orphans) != 1 || orphans[0].ID != "c3" {
		t.Fatalf("落不到行的批注应进 orphans: %+v", orphans)
	}
}

// TestReviewWebParseMultiFile 校验多文件、多 hunk 与删除文件不串段。
func TestReviewWebParseMultiFile(t *testing.T) {
	patch := "diff --git a/a.txt b/a.txt\n" +
		"--- a/a.txt\n+++ b/a.txt\n" +
		"@@ -1,1 +1,1 @@\n" +
		"-old\n" +
		"+new\n" +
		"diff --git a/gone.txt b/gone.txt\n" +
		"deleted file mode 100644\n" +
		"--- a/gone.txt\n+++ /dev/null\n" +
		"@@ -1,1 +0,0 @@\n" +
		"-bye\n"
	files, orphans := parsePatchView(&Diff{Patch: patch}, nil)
	if len(orphans) != 0 {
		t.Fatalf("orphans = %+v", orphans)
	}
	if len(files) != 2 {
		t.Fatalf("files = %+v", files)
	}
	if files[0].Path != "a.txt" || files[1].Path != "gone.txt" {
		t.Fatalf("路径 = %q / %q", files[0].Path, files[1].Path)
	}
	if files[1].Del != 1 || files[1].Add != 0 {
		t.Fatalf("删除文件 stat = %+v", files[1])
	}
	if files[1].Hunks[0].Lines[0].Text != "bye" {
		t.Fatalf("删除行 = %+v", files[1].Hunks[0].Lines[0])
	}
}

// TestReviewWebParseBinaryAndRename 校验二进制文件给提示、重命名没有行但保留文件段。
func TestReviewWebParseBinaryAndRename(t *testing.T) {
	patch := "diff --git a/img.png b/img.png\n" +
		"new file mode 100644\n" +
		"index 0000000..1111111\n" +
		"Binary files /dev/null and b/img.png differ\n" +
		"diff --git a/old.txt b/new.txt\n" +
		"similarity index 100%\n" +
		"rename from old.txt\n" +
		"rename to new.txt\n"
	files, _ := parsePatchView(&Diff{Patch: patch}, nil)
	if len(files) != 2 {
		t.Fatalf("files = %+v", files)
	}
	if files[0].Path != "img.png" || files[0].Note == "" || len(files[0].Hunks) != 0 {
		t.Fatalf("二进制文件段 = %+v", files[0])
	}
	if files[1].Path != "new.txt" || files[1].Note == "" {
		t.Fatalf("重命名段 = %+v", files[1])
	}
}

// TestReviewWebTruncatedPatch 校验 patch 截断后已渲染的行带着批注、超出的走 orphans。
func TestReviewWebTruncatedPatch(t *testing.T) {
	d := &Diff{Patch: "diff --git a/f.txt b/f.txt\n--- a/f.txt\n+++ b/f.txt\n@@ -1,1 +1,2 @@\n a\n+b\n",
		Bytes: 4096, Truncated: true}
	cs := []Comment{
		{ID: "c1", Path: "f.txt", Side: "new", Line: 2, Disposition: DispositionNit, Body: "在"},
		{ID: "c2", Path: "f.txt", Side: "new", Line: 900, Disposition: DispositionNit, Body: "截断之后"},
	}
	files, orphans := parsePatchView(d, cs)
	if len(files) != 1 || len(files[0].Hunks[0].Lines) != 2 {
		t.Fatalf("files = %+v", files)
	}
	if len(files[0].Hunks[0].Lines[1].Comments) != 1 {
		t.Fatal("渲染行上的批注没挂上")
	}
	if len(orphans) != 1 || orphans[0].ID != "c2" {
		t.Fatalf("截断后的批注应进 orphans: %+v", orphans)
	}
}

// TestReviewWebReviewsList 校验 /reviews 列出状态、verdict、文件数与批注数。
func TestReviewWebReviewsList(t *testing.T) {
	srv, id, _ := reviewWebServer(t, map[string]string{"f.txt": "line1\n"},
		map[string]string{"f.txt": "line1\nline2\n"})
	if _, err := srv.reviews().AddComment(id, Comment{Path: "f.txt", Side: "new", Line: 2,
		Disposition: DispositionBlocking, Body: "这里不要这样"}); err != nil {
		t.Fatal(err)
	}
	code, hdr, body := get(t, srv, "/reviews", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /reviews = %d", code)
	}
	if ct := hdr.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	for _, want := range []string{id, `href="/review/` + id + `"`, "draft", "1 文件", "批注 1/1", "HEAD..WORKTREE"} {
		if !strings.Contains(body, want) {
			t.Fatalf("/reviews 缺 %q", want)
		}
	}
}

// TestReviewWebEmptyList 校验没有 review 时列表页仍然 200 并给出引导。
func TestReviewWebEmptyList(t *testing.T) {
	srv := testServer(t)
	srv.Token = ""
	code, _, body := get(t, srv, "/reviews", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /reviews = %d", code)
	}
	if !strings.Contains(body, "还没有 review") {
		t.Fatalf("空列表页正文 = %q", body)
	}
}

// TestReviewWebDetail 校验 /review/{id} 渲染 +/- 行、每行 + 按钮与两个表单。
func TestReviewWebDetail(t *testing.T) {
	srv, id, _ := reviewWebServer(t, map[string]string{"f.txt": "line1\n"},
		map[string]string{"f.txt": "line1\nline2\n"})
	code, _, body := get(t, srv, "/review/"+id, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /review/%s = %d", id, code)
	}
	for _, want := range []string{
		`lnrep l-add`, `lnrep l-ctx`, `>line2</span>`, `class="add"`,
		`action="/review/` + id + `/comment"`, `action="/review/` + id + `/submit"`,
		`name="side" value="new"`, `name="disposition"`, "提交 review",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/review/%s 缺 %q", id, want)
		}
	}
	if n := strings.Count(body, `class="add"`); n < 2 {
		t.Fatalf("每行都要有 + 按钮，实际 %d 个", n)
	}
	if code, _, _ := get(t, srv, "/review/rv-nope", nil); code != http.StatusNotFound {
		t.Fatalf("不存在的 review = %d", code)
	}
	if code, _, _ := get(t, srv, "/review/"+id+"/bogus", nil); code != http.StatusNotFound {
		t.Fatalf("未知动作 = %d", code)
	}
}

// TestReviewWebCommentPost 校验 POST 加批注后 302 回原页、页面上能看到这条批注。
func TestReviewWebCommentPost(t *testing.T) {
	srv, id, _ := reviewWebServer(t, map[string]string{"f.txt": "line1\n"},
		map[string]string{"f.txt": "line1\nline2\n"})
	code, hdr := postForm(t, srv, "/review/"+id+"/comment", url.Values{
		"path": {"f.txt"}, "line": {"2"}, "side": {"new"},
		"disposition": {DispositionBlocking}, "body": {"这里不要这样"},
	})
	if code != http.StatusFound || hdr.Get("Location") != "/review/"+id {
		t.Fatalf("POST comment = %d %q", code, hdr.Get("Location"))
	}
	_, _, body := get(t, srv, "/review/"+id, nil)
	if n := strings.Count(body, "这里不要这样"); n != 1 {
		t.Fatalf("批注在页面上出现 %d 次", n)
	}
	if !strings.Contains(body, `class="badge open"`) || !strings.Contains(body, `class="badge blocking"`) {
		t.Fatal("批注缺少 disposition 或状态徽标")
	}
}

// TestReviewWebCommentRejects 校验非法锚点与分级回 400 并在页面上给出原因。
func TestReviewWebCommentRejects(t *testing.T) {
	srv, id, _ := reviewWebServer(t, map[string]string{"f.txt": "line1\n"},
		map[string]string{"f.txt": "line1\nline2\n"})
	cases := []struct {
		name string
		form url.Values
	}{
		{"越界行号", url.Values{"path": {"f.txt"}, "line": {"99"}, "side": {"new"},
			"disposition": {DispositionNit}, "body": {"x"}}},
		{"不存在的文件", url.Values{"path": {"nope.txt"}, "line": {"1"}, "side": {"new"},
			"disposition": {DispositionNit}, "body": {"x"}}},
		{"非法 side", url.Values{"path": {"f.txt"}, "line": {"1"}, "side": {"sideways"},
			"disposition": {DispositionNit}, "body": {"x"}}},
		{"非法分级", url.Values{"path": {"f.txt"}, "line": {"1"}, "side": {"new"},
			"disposition": {"bogus"}, "body": {"x"}}},
		{"空正文", url.Values{"path": {"f.txt"}, "line": {"1"}, "side": {"new"},
			"disposition": {DispositionNit}, "body": {"  "}}},
		{"行号不是整数", url.Values{"path": {"f.txt"}, "line": {"abc"}, "side": {"new"},
			"disposition": {DispositionNit}, "body": {"x"}}},
	}
	for _, c := range cases {
		code, _ := postForm(t, srv, "/review/"+id+"/comment", c.form)
		if code != http.StatusBadRequest {
			t.Fatalf("%s 应回 400，实际 %d", c.name, code)
		}
	}
	rv, err := srv.reviews().Show(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(rv.Comments) != 0 {
		t.Fatalf("被拒的批注仍然入库：%+v", rv.Comments)
	}
}

// TestReviewWebSubmitPost 校验 POST submit 后状态从 draft 变 submitted 且提交区变只读。
func TestReviewWebSubmitPost(t *testing.T) {
	srv, id, _ := reviewWebServer(t, map[string]string{"f.txt": "line1\n"},
		map[string]string{"f.txt": "line1\nline2\n"})
	if _, _, body := get(t, srv, "/review/"+id, nil); !strings.Contains(body, "draft") {
		t.Fatal("初始应为 draft")
	}
	code, hdr := postForm(t, srv, "/review/"+id+"/submit", url.Values{
		"verdict": {VerdictRequestChanges}, "summary": {"改一下"},
	})
	if code != http.StatusFound || hdr.Get("Location") != "/review/"+id {
		t.Fatalf("POST submit = %d %q", code, hdr.Get("Location"))
	}
	rv, err := srv.reviews().Show(id)
	if err != nil {
		t.Fatal(err)
	}
	if rv.Status != ReviewSubmitted && rv.Status != ReviewAddressed {
		t.Fatalf("提交后状态 = %q", rv.Status)
	}
	if rv.Verdict != VerdictRequestChanges || rv.Summary != "改一下" {
		t.Fatalf("提交后 = %+v", rv)
	}
	_, _, body := get(t, srv, "/review/"+id, nil)
	if strings.Contains(body, `name="verdict"`) {
		t.Fatal("已提交的 review 不应再渲染提交表单")
	}
	for _, want := range []string{"已提交", "request_changes", "改一下"} {
		if !strings.Contains(body, want) {
			t.Fatalf("只读提交区缺 %q", want)
		}
	}
	if code, _ := postForm(t, srv, "/review/"+id+"/submit", url.Values{
		"verdict": {"bogus"}, "summary": {"x"},
	}); code != http.StatusBadRequest {
		t.Fatalf("非法 verdict = %d", code)
	}
}

// TestReviewWebEscapes 校验 diff 内容与批注正文一律转义。
func TestReviewWebEscapes(t *testing.T) {
	srv, id, _ := reviewWebServer(t, map[string]string{"f.txt": "line1\n"},
		map[string]string{"f.txt": "line1\n<script>alert(1)</script>\n"})
	if _, err := srv.reviews().AddComment(id, Comment{Path: "f.txt", Side: "new", Line: 2,
		Disposition: DispositionQuestion, Body: `<img src=x onerror="alert(2)">`}); err != nil {
		t.Fatal(err)
	}
	_, _, body := get(t, srv, "/review/"+id, nil)
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Fatal("diff 内容未转义")
	}
	if strings.Contains(body, "<img src=x") {
		t.Fatal("批注正文未转义")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("diff 内容应以转义实体出现")
	}
}

// TestReviewWebNoExternalRefs 校验两个页面都不含外部资源引用。
func TestReviewWebNoExternalRefs(t *testing.T) {
	srv, id, _ := reviewWebServer(t, map[string]string{"f.txt": "line1\n"},
		map[string]string{"f.txt": "line1\nline2\n"})
	for _, target := range []string{"/reviews", "/review/" + id} {
		_, _, body := get(t, srv, target, nil)
		if strings.Contains(body, "http://") || strings.Contains(body, "https://") {
			t.Fatalf("%s 出现了外部 URL", target)
		}
		if strings.Contains(body, "{{") {
			t.Fatalf("%s 残留模板占位符", target)
		}
	}
}

// TestReviewWebPathParse 校验 /review 路径解析与 POST 白名单。
func TestReviewWebPathParse(t *testing.T) {
	cases := map[string]struct {
		id, action string
		ok         bool
	}{
		"/review/rv-1":         {"rv-1", "", true},
		"/review/rv-1/":        {"rv-1", "", true},
		"/review/rv-1/comment": {"rv-1", "comment", true},
		"/review/rv-1/submit":  {"rv-1", "submit", true},
	}
	for p, want := range cases {
		id, action, ok := reviewPath(p)
		if id != want.id || action != want.action || ok != want.ok {
			t.Fatalf("reviewPath(%q) = %q %q %v", p, id, action, ok)
		}
	}
	for _, p := range []string{"/review", "/review/", "/review/rv-1/bogus", "/reviews/rv-1", "/"} {
		if _, _, ok := reviewPath(p); ok {
			t.Fatalf("reviewPath(%q) 应失败", p)
		}
	}
	if !isReviewAction("/review/rv-1/comment") || isReviewAction("/review/rv-1") {
		t.Fatal("isReviewAction 判定错误")
	}
}

// TestReviewWebLinkFromList 校验列表页链接到详情页且详情页可打开。
func TestReviewWebLinkFromList(t *testing.T) {
	srv, id, _ := reviewWebServer(t, map[string]string{"f.txt": "line1\n"},
		map[string]string{"f.txt": "line1\nline2\n"})
	_, _, body := get(t, srv, "/reviews", nil)
	link := "/review/" + id
	if !strings.Contains(body, `href="`+link+`"`) {
		t.Fatalf("列表缺 %q", link)
	}
	if code, _, _ := get(t, srv, link, nil); code != http.StatusOK {
		t.Fatalf("GET %s = %d", link, code)
	}
}
