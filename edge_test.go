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
	"sync/atomic"
	"testing"
	"time"
)

// piBlock 是一段可切成多块的 pi 会话内容，第一块含 session 头与一条消息。
const (
	piBlockA = `{"type":"session","id":"edge-1","timestamp":"2026-02-01T00:00:00.000Z","cwd":"/proj/edge"}
{"type":"message","timestamp":"2026-02-01T00:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"采集链路连通性检查"}]}}
`
	piBlockB = `{"type":"message","timestamp":"2026-02-01T00:00:02.000Z","message":{"role":"assistant","content":[{"type":"text","text":"已经收到增量块"}]}}
{"type":"message","timestamp":"2026-02-01T00:00:03.000Z","message":{"role":"user","content":[{"type":"text","text":"再补一条消息"}]}}
`
)

// srcPath 是 edge 侧看到的源文件路径，也是 hub 归档路径的哈希输入。
const srcPath = "/home/fake/.pi/agent/sessions/--proj--/s.jsonl"

// ingestReq 构造一个 ingest 请求。
func ingestReq(t *testing.T, machine, harness, path string, offset, size int64, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/ingest", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer s3cret")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Weave-Machine", machine)
	req.Header.Set("X-Weave-Harness", harness)
	req.Header.Set("X-Weave-Path", url.PathEscape(path))
	req.Header.Set("X-Weave-Offset", strconv.FormatInt(offset, 10))
	req.Header.Set("X-Weave-Size", strconv.FormatInt(size, 10))
	req.ContentLength = size - offset
	return req
}

// ingestDo 发一个 ingest 请求并解响应。
func ingestDo(t *testing.T, srv *Server, req *http.Request) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil && rec.Body.Len() > 0 {
		t.Fatalf("ingest 响应不是 JSON: %q", rec.Body.String())
	}
	return rec.Code, body
}

// ingestServer 建一个带 data 目录的空 hub。
func ingestServer(t *testing.T) (*Server, string) {
	t.Helper()
	data := t.TempDir()
	db, err := Open(filepath.Join(data, "weave.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &Server{DB: db, Token: "s3cret", Data: data}, data
}

// TestIngestAppendsAndIndexes 校验分两块上传后归档字节完整、会话已入库。
func TestIngestAppendsAndIndexes(t *testing.T) {
	srv, data := ingestServer(t)
	size1 := int64(len(piBlockA))
	code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, size1, piBlockA))
	if code != http.StatusOK || body["indexed"] != true || int64(body["offset"].(float64)) != size1 {
		t.Fatalf("第一块 = %d %v", code, body)
	}

	full := size1 + int64(len(piBlockB))
	code, body = ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, size1, full, piBlockB))
	if code != http.StatusOK || int64(body["offset"].(float64)) != full {
		t.Fatalf("第二块 = %d %v", code, body)
	}

	raw, err := os.ReadFile(RawPath(data, "m1", "pi", srcPath))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != piBlockA+piBlockB {
		t.Fatalf("归档字节不完整: %d 字节", len(raw))
	}
	events, sessions, err := Count(srv.DB)
	if err != nil {
		t.Fatal(err)
	}
	if sessions != 1 || events != 3 {
		t.Fatalf("入库 = %d sessions / %d events, 期望 1/3", sessions, events)
	}
}

// TestIngestDuplicateIsIdempotent 校验同一段重传不会让事件数增长。
func TestIngestDuplicateIsIdempotent(t *testing.T) {
	srv, _ := ingestServer(t)
	full := int64(len(piBlockA + piBlockB))
	for i := 0; i < 3; i++ {
		code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, full, piBlockA+piBlockB))
		if code != http.StatusOK {
			t.Fatalf("第 %d 次整份上传 = %d %v", i+1, code, body)
		}
	}
	events, sessions, err := Count(srv.DB)
	if err != nil {
		t.Fatal(err)
	}
	if sessions != 1 || events != 3 {
		t.Fatalf("重传后 = %d sessions / %d events, 期望 1/3", sessions, events)
	}
}

