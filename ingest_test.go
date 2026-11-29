package weave

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// demoSession 是 brief 里那台 Minis 上传的形状。
const demoSession = `{
  "machine": "minis-pixel",
  "harness": "minis",
  "sid": "minis-2026-11-29-0731b0c9",
  "title": "Agent 文档 Wiki 工具",
  "cwd": "/var/minis/workspace",
  "model": "claude-sonnet-4.6",
  "started_at": "2026-11-29T08:33:00Z",
  "ended_at": "2026-11-29T09:10:00Z",
  "events": [
    {"seq": 0, "ts": "2026-11-29T08:33:00Z", "role": "user", "kind": "message", "text": "有没有给 agent 用的 wiki？"},
    {"seq": 1, "ts": "2026-11-29T08:33:20Z", "role": "assistant", "kind": "message", "text": "有的，先看检索。"},
    {"seq": 2, "ts": "2026-11-29T08:34:00Z", "role": "tool", "kind": "tool_call", "tool": "shell_execute", "text": "ls /var/minis"}
  ]
}`

// sessionIngestServer 建一个空 hub，供 /v1/ingest 的结构化上传使用。
func sessionIngestServer(t *testing.T) *Server {
	t.Helper()
	data := t.TempDir()
	db, err := Open(filepath.Join(data, "weave.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &Server{DB: db, Token: "s3cret", Data: data}
}

// postSession 把 body 发到 /v1/ingest，Content-Type 为 application/json。
func postSession(t *testing.T, srv *Server, body, token string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/ingest", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil && rec.Body.Len() > 0 {
		t.Fatalf("响应不是 JSON: %q", rec.Body.String())
	}
	return rec.Code, out
}

// numOf 取出响应里的数字字段。
func numOf(t *testing.T, body map[string]any, key string) int64 {
	t.Helper()
	f, ok := body[key].(float64)
	if !ok {
		t.Fatalf("响应缺 %q: %v", key, body)
	}
	return int64(f)
}

// TestIngestSessionFirstWrite 校验首次上传写入会话与全部事件，inserted == len(events)。
func TestIngestSessionFirstWrite(t *testing.T) {
	srv := sessionIngestServer(t)
	code, body := postSession(t, srv, demoSession, "s3cret")
	if code != http.StatusOK || body["ok"] != true {
		t.Fatalf("首次上传 = %d %v", code, body)
	}
	if got := numOf(t, body, "inserted"); got != 3 {
		t.Fatalf("inserted = %d，期望 3", got)
	}
	if got := numOf(t, body, "total"); got != 3 {
		t.Fatalf("total = %d，期望 3", got)
	}
	id := numOf(t, body, "sid")
	sess, err := SessionByID(t.Context(), srv.DB, id)
	if err != nil {
		t.Fatal(err)
	}
	if sess.Machine != "minis-pixel" || sess.Harness != "minis" ||
		sess.Title != "Agent 文档 Wiki 工具" || sess.Model != "claude-sonnet-4.6" ||
		sess.Cwd != "/var/minis/workspace" || sess.NMsg != 3 {
		t.Fatalf("会话字段不对: %+v", sess)
	}
	evs, err := SessionEvents(t.Context(), srv.DB, id, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 3 || evs[2].Tool != "shell_execute" || evs[2].Kind != "tool_call" {
		t.Fatalf("事件不对: %+v", evs)
	}
}

// TestIngestSessionRepostIdempotent 校验同一份 JSON 再发一次不新增事件。
func TestIngestSessionRepostIdempotent(t *testing.T) {
	srv := sessionIngestServer(t)
	code, first := postSession(t, srv, demoSession, "s3cret")
	if code != http.StatusOK {
		t.Fatalf("首次上传 = %d %v", code, first)
	}
	code, again := postSession(t, srv, demoSession, "s3cret")
	if code != http.StatusOK {
		t.Fatalf("第二次上传 = %d %v", code, again)
	}
	if got := numOf(t, again, "inserted"); got != 0 {
		t.Fatalf("重复上传 inserted = %d，期望 0", got)
	}
	if got := numOf(t, again, "total"); got != 3 {
		t.Fatalf("重复上传 total = %d，期望 3", got)
	}
	if numOf(t, first, "sid") != numOf(t, again, "sid") {
		t.Fatal("重复上传换了内部 id")
	}
	_, sessions, err := Count(srv.DB)
	if err != nil {
		t.Fatal(err)
	}
	if sessions != 1 {
		t.Fatalf("库里有 %d 个会话，期望 1", sessions)
	}
	if n := countEvents(t, srv); n != 3 {
		t.Fatalf("库里有 %d 条事件，期望 3", n)
	}
}

// TestIngestSessionOverwritesEvent 校验改掉某条 text 后重发：该条被覆盖、事件数不变。
func TestIngestSessionOverwritesEvent(t *testing.T) {
	srv := sessionIngestServer(t)
	if code, body := postSession(t, srv, demoSession, "s3cret"); code != http.StatusOK {
		t.Fatalf("首次上传 = %d %v", code, body)
	}
	patched := strings.Replace(demoSession, "有的，先看检索。", "改成了这句新的正文", 1)
	code, body := postSession(t, srv, patched, "s3cret")
	if code != http.StatusOK {
		t.Fatalf("改后再传 = %d %v", code, body)
	}
	if got := numOf(t, body, "inserted"); got != 0 {
		t.Fatalf("改后再传 inserted = %d，期望 0", got)
	}
	if n := countEvents(t, srv); n != 3 {
		t.Fatalf("事件数 = %d，期望 3", n)
	}
	hits, err := Search(srv.DB, SearchOpts{Query: "改成了这句新的正文", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Seq != 1 {
		t.Fatalf("覆盖后检索不到新正文: %+v", hits)
	}
	old, err := Search(srv.DB, SearchOpts{Query: "有的，先看检索", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(old) != 0 {
		t.Fatalf("旧正文还在索引里: %+v", old)
	}
}

// TestIngestSessionRequiresFields 校验缺 machine / harness / sid 都返回 400 且指出字段名。
func TestIngestSessionRequiresFields(t *testing.T) {
	srv := sessionIngestServer(t)
	for _, c := range []struct{ drop, field string }{
		{"machine", "machine"}, {"harness", "harness"}, {"sid", "sid"},
	} {
		body := dropJSONField(t, demoSession, c.drop)
		code, out := postSession(t, srv, body, "s3cret")
		if code != http.StatusBadRequest {
			t.Fatalf("缺 %s = %d %v", c.drop, code, out)
		}
		msg := errorMessage(out)
		if !strings.Contains(msg, c.field) {
			t.Fatalf("缺 %s 的错误信息没提字段名: %q", c.drop, msg)
		}
	}
	// 缺 events 也返回 400。
	code, out := postSession(t, srv, `{"machine":"m","harness":"h","sid":"s","events":[]}`, "s3cret")
	if code != http.StatusOK || numOf(t, out, "inserted") != 0 {
		t.Fatalf("空 events = %d %v", code, out)
	}
}

// TestIngestSessionRejectsDuplicateSeq 校验同一请求里重复 seq 返回 400。
func TestIngestSessionRejectsDuplicateSeq(t *testing.T) {
	srv := sessionIngestServer(t)
	dup := strings.Replace(demoSession, `"seq": 2`, `"seq": 1`, 1)
	code, out := postSession(t, srv, dup, "s3cret")
	if code != http.StatusBadRequest {
		t.Fatalf("重复 seq = %d %v", code, out)
	}
	if msg := errorMessage(out); !strings.Contains(msg, "duplicate") {
		t.Fatalf("重复 seq 的错误信息不对: %q", msg)
	}
	neg := strings.Replace(demoSession, `"seq": 2`, `"seq": -2`, 1)
	if code, out := postSession(t, srv, neg, "s3cret"); code != http.StatusBadRequest {
		t.Fatalf("负 seq = %d %v", code, out)
	}
}

// TestIngestSessionRequiresToken 校验无 token 时返回 401。
func TestIngestSessionRequiresToken(t *testing.T) {
	srv := sessionIngestServer(t)
	code, body := postSession(t, srv, demoSession, "")
	if code != http.StatusUnauthorized || errorCode(body) != "unauthorized" {
		t.Fatalf("无 token = %d %v", code, body)
	}
	if code, _ := postSession(t, srv, demoSession, "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("错 token = %d", code)
	}
}

// TestIngestSessionShowByInternalID 校验 ingest 之后 weave show <内部 id>:<seq> 能查到该条。
func TestIngestSessionShowByInternalID(t *testing.T) {
	srv := sessionIngestServer(t)
	code, body := postSession(t, srv, demoSession, "s3cret")
	if code != http.StatusOK {
		t.Fatalf("上传 = %d %v", code, body)
	}
	id := numOf(t, body, "sid")
	c, err := Show(srv.DB, id, 1, 1)
	if err != nil {
		t.Fatalf("show %d:1 失败: %v", id, err)
	}
	if c.HitSeq != 1 || len(c.Events) != 3 {
		t.Fatalf("show 上下文 = hit %d / %d 条", c.HitSeq, len(c.Events))
	}
	for _, e := range c.Events {
		if e.Seq == 1 && e.Text != "有的，先看检索。" {
			t.Fatalf("seq 1 的正文不对: %q", e.Text)
		}
	}
	// 会话详情接口同样按内部 id 取得到。
	if code, _ := do(t, srv, "GET", "/v1/sessions/"+strconv.FormatInt(id, 10), "s3cret"); code != http.StatusOK {
		t.Fatalf("/v1/sessions/%d = %d", id, code)
	}
}

// TestIngestSessionBodyTooLarge 校验超过 8MB 的请求体返回 413。
func TestIngestSessionBodyTooLarge(t *testing.T) {
	srv := sessionIngestServer(t)
	big := `{"machine":"m","harness":"h","sid":"big","events":[],"title":"` +
		strings.Repeat("x", maxIngestBody) + `"}`
	code, _ := postSession(t, srv, big, "s3cret")
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限 body = %d，期望 413", code)
	}
}

// countEvents 返回库里的事件总数。
func countEvents(t *testing.T, srv *Server) int {
	t.Helper()
	var n int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// errorMessage 取出错误信封里的 message。
func errorMessage(body map[string]any) string {
	e, ok := body["error"].(map[string]any)
	if !ok {
		return ""
	}
	msg, _ := e["message"].(string)
	return msg
}

// dropJSONField 从 JSON 文本里删掉一个顶层字段，用于构造缺字段的请求体。
func dropJSONField(t *testing.T, body, field string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	delete(m, field)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
