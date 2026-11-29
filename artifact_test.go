package weave

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// artifactServer 在临时库里铺会话，并把产物落盘根指到临时目录，避免写到家目录。
func artifactServer(t *testing.T) *Server {
	t.Helper()
	srv := testServer(t)
	srv.Token = ""
	srv.Data = t.TempDir()
	return srv
}

// putFile 造一个文件并上传，返回产物行与源文件路径。
func putFile(t *testing.T, srv *Server, name, body string) (Artifact, string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := srv.artifacts().Put(context.Background(), src, "", 0)
	if err != nil {
		t.Fatalf("put %s: %v", name, err)
	}
	return a, src
}

// TestArtifactPutIdempotent 校验同一份内容重复上传只留一行记录、一个磁盘文件，
// 且两次返回的 id 相同。
func TestArtifactPutIdempotent(t *testing.T) {
	srv := artifactServer(t)
	a1, src := putFile(t, srv, "report.html", "<h1>hi</h1>")
	a2, err := srv.artifacts().Put(context.Background(), src, "另一个标题", 0)
	if err != nil {
		t.Fatal(err)
	}
	if a1.ID != a2.ID {
		t.Fatalf("重复上传换了 id: %d → %d", a1.ID, a2.ID)
	}
	var rows int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM artifacts`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("artifacts 行数 = %d，期望 1", rows)
	}
	dir := ArtifactDir(srv.Data)
	var files int
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			files++
		}
		return nil
	})
	if files != 1 {
		t.Fatalf("磁盘上的文件数 = %d，期望 1（%s）", files, dir)
	}
	want := filepath.Join(dir, a1.SHA256[:2], a1.SHA256+".html")
	if got := srv.artifacts().FilePath(a1); got != want {
		t.Fatalf("落盘路径 = %s，期望 %s", got, want)
	}

	// 同一内容换个扩展名再传：仍是一行一个文件，后缀沿用第一次的。
	same := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(same, []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	a3, err := srv.artifacts().Put(context.Background(), same, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if a3.ID != a1.ID {
		t.Fatalf("换后缀重复上传换了 id: %d → %d", a1.ID, a3.ID)
	}
	files = 0
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			files++
		}
		return nil
	})
	if files != 1 {
		t.Fatalf("换后缀重复上传后磁盘文件数 = %d，期望 1", files)
	}
}

// TestArtifactTooLarge 校验超过 20MB 的文件被拒，报错里说清上限。
func TestArtifactTooLarge(t *testing.T) {
	srv := artifactServer(t)
	src := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(src, make([]byte, ArtifactMaxBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := srv.artifacts().Put(context.Background(), src, "", 0)
	if err == nil {
		t.Fatal("27MB 文件不该收下")
	}
	if !strings.Contains(err.Error(), "20 MB") {
		t.Fatalf("报错没说清上限: %v", err)
	}
	var rows int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM artifacts`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("被拒的文件仍入库了 %d 行", rows)
	}
}

// TestArtifactServeHeaders 校验 HTML 带沙箱 CSP 与 nosniff，PNG 带 image/png 且无 CSP。
func TestArtifactServeHeaders(t *testing.T) {
	srv := artifactServer(t)
	html, _ := putFile(t, srv, "chart.html", `<h1>hi</h1><script>document.title="ran"</script>`)
	code, hdr, body := get(t, srv, "/a/"+strconv.FormatInt(html.ID, 10), nil)
	if code != http.StatusOK {
		t.Fatalf("GET /a/%d = %d", html.ID, code)
	}
	if ct := hdr.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("HTML Content-Type = %q", ct)
	}
	if csp := hdr.Get("Content-Security-Policy"); csp != artifactSandboxCSP {
		t.Fatalf("HTML CSP = %q", csp)
	}
	if v := hdr.Get("X-Content-Type-Options"); v != "nosniff" {
		t.Fatalf("HTML nosniff = %q", v)
	}
	if !strings.Contains(hdr.Get("Content-Disposition"), "inline") {
		t.Fatalf("默认应是 inline: %q", hdr.Get("Content-Disposition"))
	}
	if !strings.Contains(body, "<h1>hi</h1>") {
		t.Fatalf("HTML 正文不对: %q", body)
	}

	png, _ := putFile(t, srv, "shot.png", "\x89PNG\r\n\x1a\n")
	code, hdr, _ = get(t, srv, "/a/"+strconv.FormatInt(png.ID, 10), nil)
	if code != http.StatusOK {
		t.Fatalf("GET /a/%d = %d", png.ID, code)
	}
	if ct := hdr.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("PNG Content-Type = %q", ct)
	}
	if csp := hdr.Get("Content-Security-Policy"); csp != "" {
		t.Fatalf("PNG 不该带 CSP，实际 %q", csp)
	}
	if v := hdr.Get("X-Content-Type-Options"); v != "nosniff" {
		t.Fatalf("PNG nosniff = %q", v)
	}
}

