package weave

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// testServer 在临时库里铺两个 pi 会话并返回装配好的服务。
func testServer(t *testing.T) *Server {
	t.Helper()
	home, _ := fixture(t)
	ix, closer := newIndexer(t, home, filepath.Join(t.TempDir(), "w.db"))
	t.Cleanup(closer)
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}
	return &Server{DB: ix.DB, Token: "s3cret"}
}

// do 发一个请求并把响应体解成 map。
func do(t *testing.T, srv *Server, method, target string, token string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		if rec.Body.Len() > 0 {
			t.Fatalf("%s %s: body 不是 JSON: %q", method, target, rec.Body.String())
		}
	}
	return rec.Code, body
}

// errorCode 取出错误信封里的 code。
func errorCode(body map[string]any) string {
	e, ok := body["error"].(map[string]any)
	if !ok {
		return ""
	}
	code, _ := e["code"].(string)
	return code
}

// TestSearchRequiresQuery 校验缺 q 返回 400 与 bad_request。
func TestSearchRequiresQuery(t *testing.T) {
	srv := testServer(t)
	code, body := do(t, srv, "GET", "/v1/search?limit=3", "s3cret")
	if code != http.StatusBadRequest || errorCode(body) != "bad_request" {
		t.Fatalf("search without q = %d %v", code, body)
	}
}

// TestUnauthorized 校验 /v1/* 在缺 token 时返回 401。
func TestUnauthorized(t *testing.T) {
	srv := testServer(t)
	for _, target := range []string{"/v1/search?q=%E8%B6%85%E6%97%B6", "/v1/sessions",
		"/v1/sessions/1", "/v1/timeline", "/v1/machines"} {
		code, body := do(t, srv, "GET", target, "")
		if code != http.StatusUnauthorized || errorCode(body) != "unauthorized" {
			t.Fatalf("%s without token = %d %v", target, code, body)
		}
	}
	// 错 token 同样是 401。
	if code, _ := do(t, srv, "GET", "/v1/machines", "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("wrong token = %d", code)
	}
}

// TestSessionNotFound 校验不存在的会话返回 404 与 not_found。
func TestSessionNotFound(t *testing.T) {
	srv := testServer(t)
	code, body := do(t, srv, "GET", "/v1/sessions/999999", "s3cret")
	if code != http.StatusNotFound || errorCode(body) != "not_found" {
		t.Fatalf("missing session = %d %v", code, body)
	}
}

// TestHealthWithoutAuth 校验 /v1/health 不需要 token 且报数与库一致。
func TestHealthWithoutAuth(t *testing.T) {
	srv := testServer(t)
	code, body := do(t, srv, "GET", "/v1/health", "")
	if code != http.StatusOK || body["ok"] != true || body["version"] != Version {
		t.Fatalf("health = %d %v", code, body)
	}
	events, sessions, err := Count(srv.DB)
	if err != nil {
		t.Fatal(err)
	}
	if int(body["events"].(float64)) != events || int(body["sessions"].(float64)) != sessions {
		t.Fatalf("health counts = %v, want %d/%d", body, events, sessions)
	}
}