// TestIngestMidOffsetConflict 校验从中段续传但归档末尾对不上时返回 409 need_full，且不改归档。
func TestIngestMidOffsetConflict(t *testing.T) {
	srv, data := ingestServer(t)
	full := int64(len(piBlockA + piBlockB))
	if code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, full, piBlockA+piBlockB)); code != http.StatusOK {
		t.Fatalf("整份 = %d %v", code, body)
	}
	mid := int64(len(piBlockA))
	code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, mid, full, piBlockB))
	if code != http.StatusConflict || body["need_full"] != true {
		t.Fatalf("中段续传冲突 = %d %v", code, body)
	}
	raw, err := os.ReadFile(RawPath(data, "m1", "pi", srcPath))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != piBlockA+piBlockB {
		t.Fatalf("冲突时归档被改动了: %d 字节", len(raw))
	}
}

// TestIngestStateLossIsIdempotent 校验 edge 丢掉状态文件后从 0 重传：
// 归档已经是完整内容时只重解析，不追加字节也不产生重复事件。
func TestIngestStateLossIsIdempotent(t *testing.T) {
	srv, data := ingestServer(t)
	full := int64(len(piBlockA + piBlockB))
	if code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, full, piBlockA+piBlockB)); code != http.StatusOK {
		t.Fatalf("整份 = %d %v", code, body)
	}
	// 模拟 edge 状态丢失：从 offset 0 重传同一份完整内容。
	code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, full, piBlockA+piBlockB))
	if code != http.StatusOK || int64(body["offset"].(float64)) != full || body["indexed"] != true {
		t.Fatalf("失状态重传 = %d %v", code, body)
	}
	raw, err := os.ReadFile(RawPath(data, "m1", "pi", srcPath))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != piBlockA+piBlockB {
		t.Fatalf("重传后归档被拉长或截断: %d 字节", len(raw))
	}
	events, sessions, err := Count(srv.DB)
	if err != nil {
		t.Fatal(err)
	}
	if sessions != 1 || events != 3 {
		t.Fatalf("重传后 = %d sessions / %d events, 期望 1/3", sessions, events)
	}
}

func TestIngestReplacementValidatesBodyAndUsesNewContent(t *testing.T) {
	srv, data := ingestServer(t)
	size := int64(len(piBlockA))
	if code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, size, piBlockA)); code != http.StatusOK {
		t.Fatalf("initial ingest = %d %v", code, body)
	}
	if code, _ := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, size+1, "short")); code != http.StatusBadRequest {
		t.Fatalf("incomplete replacement = %d", code)
	}
	raw := RawPath(data, "m1", "pi", srcPath)
	if got, err := os.ReadFile(raw); err != nil || string(got) != piBlockA {
		t.Fatalf("incomplete replacement changed raw: %q, %v", got, err)
	}
	replacement := strings.Replace(piBlockA, "采集链路连通性检查", "等长替换链路再检查", 1)
	if int64(len(replacement)) != size {
		t.Fatal("replacement fixture must have the same length")
	}
	if code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, size, replacement)); code != http.StatusOK || body["indexed"] != true {
		t.Fatalf("replacement = %d %v", code, body)
	}
	hits, err := Search(srv.DB, SearchOpts{Query: "等长替换链路再检查", Limit: 1})
	if err != nil || len(hits) != 1 {
		t.Fatalf("replacement search = %+v, %v", hits, err)
	}
}