// TestArtifactDownload 校验 ?download=1 改成 attachment，并带上原文件名。
func TestArtifactDownload(t *testing.T) {
	srv := artifactServer(t)
	a, _ := putFile(t, srv, "report.html", "<h1>hi</h1>")
	code, hdr, _ := get(t, srv, "/a/"+strconv.FormatInt(a.ID, 10)+"?download=1", nil)
	if code != http.StatusOK {
		t.Fatalf("GET ?download=1 = %d", code)
	}
	cd := hdr.Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "report.html") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	// 中文文件名既要保留原样的 filename=，也要补 filename* 供老客户端辨认。
	zh, _ := putFile(t, srv, "用量报告.html", "<h1>用量</h1>")
	_, hdr, _ = get(t, srv, "/a/"+strconv.FormatInt(zh.ID, 10)+"?download=1", nil)
	cd = hdr.Get("Content-Disposition")
	if !strings.Contains(cd, `filename="用量报告.html"`) || !strings.Contains(cd, "filename*=utf-8''") {
		t.Fatalf("中文文件名的 Content-Disposition = %q", cd)
	}
}

// TestArtifactNotFound 校验不存在的 id 与任何带路径的写法都是 404，不会按路径读文件。
func TestArtifactNotFound(t *testing.T) {
	srv := artifactServer(t)
	for _, target := range []string{
		"/a/999999",
		"/a/0",
		"/a/abc",
		"/a/" + url.PathEscape("../../etc/passwd"),
		"/a/1/../../etc/passwd",
	} {
		code, _, body := get(t, srv, target, nil)
		if code != http.StatusNotFound {
			t.Fatalf("GET %s = %d（正文 %q）", target, code, body)
		}
	}
}

// TestArtifactSessionAuto 校验 --session auto 在没有环境变量时不报错，sid 存 NULL。
func TestArtifactSessionAuto(t *testing.T) {
	srv := artifactServer(t)
	noEnv := func(string) string { return "" }
	sid, err := ArtifactSession(context.Background(), srv.DB, "auto", noEnv)
	if err != nil {
		t.Fatalf("auto 在无环境变量时不该报错: %v", err)
	}
	if sid != 0 {
		t.Fatalf("推断不出会话时应为 0，实际 %d", sid)
	}
	src := filepath.Join(t.TempDir(), "a.html")
	if err := os.WriteFile(src, []byte("<p>x</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := srv.artifacts().Put(context.Background(), src, "", sid)
	if err != nil {
		t.Fatal(err)
	}
	var null int
	if err := srv.DB.QueryRow(`SELECT sid IS NULL FROM artifacts WHERE id=?`, got.ID).Scan(&null); err != nil {
		t.Fatal(err)
	}
	if null != 1 {
		t.Fatal("sid 应为 NULL")
	}
	// 环境里能认出会话时，自动关联上。
	var realID int64
	if err := srv.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&realID); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		if k == "WEAVE_SESSION" {
			return strconv.FormatInt(realID, 10)
		}
		return ""
	}
	if sid, err := ArtifactSession(context.Background(), srv.DB, "auto", env); err != nil || sid != realID {
		t.Fatalf("按 $WEAVE_SESSION 推断 = %d %v，期望 %d", sid, err, realID)
	}
}

