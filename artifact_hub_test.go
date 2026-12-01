package weave

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// artifactHub 是一个带 token 的 hub：/v1 必须带 Authorization，产物流用 Bearer 鉴权。
func artifactHub(t *testing.T) *Server {
	t.Helper()
	srv := artifactServer(t)
	srv.Token = "s3cret"
	return srv
}

// upload 发一次 POST /v1/artifacts，返回响应。
func upload(t *testing.T, srv *Server, token, body string, hdrs map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/artifacts", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/octet-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

// artifactArtifacts 清点磁盘上的产物文件与残留的临时目录。
func artifactArtifacts(t *testing.T, dir string) (files int, leftover []string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		t.Fatal(err)
	}
	for _, e := range ents {
		if e.IsDir() {
			if strings.HasPrefix(e.Name(), ".upload-") || strings.HasPrefix(e.Name(), ".put-") {
				leftover = append(leftover, e.Name())
				continue
			}
			sub, err := os.ReadDir(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range sub {
				if !f.IsDir() {
					files++
				}
			}
			continue
		}
		files++
	}
	return files, leftover
}

// TestArtifactUploadCreate 校验首次上传返回 201、Location 与产物 JSON，并真的落盘。
func TestArtifactUploadCreate(t *testing.T) {
	srv := artifactHub(t)
	rec := upload(t, srv, "s3cret", "<h1>用量</h1>", map[string]string{
		hdrArtifactName:  "report.html",
		hdrArtifactTitle: url.PathEscape("11 月用量报告"),
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/artifacts = %d（%s）", rec.Code, rec.Body.String())
	}
	var got artifactJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是产物 JSON: %v（%s）", err, rec.Body.String())
	}
	if got.ID <= 0 || got.Name != "report.html" || got.Title != "11 月用量报告" {
		t.Fatalf("产物 = %+v", got)
	}
	if got.Mime != "text/html" || got.Size != int64(len("<h1>用量</h1>")) {
		t.Fatalf("mime/size = %q/%d", got.Mime, got.Size)
	}
	if loc := rec.Header().Get("Location"); loc != "/a/"+strconv.FormatInt(got.ID, 10) {
		t.Fatalf("Location = %q", loc)
	}
	// 上传路径上不留临时文件。
	if files, leftover := artifactArtifacts(t, ArtifactDir(srv.Data)); files != 1 || len(leftover) > 0 {
		t.Fatalf("落盘 %d 个文件，残留 %v", files, leftover)
	}
}

// TestArtifactUploadIdempotent 校验同一份内容第二次上传返回 200 与同一个 id，不多出记录与文件。
func TestArtifactUploadIdempotent(t *testing.T) {
	srv := artifactHub(t)
	hdrs := map[string]string{hdrArtifactName: "chart.svg"}
	first := upload(t, srv, "s3cret", "<svg/>", hdrs)
	if first.Code != http.StatusCreated {
		t.Fatalf("首次 = %d", first.Code)
	}
	var a1, a2 artifactJSON
	json.Unmarshal(first.Body.Bytes(), &a1)
	second := upload(t, srv, "s3cret", "<svg/>", map[string]string{hdrArtifactName: "chart-2.svg"})
	if second.Code != http.StatusOK {
		t.Fatalf("重复上传 = %d（%s）", second.Code, second.Body.String())
	}
	json.Unmarshal(second.Body.Bytes(), &a2)
	if a1.ID != a2.ID {
		t.Fatalf("重复上传换了 id: %d → %d", a1.ID, a2.ID)
	}
	var rows int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM artifacts`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("artifacts 行数 = %d", rows)
	}
	if files, leftover := artifactArtifacts(t, ArtifactDir(srv.Data)); files != 1 || len(leftover) > 0 {
		t.Fatalf("落盘 %d 个文件，残留 %v", files, leftover)
	}
}

// TestArtifactUploadTooLarge 校验超过单文件上限返回 413，报错说清上限，且不留下一行一文件。
func TestArtifactUploadTooLarge(t *testing.T) {
	srv := artifactHub(t)
	rec := upload(t, srv, "s3cret", strings.Repeat("x", ArtifactMaxBytes+1),
		map[string]string{hdrArtifactName: "big.bin"})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限上传 = %d（%s）", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "20 MB") {
		t.Fatalf("报错没说清上限: %s", rec.Body.String())
	}
	var rows int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM artifacts`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("被拒的文件仍入库 %d 行", rows)
	}
	if files, leftover := artifactArtifacts(t, ArtifactDir(srv.Data)); files != 0 || len(leftover) > 0 {
		t.Fatalf("落盘 %d 个文件，残留 %v", files, leftover)
	}
}