func TestEdgeChunksLargeFilesAndRetriesLostAcknowledgement(t *testing.T) {
	srv, data := ingestServer(t)
	var requests atomic.Int32
	handler := srv.Handler()
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 2 {
			// The hub completes the write, but the edge gets an error instead of the acknowledgement.
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer hub.Close()
	home := t.TempDir()
	file := filepath.Join(home, ".pi", "agent", "sessions", "large.jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	padding := strings.Repeat(strings.Repeat(" ", 8191)+"\n", maxBlock/8192)
	if err := os.WriteFile(file, []byte(piBlockA+padding+piBlockB), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &Edge{Hub: hub.URL, Token: "s3cret", Machine: "m1", Home: home}
	_, err := e.RunOnce(t.Context())
	if state := e.state.Files[file]; err == nil || state == nil || state.Offset != maxBlock {
		t.Fatalf("first pass did not save first chunk: state=%+v, err=%v", state, err)
	}
	if n, err := e.RunOnce(t.Context()); err != nil || n != 1 || requests.Load() != 3 {
		t.Fatalf("retry = %d files, %d requests, %v", n, requests.Load(), err)
	}
	info, err := os.Stat(RawPath(data, "m1", "pi", file))
	if err != nil || info.Size() != int64(len(piBlockA)+len(padding)+len(piBlockB)) {
		t.Fatalf("large raw file = %v, %v", info, err)
	}
	if events, sessions, err := Count(srv.DB); err != nil || events != 3 || sessions != 1 {
		t.Fatalf("counts = %d events, %d sessions, %v", events, sessions, err)
	}
}

// TestIngestShrinkRebuilds 校验文件变短后从 0 重传会把归档与库一起换成新内容。
func TestIngestShrinkRebuilds(t *testing.T) {
	srv, data := ingestServer(t)
	long := int64(len(piBlockA + piBlockB))
	if code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, long, piBlockA+piBlockB)); code != http.StatusOK {
		t.Fatalf("整份 = %d %v", code, body)
	}
	short := int64(len(piBlockA))
	code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, short, piBlockA))
	if code != http.StatusOK || int64(body["offset"].(float64)) != short {
		t.Fatalf("文件变短 = %d %v", code, body)
	}
	raw, err := os.ReadFile(RawPath(data, "m1", "pi", srcPath))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != piBlockA {
		t.Fatalf("归档没跟着变短: %d 字节", len(raw))
	}
	events, sessions, err := Count(srv.DB)
	if err != nil {
		t.Fatal(err)
	}
	if sessions != 1 || events != 1 {
		t.Fatalf("变短后 = %d sessions / %d events, 期望 1/1", sessions, events)
	}
}

// TestIngestRejectsBadRequest 校验缺头与 body 长度不符返回 400。
func TestIngestRejectsBadRequest(t *testing.T) {
	srv, _ := ingestServer(t)
	req := ingestReq(t, "m1", "pi", srcPath, 0, 100, "short")
	if code, body := ingestDo(t, srv, req); code != http.StatusBadRequest || errorCode(body) != "bad_request" {
		t.Fatalf("长度不符 = %d %v", code, body)
	}
	req = ingestReq(t, "", "pi", srcPath, 0, 1, "x")
	if code, _ := ingestDo(t, srv, req); code != http.StatusBadRequest {
		t.Fatalf("缺 machine = %d", code)
	}
	// GET 走同一路径也不该被当成上传。
	get := httptest.NewRequest(http.MethodGet, "/v1/ingest", nil)
	get.Header.Set("Authorization", "Bearer s3cret")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, get)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /v1/ingest = %d", rec.Code)
	}
}

// TestIngestRequiresToken 校验无 token 时 ingest 返回 401。
func TestIngestRequiresToken(t *testing.T) {
	srv, _ := ingestServer(t)
	req := ingestReq(t, "m1", "pi", srcPath, 0, 1, "x")
	req.Header.Del("Authorization")
	if code, body := ingestDo(t, srv, req); code != http.StatusUnauthorized || errorCode(body) != "unauthorized" {
		t.Fatalf("无 token = %d %v", code, body)
	}
}

// TestRawPathIsStableAndSafe 校验归档路径可重复且不会跳出 data 目录。
func TestRawPathIsStableAndSafe(t *testing.T) {
	data := "/data"
	a := RawPath(data, "m1", "pi", srcPath)
	if a != RawPath(data, "m1", "pi", srcPath) {
		t.Fatal("同一输入两次算出不同路径")
	}
	if !strings.HasSuffix(a, "-s.jsonl") || !strings.Contains(a, "m1/pi/") {
		t.Fatalf("路径形状不对: %s", a)
	}
	evil := RawPath(data, "../../etc", "pi", "/x/../../y.jsonl")
	if !strings.HasPrefix(evil, filepath.Join(data, "raw")+string(os.PathSeparator)) {
		t.Fatalf("机器名可跳出数据目录: %s", evil)
	}
	if rel, err := filepath.Rel(data, evil); err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("归档路径跑到数据目录外: %s", evil)
	}
}