// TestArtifactWebIntegration 校验 /artifacts 列表、会话页的产出物区块、时间线卡片标记与导航。
func TestArtifactWebIntegration(t *testing.T) {
	srv, newest, _ := webServer(t)
	srv.Data = t.TempDir()
	src := filepath.Join(t.TempDir(), "report.html")
	if err := os.WriteFile(src, []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := srv.artifacts().Put(context.Background(), src, "11 月用量报告", newest)
	if err != nil {
		t.Fatal(err)
	}

	// /artifacts 列出产物，带大小与打开链接。
	code, _, body := get(t, srv, "/artifacts", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /artifacts = %d", code)
	}
	for _, want := range []string{"report.html", "11 月用量报告", `/a/` + strconv.FormatInt(a.ID, 10),
		"/a/" + strconv.FormatInt(a.ID, 10) + "?download=1"} {
		if !strings.Contains(body, want) {
			t.Fatalf("/artifacts 缺 %q", want)
		}
	}

	// 会话页出现「产出物」区块；没有产物的会话不渲染该块。
	sid := strconv.FormatInt(newest, 10)
	_, _, detail := get(t, srv, "/s/"+sid, nil)
	if !strings.Contains(detail, "产出物") || !strings.Contains(detail, `id="artifacts"`) {
		t.Fatal("会话页没有产出物区块")
	}
	var other int64
	if err := srv.DB.QueryRow(`SELECT id FROM sessions WHERE id<>? ORDER BY id LIMIT 1`, newest).
		Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, _, blank := get(t, srv, "/s/"+strconv.FormatInt(other, 10), nil); strings.Contains(blank, "产出物") {
		t.Fatal("没有产物的会话不该渲染产出物区块")
	}

	// 时间线卡片带 📎 标记，导航里有「产物」入口。
	_, _, home := get(t, srv, "/", nil)
	if !strings.Contains(home, "📎1") {
		t.Fatal("时间线卡片没有 📎 标记")
	}
	if !strings.Contains(navBlock(home), `href="/artifacts"`) {
		t.Fatal("导航缺产物入口")
	}
	if _, _, list := get(t, srv, "/artifacts", nil); !strings.Contains(navBlock(list), `class="on" href="/artifacts"`) {
		t.Fatal("/artifacts 页没有高亮导航")
	}

	// /v1/artifacts 按会话过滤；它是 JSON 数组。
	api := &Server{DB: srv.DB, Token: "s3cret", Data: srv.Data}
	req := httptest.NewRequest("GET", "/v1/artifacts?session="+sid, nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/artifacts = %d（%s）", rec.Code, rec.Body.String())
	}
	var list []artifactJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("/v1/artifacts 不是 JSON 数组: %v（%s）", err, rec.Body.String())
	}
	if len(list) != 1 || list[0].Name != "report.html" || list[0].Title != "11 月用量报告" {
		t.Fatalf("/v1/artifacts = %+v", list)
	}
}

// TestArtifactSessionLastFromEnv 校验 --session last 优先用 $WEAVE_SESSION_ID。
func TestArtifactSessionLastFromEnv(t *testing.T) {
	srv := artifactServer(t)
	var want int64
	if err := srv.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&want); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		if k == "WEAVE_SESSION_ID" {
			return strconv.FormatInt(want, 10)
		}
		return ""
	}
	sid, err := ArtifactSession(context.Background(), srv.DB, "last", env)
	if err != nil || sid != want {
		t.Fatalf("last 按 $WEAVE_SESSION_ID = %d %v，期望 %d", sid, err, want)
	}
	// $WEAVE_SESSION_ID 不是正整数时不再往下猜，静默存 NULL。
	bad := func(string) string { return "not-a-number" }
	if sid, err := ArtifactSession(context.Background(), srv.DB, "last", bad); err != nil || sid != 0 {
		t.Fatalf("last 遇到非法 $WEAVE_SESSION_ID = %d %v，期望 0 nil", sid, err)
	}
}