// TestSearchMatchesStore 校验 HTTP 结果与 CLI 走的 Search 完全一致。
func TestSearchMatchesStore(t *testing.T) {
	srv := testServer(t)
	for _, q := range []string{"超时", "请求超时", "proxy_read_timeout"} {
		want, err := Search(srv.DB, SearchOpts{Query: q, Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		wantTotal, err := SearchTotal(context.Background(), srv.DB, SearchOpts{Query: q})
		if err != nil {
			t.Fatal(err)
		}
		code, body := do(t, srv, "GET", "/v1/search?q="+url.QueryEscape(q)+"&limit=20", "s3cret")
		if code != http.StatusOK {
			t.Fatalf("search %q = %d %v", q, code, body)
		}
		results := body["results"].([]any)
		if len(results) != len(want) || int(body["total"].(float64)) != wantTotal {
			t.Fatalf("search %q: got %d/%v want %d/%d", q, len(results), body["total"], len(want), wantTotal)
		}
		for i, it := range results {
			m := it.(map[string]any)
			if int64(m["id"].(float64)) != want[i].SID || int(m["seq"].(float64)) != want[i].Seq ||
				m["machine"] != want[i].Machine || m["line"].(float64) != float64(want[i].Line) {
				t.Fatalf("search %q result %d = %v, want %+v", q, i, m, want[i])
			}
		}
	}
	// limit 只影响 results，不影响 total。
	_, small := do(t, srv, "GET", "/v1/search?q=%E8%B6%85%E6%97%B6&limit=1", "s3cret")
	_, full := do(t, srv, "GET", "/v1/search?q=%E8%B6%85%E6%97%B6&limit=20", "s3cret")
	if len(small["results"].([]any)) != 1 || small["total"] != full["total"] {
		t.Fatalf("limit leak: %v vs %v", small["total"], full["total"])
	}
}

// TestSessionsAndDetail 校验会话列表与单会话详情字段。
func TestSessionsAndDetail(t *testing.T) {
	srv := testServer(t)
	code, body := do(t, srv, "GET", "/v1/sessions?limit=10", "s3cret")
	if code != http.StatusOK || int(body["total"].(float64)) != 2 {
		t.Fatalf("sessions = %d %v", code, body)
	}
	list := body["sessions"].([]any)
	if len(list) != 2 {
		t.Fatalf("sessions len = %d", len(list))
	}
	first := list[0].(map[string]any)
	if first["machine"] != "testbox" || first["harness"] != "pi" || first["n_msg"].(float64) < 1 {
		t.Fatalf("session row = %v", first)
	}
	id := int64(first["id"].(float64))
	code, body = do(t, srv, "GET", "/v1/sessions/"+strconv.FormatInt(id, 10)+"?limit=1", "s3cret")
	if code != http.StatusOK {
		t.Fatalf("detail = %d %v", code, body)
	}
	sess := body["session"].(map[string]any)
	if int64(sess["id"].(float64)) != id || sess["cwd"] != "/proj" {
		t.Fatalf("detail session = %v", sess)
	}
	evs := body["events"].([]any)
	if len(evs) != 1 {
		t.Fatalf("events len = %d, want 1 (limit)", len(evs))
	}
	ev := evs[0].(map[string]any)
	if ev["role"] == "" || ev["kind"] == "" || ev["ts"] == "" {
		t.Fatalf("event = %v", ev)
	}
	if _, ok := ev["tool"]; !ok {
		t.Fatalf("event 缺 tool 字段: %v", ev)
	}
	// machine 过滤生效。
	_, body = do(t, srv, "GET", "/v1/sessions?machine=nope", "s3cret")
	if int(body["total"].(float64)) != 0 {
		t.Fatalf("machine filter total = %v", body["total"])
	}
}

// TestTimelineAndMachines 校验活动流按日期取会话、machines 聚合。
func TestTimelineAndMachines(t *testing.T) {
	srv := testServer(t)
	code, body := do(t, srv, "GET", "/v1/timeline?date=2026-01-01", "s3cret")
	if code != http.StatusOK || body["date"] != "2026-01-01" {
		t.Fatalf("timeline = %d %v", code, body)
	}
	items := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("timeline items = %d", len(items))
	}
	it := items[0].(map[string]any)
	if it["type"] != "session" || it["machine"] != "testbox" || it["n_msg"].(float64) < 1 {
		t.Fatalf("timeline item = %v", it)
	}
	// 空日子返回空数组而不是 null。
	_, empty := do(t, srv, "GET", "/v1/timeline?date=2020-01-01", "s3cret")
	if _, ok := empty["items"].([]any); !ok {
		t.Fatalf("empty items = %v", empty["items"])
	}
	if code, _ := do(t, srv, "GET", "/v1/timeline?date=not-a-date", "s3cret"); code != http.StatusBadRequest {
		t.Fatalf("bad date = %d", code)
	}

	code, body = do(t, srv, "GET", "/v1/machines", "s3cret")
	if code != http.StatusOK {
		t.Fatalf("machines = %d %v", code, body)
	}
	ms := body["machines"].([]any)
	if len(ms) != 1 {
		t.Fatalf("machines len = %d", len(ms))
	}
	m := ms[0].(map[string]any)
	events, sessions, err := Count(srv.DB)
	if err != nil {
		t.Fatal(err)
	}
	if m["machine"] != "testbox" || int(m["sessions"].(float64)) != sessions ||
		int(m["events"].(float64)) != events || m["last_seen"] == "" {
		t.Fatalf("machine row = %v want %d/%d", m, sessions, events)
	}
}

// TestPreflight 校验 CORS 预检不需要 token 且返回 204。
func TestPreflight(t *testing.T) {
	srv := testServer(t)
	req := httptest.NewRequest("OPTIONS", "/v1/search", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	req.Header.Set("Access-Control-Request-Method", "GET")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight = %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); got == "" {
		t.Fatal("preflight 缺 Access-Control-Allow-Headers")
	}
}

// TestParseSince 校验 7d / 24h / RFC3339 与非法输入。
func TestParseSince(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	got, err := parseSince("7d", now)
	if err != nil || got != "2026-11-22T12:00:00.000000Z" {
		t.Fatalf("7d = %q %v", got, err)
	}
	got, err = parseSince("24h", now)
	if err != nil || got != "2026-11-28T12:00:00.000000Z" {
		t.Fatalf("24h = %q %v", got, err)
	}
	got, err = parseSince("2026-01-01T08:00:00+08:00", now)
	if err != nil || got != "2026-01-01T00:00:00.000000Z" {
		t.Fatalf("rfc3339 = %q %v", got, err)
	}
	for _, bad := range []string{"7x", "d", "-3d", "0h", "yesterday"} {
		if _, err := parseSince(bad, now); err == nil {
			t.Fatalf("parseSince(%q) should fail", bad)
		}
	}
}

// TestSessionIDParse 校验 /v1/sessions/{id} 的路径解析。
func TestSessionIDParse(t *testing.T) {
	cases := map[string]int64{"/v1/sessions/475": 475, "/v1/sessions/0001": 1}
	for p, want := range cases {
		if got, ok := sessionID(p); !ok || got != want {
			t.Fatalf("sessionID(%q) = %d %v", p, got, ok)
		}
	}
	for _, p := range []string{"/v1/sessions", "/v1/sessions/", "/v1/sessions/abc",
		"/v1/sessions/1/events", "/v1/sessions/0", "/v1/search"} {
		if _, ok := sessionID(p); ok {
			t.Fatalf("sessionID(%q) should fail", p)
		}
	}
}