// TestIngestURL 校验 hub 地址被映射到 HTTP 采集地址与 WS 保活地址。
func TestIngestURL(t *testing.T) {
	for in, want := range map[string]string{
		"ws://127.0.0.1:18080": "http://127.0.0.1:18080/v1/ingest",
		"wss://hub.example/x":  "https://hub.example/v1/ingest",
		"http://1.2.3.4:9/abc": "http://1.2.3.4:9/v1/ingest",
	} {
		got, err := ingestURL(in)
		if err != nil || got != want {
			t.Fatalf("ingestURL(%q) = %q, %v; 期望 %q", in, got, err, want)
		}
	}
	if got := edgeWSURL("ws://127.0.0.1:18080"); got != "ws://127.0.0.1:18080/v1/edge" {
		t.Fatalf("edgeWSURL = %q", got)
	}
	if _, err := ingestURL("ftp://x"); err == nil {
		t.Fatal("非法 scheme 未报错")
	}
}

// TestEdgeSyncFileResendsOnShrink 校验文件变短后位点归零重传，落盘内容就是新内容。
func TestEdgeSyncFileResendsOnShrink(t *testing.T) {
	srv, data := ingestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	src := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(src, []byte(piBlockA+piBlockB), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &Edge{Hub: "ws" + strings.TrimPrefix(ts.URL, "http"), Token: "s3cret", Machine: "m1",
		Home: t.TempDir(), Interval: 10 * time.Millisecond}
	if err := e.init(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	full := &EdgeFile{Path: src, Harness: "pi", Inode: 1, Size: int64(len(piBlockA + piBlockB))}
	if ok, err := e.syncFile(ctx, *full); err != nil || !ok {
		t.Fatalf("首次上传 = %v %v", ok, err)
	}
	// 原地变短：inode 不变但 size 小于 offset，必须从 0 重传。
	if err := os.WriteFile(src, []byte(piBlockA), 0o644); err != nil {
		t.Fatal(err)
	}
	short := &EdgeFile{Path: src, Harness: "pi", Inode: 1, Size: int64(len(piBlockA))}
	if _, err := e.syncFile(ctx, *short); err != nil {
		t.Fatalf("变短上传 = %v", err)
	}
	raw, err := os.ReadFile(RawPath(data, "m1", "pi", src))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != piBlockA {
		t.Fatalf("归档没跟着变短: %d 字节", len(raw))
	}
	if e.state.Files[src].Offset != int64(len(piBlockA)) {
		t.Fatalf("位点 = %d, 期望 %d", e.state.Files[src].Offset, len(piBlockA))
	}
}

// TestEdgeStateRoundTrip 校验状态文件写出后能读回同样的位点。
func TestEdgeStateRoundTrip(t *testing.T) {
	home := t.TempDir()
	e := &Edge{Hub: "ws://127.0.0.1:1", Machine: "m9", Home: home}
	if err := e.init(); err != nil {
		t.Fatal(err)
	}
	e.state.Files["/a/b.jsonl"] = &edgeFileState{Inode: 42, Size: 100, Offset: 60}
	e.saveState()

	b, err := os.ReadFile(filepath.Join(home, edgeStateRel))
	if err != nil {
		t.Fatal(err)
	}
	var got edgeState
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Machine != "m9" || got.Files["/a/b.jsonl"].Offset != 60 || got.Files["/a/b.jsonl"].Inode != 42 {
		t.Fatalf("状态读回 = %+v", got)
	}
	// 重新载入走的是同一条路径。
	e2 := &Edge{Hub: "ws://127.0.0.1:1", Machine: "m9", Home: home}
	if err := e2.init(); err != nil {
		t.Fatal(err)
	}
	if e2.state.Files["/a/b.jsonl"].Offset != 60 {
		t.Fatalf("重载位点 = %d", e2.state.Files["/a/b.jsonl"].Offset)
	}
}

// TestEdgeRegistersAndAnswersPing 校验 WS 注册后 /v1/machines 显示 online，
// 断开后回到 false，而会话数据仍留在库里。
func TestEdgeRegistersAndAnswersPing(t *testing.T) {
	srv, _ := ingestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	src := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(src, []byte(piBlockA), 0o644); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	pdir := filepath.Join(home, ".pi", "agent", "sessions", "--proj--")
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "s.jsonl"), []byte(piBlockA), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	e := &Edge{Hub: "ws" + strings.TrimPrefix(ts.URL, "http"), Token: "s3cret", Machine: "m1",
		Home: home, Interval: 20 * time.Millisecond}
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()

	// 等注册 + 第一轮上传。
	deadline := time.Now().Add(5 * time.Second)
	var online bool
	for time.Now().Before(deadline) {
		code, body := do(t, srv, "GET", "/v1/machines", "s3cret")
		if code != http.StatusOK {
			t.Fatalf("machines = %d %v", code, body)
		}
		list := body["machines"].([]any)
		if len(list) == 1 {
			m := list[0].(map[string]any)
			if m["online"] == true && m["sessions"].(float64) == 1 && m["events"].(float64) == 1 {
				online = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !online {
		t.Fatalf("5s 内没看到 m1 online 且已入库")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run 返回 %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run 没有随 ctx 取消退出")
	}
	// 退出后立即查：连接已注销，online 必须是 false。
	_, body := do(t, srv, "GET", "/v1/machines", "s3cret")
	m := body["machines"].([]any)[0].(map[string]any)
	if m["online"] != false {
		t.Fatalf("退出后仍显示 online: %v", m)
	}
	if m["sessions"].(float64) != 1 {
		t.Fatalf("退出后会话数变了: %v", m)
	}
}

// TestScanEdgeRecursesIntoNestedSessionDirs 校验 omp/pi 的
// sessions/<dir>/<session-id>/*.jsonl 这类深一层结构也被采到。
func TestScanEdgeRecursesIntoNestedSessionDirs(t *testing.T) {
	home := t.TempDir()
	deep := filepath.Join(home, ".omp", "agent", "sessions", "-code-proj",
		"2026-09-05T13-45-28-418Z_01a071d1", "")
	deeper := filepath.Join(home, ".pi", "agent", "sessions", "--proj--",
		"2026-10-01T00-00-00-000Z_aaa", "nested")
	for _, d := range []string{deep, deeper} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(deep, "Agp9Research.jsonl"))
	writeFile(t, filepath.Join(deep, "SshlibResearch.jsonl"))
	writeFile(t, filepath.Join(deeper, "inner.jsonl"))
	// 浅层结构仍要采到。
	shallow := filepath.Join(home, ".pi", "agent", "sessions", "--proj--")
	writeFile(t, filepath.Join(shallow, "shallow.jsonl"))
	// 归档区不是本机会话，必须排除。
	archive := filepath.Join(home, rawRootRel, "m2", "pi")
	if err := os.MkdirAll(archive, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(archive, "archived.jsonl"))

	files, err := ScanEdge(home)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range files {
		got[filepath.Base(f.Path)] = f.Harness
	}
	want := map[string]string{
		"Agp9Research.jsonl":   "omp",
		"SshlibResearch.jsonl": "omp",
		"inner.jsonl":          "pi",
		"shallow.jsonl":        "pi",
	}
	if len(got) != len(want) {
		t.Fatalf("采到 %d 个文件 %v, 期望 %d 个", len(got), got, len(want))
	}
	for name, h := range want {
		if got[name] != h {
			t.Fatalf("%s 的 harness = %q, 期望 %q（全部: %v）", name, got[name], h, got)
		}
	}
}

// TestJobsRecursesIntoNestedSessionDirs 校验 index 侧的枚举与 edge 一致。
func TestJobsRecursesIntoNestedSessionDirs(t *testing.T) {
	home := t.TempDir()
	deep := filepath.Join(home, ".omp", "agent", "sessions", "-code-proj", "2026-09-05T13_01a0")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(deep, "deep.jsonl"))
	writeFile(t, filepath.Join(home, ".omp", "agent", "sessions", "-code-proj", "flat.jsonl"))

	jobs, err := Jobs(home)
	if err != nil {
		t.Fatal(err)
	}
	var omp int
	for _, j := range jobs {
		if j.Harness == "omp" {
			omp++
		}
	}
	if omp != 2 {
		t.Fatalf("omp 采到 %d 个文件, 期望 2 个（%+v）", omp, jobs)
	}
}

// writeFile 写一个最小的 pi 会话文件。
func writeFile(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(piBlockA), 0o644); err != nil {
		t.Fatal(err)
	}
}