// TestArtifactSessionLastNewest 校验 --session last 回落到本机本 harness 最近活跃的会话。
func TestArtifactSessionLastNewest(t *testing.T) {
	srv := artifactServer(t)
	noEnv := func(string) string { return "" }
	// 库里有两台机器、两个 harness；只有本机 + pi 的那条能命中。
	var (
		newest, other int64
	)
	if err := srv.DB.QueryRow(`SELECT id FROM sessions WHERE machine=? AND harness=? LIMIT 1`,
		MachineID(), defaultHarness).Scan(&other); err != nil {
		t.Fatalf("fixture 里没有本机 pi 会话: %v", err)
	}
	newest = other
	// 再造一条更晚的、同机同 harness 的会话，确认取的是最近活跃的那条。
	res, err := srv.DB.Exec(`INSERT INTO sessions(machine,harness,native_id,sid,title,started_at,ended_at,n_msg)
		VALUES(?,?,?,?,?,?,?,0)`, MachineID(), defaultHarness, "newest", "test:machine:newest",
		"最近的会话", "2030-01-01T00:00:00.000000Z", "2030-01-01T01:00:00.000000Z")
	if err != nil {
		t.Fatal(err)
	}
	if newest, err = res.LastInsertId(); err != nil {
		t.Fatal(err)
	}
	if sid, err := ArtifactSession(context.Background(), srv.DB, "last", noEnv); err != nil || sid != newest {
		t.Fatalf("last 取最近会话 = %d %v，期望 %d", sid, err, newest)
	}
	// harness 换成库里没有的那个，就只能拿到 NULL。
	otherHarness := func(k string) string {
		if k == "WEAVE_HARNESS" {
			return "no-such-harness"
		}
		return ""
	}
	if sid, err := ArtifactSession(context.Background(), srv.DB, "last", otherHarness); err != nil || sid != 0 {
		t.Fatalf("last 遇到不存在的 harness = %d %v，期望 0 nil", sid, err)
	}
}

// TestArtifactSessionLastEmpty 校验库里没有匹配会话时 --session last 不报错、sid 存 NULL。
func TestArtifactSessionLastEmpty(t *testing.T) {
	srv := artifactServer(t)
	if _, err := srv.DB.Exec(`DELETE FROM sessions`); err != nil {
		t.Fatal(err)
	}
	noEnv := func(string) string { return "" }
	sid, err := ArtifactSession(context.Background(), srv.DB, "last", noEnv)
	if err != nil {
		t.Fatalf("last 在空库时不该报错: %v", err)
	}
	if sid != 0 {
		t.Fatalf("last 在空库时应为 0，实际 %d", sid)
	}
	src := filepath.Join(t.TempDir(), "empty.html")
	if err := os.WriteFile(src, []byte("<p>nobody</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := srv.artifacts().Put(context.Background(), src, "", sid)
	if err != nil {
		t.Fatal(err)
	}
	var null int
	if err := srv.DB.QueryRow(`SELECT sid IS NULL FROM artifacts WHERE id=?`, a.ID).Scan(&null); err != nil {
		t.Fatal(err)
	}
	if null != 1 {
		t.Fatal("sid 应为 NULL")
	}
}

// TestArtifactSessionNone 校验 --session none 不做任何推断，即使环境里有会话 id。
func TestArtifactSessionNone(t *testing.T) {
	srv := artifactServer(t)
	env := func(k string) string {
		if k == "WEAVE_SESSION_ID" {
			return "1134"
		}
		return ""
	}
	if sid, err := ArtifactSession(context.Background(), srv.DB, "none", env); err != nil || sid != 0 {
		t.Fatalf("none = %d %v，期望 0 nil", sid, err)
	}
}