// TestArtifactUploadBadName 校验文件名里的分隔符、上跳与控制字符一律拒收，
// 这些都是 Content-Disposition 头的注入入口。
func TestArtifactUploadBadName(t *testing.T) {
	srv := artifactHub(t)
	for _, name := range []string{
		"../etc/passwd",
		"a/b.html",
		`a\b.html`,
		"..",
		"report\r\nX-Evil: 1.html",
		"tab\there.html",
	} {
		rec := upload(t, srv, "s3cret", "<h1>x</h1>", map[string]string{hdrArtifactName: name})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("文件名 %q 应被拒，实际 %d（%s）", name, rec.Code, rec.Body.String())
		}
	}
	var rows int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM artifacts`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("被拒的上传仍入库 %d 行", rows)
	}
	// 名字缺省时用 file。
	rec := upload(t, srv, "s3cret", "<h1>plain</h1>", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("缺省文件名 = %d（%s）", rec.Code, rec.Body.String())
	}
	var got artifactJSON
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Name != "file" {
		t.Fatalf("缺省名 = %q", got.Name)
	}
}

// TestArtifactUploadNameHeaderSafe 校验中文文件名在 Content-Disposition 里既保留原样也补 filename*，
// 且换行不会出现在响应头里。
func TestArtifactUploadNameHeaderSafe(t *testing.T) {
	srv := artifactHub(t)
	rec := upload(t, srv, "s3cret", "<h1>用量</h1>", map[string]string{
		hdrArtifactName: url.PathEscape("用量报告.html"),
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("上传 = %d（%s）", rec.Code, rec.Body.String())
	}
	var got artifactJSON
	json.Unmarshal(rec.Body.Bytes(), &got)
	_, hdr, _ := get(t, srv, "/a/"+strconv.FormatInt(got.ID, 10)+"?download=1", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer s3cret")
	})
	cd := hdr.Get("Content-Disposition")
	if !strings.Contains(cd, `filename="用量报告.html"`) || !strings.Contains(cd, "filename*=utf-8''") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if strings.ContainsAny(cd, "\r\n") {
		t.Fatalf("Content-Disposition 里出现了换行: %q", cd)
	}
}

// TestArtifactAPIGet 校验 /v1/artifacts/{id} 返回单条元信息，不存在的 id 是 404，
// 而 /v1/artifacts 仍然是列表端点。
func TestArtifactAPIGet(t *testing.T) {
	srv := artifactHub(t)
	rec := upload(t, srv, "s3cret", "<p>x</p>", map[string]string{hdrArtifactName: "x.html"})
	var created artifactJSON
	json.Unmarshal(rec.Body.Bytes(), &created)

	code, body := do(t, srv, "GET", "/v1/artifacts/"+strconv.FormatInt(created.ID, 10), "s3cret")
	if code != http.StatusOK {
		t.Fatalf("GET 单条 = %d %v", code, body)
	}
	if name, _ := body["name"].(string); name != "x.html" {
		t.Fatalf("单条 name = %v", body["name"])
	}
	if code, body := do(t, srv, "GET", "/v1/artifacts/999999", "s3cret"); code != http.StatusNotFound {
		t.Fatalf("不存在的 id = %d %v", code, body)
	} else if errorCode(body) != "not_found" {
		t.Fatalf("错误码 = %v", errorCode(body))
	}
	// 列表端点不受影响。
	code, _, raw := get(t, srv, "/v1/artifacts", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer s3cret")
	})
	if code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(raw), "[") {
		t.Fatalf("GET /v1/artifacts = %d %q", code, raw)
	}
}

// TestArtifactAPIContent 校验 /v1/artifacts/{id}/content 复用 /a/{id} 的输出实现：
// 同样的 Content-Type、nosniff、沙箱 CSP 与 ?download 行为。
func TestArtifactAPIContent(t *testing.T) {
	srv := artifactHub(t)
	rec := upload(t, srv, "s3cret", `<h1>hi</h1><script>document.title="ran"</script>`,
		map[string]string{hdrArtifactName: "chart.html"})
	var a artifactJSON
	json.Unmarshal(rec.Body.Bytes(), &a)
	target := "/v1/artifacts/" + strconv.FormatInt(a.ID, 10) + "/content"
	code, hdr, body := get(t, srv, target, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer s3cret")
	})
	if code != http.StatusOK {
		t.Fatalf("GET content = %d（%s）", code, body)
	}
	if ct := hdr.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if csp := hdr.Get("Content-Security-Policy"); csp != artifactSandboxCSP {
		t.Fatalf("CSP = %q", csp)
	}
	if v := hdr.Get("X-Content-Type-Options"); v != "nosniff" {
		t.Fatalf("nosniff = %q", v)
	}
	if !strings.Contains(hdr.Get("Content-Disposition"), "inline") {
		t.Fatalf("Content-Disposition = %q", hdr.Get("Content-Disposition"))
	}
	if !strings.Contains(body, "<h1>hi</h1>") {
		t.Fatalf("正文 = %q", body)
	}

	code, hdr, _ = get(t, srv, target+"?download=1", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer s3cret")
	})
	if code != http.StatusOK || !strings.HasPrefix(hdr.Get("Content-Disposition"), "attachment") {
		t.Fatalf("?download=1 = %d %q", code, hdr.Get("Content-Disposition"))
	}

	code, _, body = get(t, srv, "/v1/artifacts/999999/content", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer s3cret")
	})
	if code != http.StatusNotFound || !strings.Contains(body, "not_found") {
		t.Fatalf("不存在的 id = %d（%s）", code, body)
	}
}

// TestArtifactAPIDelete 校验 DELETE 只删记录、保留内容寻址的文件，删完再取是 404。
func TestArtifactAPIDelete(t *testing.T) {
	srv := artifactHub(t)
	rec := upload(t, srv, "s3cret", "<p>gone</p>", map[string]string{hdrArtifactName: "gone.html"})
	var a artifactJSON
	json.Unmarshal(rec.Body.Bytes(), &a)
	row, err := srv.artifacts().ByID(context.Background(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	dst := srv.artifacts().FilePath(row)

	code, body := do(t, srv, "DELETE", "/v1/artifacts/"+strconv.FormatInt(a.ID, 10), "s3cret")
	if code != http.StatusOK {
		t.Fatalf("DELETE = %d %v", code, body)
	}
	if deleted, _ := body["deleted"].(bool); !deleted {
		t.Fatalf("DELETE 响应 = %v", body)
	}
	if _, err := srv.artifacts().ByID(context.Background(), a.ID); err == nil {
		t.Fatal("记录还在")
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("内容寻址的文件应当留着: %v", err)
	}
	if code, _ := do(t, srv, "GET", "/v1/artifacts/"+strconv.FormatInt(a.ID, 10), "s3cret"); code != http.StatusNotFound {
		t.Fatalf("删完再取 = %d", code)
	}
	if code, _ := do(t, srv, "DELETE", "/v1/artifacts/"+strconv.FormatInt(a.ID, 10), "s3cret"); code != http.StatusNotFound {
		t.Fatalf("重复 DELETE = %d", code)
	}
	// 删掉记录后再传同一份内容：文件已在位，重新登记即可。
	again := upload(t, srv, "s3cret", "<p>gone</p>", map[string]string{hdrArtifactName: "gone.html"})
	if again.Code != http.StatusCreated {
		t.Fatalf("删后重传 = %d（%s）", again.Code, again.Body.String())
	}
}

// TestArtifactAPIRequiresToken 校验三个新端点都要 Bearer token。
func TestArtifactAPIRequiresToken(t *testing.T) {
	srv := artifactHub(t)
	rec := upload(t, srv, "s3cret", "<p>x</p>", map[string]string{hdrArtifactName: "x.html"})
	var a artifactJSON
	json.Unmarshal(rec.Body.Bytes(), &a)
	id := strconv.FormatInt(a.ID, 10)

	for _, tc := range []struct{ method, target string }{
		{"POST", "/v1/artifacts"},
		{"GET", "/v1/artifacts/" + id},
		{"GET", "/v1/artifacts/" + id + "/content"},
		{"DELETE", "/v1/artifacts/" + id},
	} {
		req := httptest.NewRequest(tc.method, tc.target, strings.NewReader("x"))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s 无 token = %d", tc.method, tc.target, rec.Code)
		}
	}
	// 记录没被删掉。
	if _, err := srv.artifacts().ByID(context.Background(), a.ID); err != nil {
		t.Fatal("无 token 的 DELETE 却删了记录")
	}
}

// TestArtifactUploadAuthor 校验 created_by 取 context 里的 author（用户表里的署名），
// 不用本机 hostname 兜底。
func TestArtifactUploadAuthor(t *testing.T) {
	srv := artifactServer(t)
	srv.Users = []User{{Token: "tk-worker", Author: "pi-worker"}}
	rec := upload(t, srv, "tk-worker", "<p>x</p>", map[string]string{hdrArtifactName: "x.html"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("上传 = %d（%s）", rec.Code, rec.Body.String())
	}
	var a artifactJSON
	json.Unmarshal(rec.Body.Bytes(), &a)
	row, err := srv.artifacts().ByID(context.Background(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.CreatedBy != "pi-worker" {
		t.Fatalf("created_by = %q，期望 pi-worker", row.CreatedBy)
	}
}

// TestArtifactUploadSession 校验 X-Weave-Artifact-Session 落成 sid，非法值 400。
func TestArtifactUploadSession(t *testing.T) {
	srv := artifactHub(t)
	var sid int64
	if err := srv.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	rec := upload(t, srv, "s3cret", "<p>s</p>", map[string]string{
		hdrArtifactName:    "s.html",
		hdrArtifactSession: strconv.FormatInt(sid, 10),
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("上传 = %d（%s）", rec.Code, rec.Body.String())
	}
	var a artifactJSON
	json.Unmarshal(rec.Body.Bytes(), &a)
	row, err := srv.artifacts().ByID(context.Background(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.SID != sid {
		t.Fatalf("sid = %d，期望 %d", row.SID, sid)
	}
	bad := upload(t, srv, "s3cret", "<p>bad</p>", map[string]string{
		hdrArtifactName:    "bad.html",
		hdrArtifactSession: "abc",
	})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("非法 session = %d", bad.Code)
	}
}

// TestArtifactAPIMethodGuard 校验产物子路径上的方法限制：
// 单条与 content 只收 GET/HEAD，DELETE 只认 /v1/artifacts/{id}，其余仍是 400。
func TestArtifactAPIMethodGuard(t *testing.T) {
	srv := artifactHub(t)
	rec := upload(t, srv, "s3cret", "<p>x</p>", map[string]string{hdrArtifactName: "x.html"})
	var a artifactJSON
	json.Unmarshal(rec.Body.Bytes(), &a)
	id := strconv.FormatInt(a.ID, 10)

	for _, tc := range []struct {
		method, target string
		want           int
	}{
		{"PUT", "/v1/artifacts/" + id, http.StatusBadRequest},
		{"POST", "/v1/artifacts/" + id, http.StatusBadRequest},
		{"DELETE", "/v1/artifacts/" + id + "/content", http.StatusMethodNotAllowed},
		{"HEAD", "/v1/artifacts/" + id, http.StatusOK},
		// 列表端点上的 POST 之外仍是非读请求，保持原来的 400。
		{"PUT", "/v1/artifacts", http.StatusBadRequest},
		// 形状不合法的一律落回 not_found，不会被当成某条产物。
		{"GET", "/v1/artifacts/" + id + "/bogus", http.StatusNotFound},
		{"GET", "/v1/artifacts/" + id + "/content/extra", http.StatusNotFound},
	} {
		req := httptest.NewRequest(tc.method, tc.target, nil)
		req.Header.Set("Authorization", "Bearer s3cret")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s = %d，期望 %d（%s）", tc.method, tc.target, rec.Code, tc.want, rec.Body.String())
		}
	}
}

// TestArtifactPutConcurrentSameContent 校验同一份内容并发上传后仍是一行一个文件，
// 且文件没有被后到者的清理逻辑删掉。
func TestArtifactPutConcurrentSameContent(t *testing.T) {
	srv := artifactHub(t)
	body := "<h1>same</h1>"
	var wg sync.WaitGroup
	errs := make([]error, 8)
	codes := make([]int, 8)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := httptest.NewRequest("POST", "/v1/artifacts", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer s3cret")
			req.Header.Set(hdrArtifactName, "same.html")
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			codes[i] = rec.Code
			if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
				errs[i] = fmt.Errorf("%d: %s", rec.Code, rec.Body.String())
			}
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("并发上传: %v", err)
		}
	}
	var rows int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM artifacts`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("并发的 artifacts 行数 = %d", rows)
	}
	a, err := srv.artifacts().ByID(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(srv.artifacts().FilePath(a)); err != nil {
		t.Fatalf("并发的产物文件不见了: %v", err)
	}
	if files, leftover := artifactArtifacts(t, ArtifactDir(srv.Data)); files != 1 || len(leftover) > 0 {
		t.Fatalf("落盘 %d 个文件，残留 %v", files, leftover)
	}
}
