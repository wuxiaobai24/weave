package weave

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// apiDo 发一个带 JSON 体的请求，返回状态码与解出来的 map。
// 用 Bearer 头鉴权，与 /v1 的约定一致 —— 写端点不读 cookie。
func apiDo(t *testing.T, srv *Server, method, target, body string) (int, map[string]any) {
	t.Helper()
	var rd *strings.Reader
	if body == "" {
		rd = strings.NewReader("")
	} else {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rd)
	req.Header.Set("Content-Type", "application/json")
	if srv.Token != "" {
		req.Header.Set("Authorization", "Bearer "+srv.Token)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: 响应不是 JSON: %q", method, target, rec.Body.String())
		}
	}
	return rec.Code, out
}

// apiServer 在临时数据目录里铺一页带 sources 的 wiki 与一条页面批注。
func apiServer(t *testing.T) *Server {
	t.Helper()
	srv, _ := wikiWebServer(t)
	srv.Token = "s3cret"
	return srv
}

// TestWikiAPIList 校验 GET /v1/wiki 返回页面清单。
func TestWikiAPIList(t *testing.T) {
	srv := apiServer(t)
	code, body := apiDo(t, srv, http.MethodGet, "/v1/wiki", "")
	if code != 200 {
		t.Fatalf("GET /v1/wiki = %d", code)
	}
	if total, _ := body["total"].(float64); total != 2 {
		t.Fatalf("total = %v，期望 2", body["total"])
	}
	pages, _ := body["pages"].([]any)
	if len(pages) != 2 {
		t.Fatalf("pages 有 %d 项", len(pages))
	}
}

// TestWikiAPIReadRendersHTML 校验读端点同时给出 markdown 与渲染后的 HTML。
// 独立前端靠 html 字段直接展示，不必在 JS 里复刻 goldmark 与图表围栏。
func TestWikiAPIReadRendersHTML(t *testing.T) {
	srv := apiServer(t)
	code, body := apiDo(t, srv, http.MethodGet, "/v1/wiki/pages/topics/nginx-502.md", "")
	if code != 200 {
		t.Fatalf("GET page = %d", code)
	}
	if b, _ := body["body"].(string); !strings.Contains(b, "上游超时") {
		t.Fatalf("body 缺正文: %v", b)
	}
	h, _ := body["html"].(string)
	if !strings.Contains(h, "<p") || !strings.Contains(h, "上游超时") {
		t.Fatalf("html 未渲染: %v", h)
	}
	// 段落应带批注锚点 data-a，这是独立前端能挂批注的前提。
	if !strings.Contains(h, "data-a=") {
		t.Fatalf("html 缺批注锚点: %v", h)
	}
	// 双链应被改写成站内链接，这是渲染阶段做的。
	if !strings.Contains(h, "/wiki/topics/nginx-timeouts.md") {
		t.Fatalf("html 未改写双链: %v", h)
	}
	if _, ok := body["hash"]; !ok {
		t.Fatal("缺 hash，调用方无法做乐观锁")
	}
}

// TestWikiAPIWriteThenRead 校验写端点落盘并能读回来。
func TestWikiAPIWriteThenRead(t *testing.T) {
	srv := apiServer(t)
	code, res := apiDo(t, srv, http.MethodPost, "/v1/wiki/pages/topics/new-page.md/write",
		`{"body":"# 新页\n\n正文。","sources":[]}`)
	if code != 200 {
		t.Fatalf("write = %d %v", code, res)
	}
	if p, _ := res["path"].(string); p != "topics/new-page.md" {
		t.Fatalf("path = %v", res["path"])
	}
	if created, _ := res["created"].(bool); !created {
		t.Fatal("新建页应带 created=true")
	}
	_, got := apiDo(t, srv, http.MethodGet, "/v1/wiki/pages/topics/new-page.md", "")
	if b, _ := got["body"].(string); !strings.Contains(b, "正文") {
		t.Fatalf("读回正文不对: %v", got["body"])
	}
}

// TestWikiAPIWriteConflict 校验 base_hash 不匹配时返回 409 并带上当前哈希。
func TestWikiAPIWriteConflict(t *testing.T) {
	srv := apiServer(t)
	code, res := apiDo(t, srv, http.MethodPost, "/v1/wiki/pages/topics/nginx-502.md/write",
		`{"body":"# 改了","base_hash":"deadbeef"}`)
	if code != http.StatusConflict {
		t.Fatalf("冲突应为 409，实际 %d %v", code, res)
	}
	if cur, _ := res["current_hash"].(string); cur == "" {
		t.Fatal("409 应带 current_hash 供调用方合并")
	}
}

// TestWikiAPIPatch 校验局部替换。
func TestWikiAPIPatch(t *testing.T) {
	srv := apiServer(t)
	code, res := apiDo(t, srv, http.MethodPost, "/v1/wiki/pages/topics/nginx-502.md/patch",
		`{"replace":"上游超时导致的 502","with":"上游超时导致的 502（已补）"}`)
	if code != 200 {
		t.Fatalf("patch = %d %v", code, res)
	}
	_, got := apiDo(t, srv, http.MethodGet, "/v1/wiki/pages/topics/nginx-502.md", "")
	if b, _ := got["body"].(string); !strings.Contains(b, "已补") {
		t.Fatalf("替换未生效: %v", b)
	}
}

// TestWikiAPICommentAddAndResolve 校验段落批注的加与解决。
func TestWikiAPICommentAddAndResolve(t *testing.T) {
	srv := apiServer(t)
	code, c := apiDo(t, srv, http.MethodPost, "/v1/wiki/comments",
		`{"path":"topics/nginx-502.md","quote":"上游超时导致的","body":"确认一下版本"}`)
	if code != 200 {
		t.Fatalf("comment add = %d %v", code, c)
	}
	id, _ := c["id"].(float64)
	if id <= 0 {
		t.Fatalf("批注 id = %v", c["id"])
	}
	if a, _ := c["anchor"].(string); a == "" {
		t.Fatal("批注应带 anchor")
	}
	// 读页面默认带未解决批注。
	_, page := apiDo(t, srv, http.MethodGet, "/v1/wiki/pages/topics/nginx-502.md", "")
	cs, _ := page["comments"].([]any)
	if len(cs) != 1 {
		t.Fatalf("页面应带 1 条未解决批注，实际 %d", len(cs))
	}
	code, solved := apiDo(t, srv, http.MethodPost, "/v1/wiki/comments/resolve", `{"id":1}`)
	if code != 200 {
		t.Fatalf("resolve = %d %v", code, solved)
	}
	_, page = apiDo(t, srv, http.MethodGet, "/v1/wiki/pages/topics/nginx-502.md", "")
	if cs, _ := page["comments"].([]any); len(cs) != 0 {
		t.Fatalf("解决后不应再列出未解决批注，实际 %d", len(cs))
	}
}

// TestWikiAPIConfirmRefusesDrift 校验引用漂移时 confirm 返回 409 并列出漂移项。
// 这里没有真实会话，sources 指向不存在的 ref，属于 broken 而不是 drifted；
// 两种都不该被确认，这里断言至少被拒且状态码是 4xx。
func TestWikiAPIConfirmRefusesBadSources(t *testing.T) {
	srv := apiServer(t)
	code, res := apiDo(t, srv, http.MethodPost, "/v1/wiki/pages/topics/nginx-timeouts.md/confirm", "")
	if code != http.StatusBadRequest && code != http.StatusConflict {
		t.Fatalf("无 sources 的页 confirm 应被拒，实际 %d %v", code, res)
	}
}

// TestWikiAPIDelete 校验删除后读回 404。
func TestWikiAPIDelete(t *testing.T) {
	srv := apiServer(t)
	code, res := apiDo(t, srv, http.MethodDelete, "/v1/wiki/pages/topics/nginx-502.md", "")
	if code != 200 {
		t.Fatalf("delete = %d %v", code, res)
	}
	if code, _ := apiDo(t, srv, http.MethodGet, "/v1/wiki/pages/topics/nginx-502.md", ""); code != 404 {
		t.Fatalf("删后读应 404，实际 %d", code)
	}
}

// TestWikiAPILint 校验 lint 端点。
func TestWikiAPILint(t *testing.T) {
	srv := apiServer(t)
	code, body := apiDo(t, srv, http.MethodGet, "/v1/wiki/lint", "")
	if code != 200 {
		t.Fatalf("lint = %d", code)
	}
	if _, ok := body["no_sources"]; !ok {
		t.Fatalf("lint 缺 no_sources 字段: %v", body)
	}
}

// TestGateAPILifecycle 校验开闸门、加批注、决定、再读。
func TestGateAPILifecycle(t *testing.T) {
	srv := apiServer(t)
	code, g := apiDo(t, srv, http.MethodPost, "/v1/gates",
		`{"body":"# 计划\n\n第一步。\n\n第二步。","title":"重试改造","kind":"plan","ttl_seconds":600}`)
	if code != 200 {
		t.Fatalf("open = %d %v", code, g)
	}
	id := int64(g["id"].(float64))
	if id <= 0 {
		t.Fatalf("id = %v", g["id"])
	}
	// 拿到段落的锚点后再挂批注。
	_, detail := apiDo(t, srv, http.MethodGet, "/v1/gates/1", "")
	if _, ok := detail["hash"]; !ok {
		t.Fatal("闸门详情缺 hash")
	}
	code, c := apiDo(t, srv, http.MethodPost, "/v1/gates/1/comment",
		`{"quote":"第一步","body":"这里要补回滚"}`)
	if code != 200 {
		t.Fatalf("comment = %d %v", code, c)
	}
	code, decided := apiDo(t, srv, http.MethodPost, "/v1/gates/1/decide",
		`{"status":"annotated","note":"看批注"}`)
	if code != 200 {
		t.Fatalf("decide = %d %v", code, decided)
	}
	if s, _ := decided["status"].(string); s != "annotated" {
		t.Fatalf("状态应为 annotated，实际 %v", decided["status"])
	}
	// 决定与批注一次交全，调用方不必再发一次请求。
	if cs, _ := decided["comments"].([]any); len(cs) != 1 {
		t.Fatalf("decide 应带回 1 条批注，实际 %v", decided["comments"])
	}
	// 重复决定必须 409，不能静默覆盖。
	if code, _ := apiDo(t, srv, http.MethodPost, "/v1/gates/1/decide",
		`{"status":"approved"}`); code != http.StatusConflict {
		t.Fatalf("重复决定应 409，实际 %d", code)
	}
	// 已决的闸门不能再加批注。
	if code, _ := apiDo(t, srv, http.MethodPost, "/v1/gates/1/comment",
		`{"quote":"第二步","body":"再看一眼"}`); code != http.StatusConflict {
		t.Fatalf("已决后加批注应 409，实际 %d", code)
	}
	// 列表里能看到。
	_, list := apiDo(t, srv, http.MethodGet, "/v1/gates", "")
	if total, _ := list["total"].(float64); total != 1 {
		t.Fatalf("列表应有 1 条，实际 %v", list["total"])
	}
}

// TestGateAPIListRejectsBadStatus 校验非法 status 被拒。
func TestGateAPIListRejectsBadStatus(t *testing.T) {
	srv := apiServer(t)
	if code, _ := apiDo(t, srv, http.MethodGet, "/v1/gates?status=nope", ""); code != 400 {
		t.Fatalf("非法 status 应 400，实际 %d", code)
	}
}

// TestReviewAPILifecycle 校验评审的列表与 404。
// 采集 diff 需要真实仓库，这里只验路由与错误映射。
func TestReviewAPILifecycle(t *testing.T) {
	srv := apiServer(t)
	code, body := apiDo(t, srv, http.MethodGet, "/v1/reviews", "")
	if code != 200 {
		t.Fatalf("list = %d", code)
	}
	if total, _ := body["total"].(float64); total != 0 {
		t.Fatalf("空库应有 0 条评审，实际 %v", body["total"])
	}
	if code, _ := apiDo(t, srv, http.MethodGet, "/v1/reviews/rv-nope", ""); code != 404 {
		t.Fatalf("不存在的评审应 404，实际 %d", code)
	}
}

// TestMessageAPIReadAndReply 校验消息的两条写端点。
func TestMessageAPIReadAndReply(t *testing.T) {
	srv := apiServer(t)
	st := srv.messages()
	m, err := st.Send(Message{Body: "索引慢了", Kind: "note"})
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := apiDo(t, srv, http.MethodPost, "/v1/messages/read",
		`{"id":`+itoa64(m.ID)+`}`); code != 200 {
		t.Fatalf("read = %d", code)
	}
	if code, _ := apiDo(t, srv, http.MethodPost, "/v1/messages/reply",
		`{"id":`+itoa64(m.ID)+`,"reply":"收到"}`); code != 200 {
		t.Fatalf("reply = %d", code)
	}
	_, list := apiDo(t, srv, http.MethodGet, "/v1/messages", "")
	msgs, _ := list["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("应有 1 条消息，实际 %d", len(msgs))
	}
	one := msgs[0].(map[string]any)
	if r, _ := one["reply"].(string); r != "收到" {
		t.Fatalf("回复未写入: %v", one)
	}
	if code, _ := apiDo(t, srv, http.MethodPost, "/v1/messages/read", `{"id":99999}`); code != 404 {
		t.Fatalf("不存在的消息应 404，实际 %d", code)
	}
}

// TestAPIWriteNeedsAuth 校验写端点没有凭据时被拒。
func TestAPIWriteNeedsAuth(t *testing.T) {
	srv := apiServer(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/wiki/pages/topics/x.md/write",
		strings.NewReader(`{"body":"# x"}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无凭据写入应 401，实际 %d", rec.Code)
	}
}

// TestAPIUnknownEndpoint 校验未实现的路由仍是 404 而不是落到别的分支。
func TestAPIUnknownEndpoint(t *testing.T) {
	srv := apiServer(t)
	for _, p := range []string{"/v1/nope", "/v1/wiki/pages/a/b/nope"} {
		if code, _ := apiDo(t, srv, http.MethodGet, p, ""); code != 404 {
			t.Fatalf("%s 应 404，实际 %d", p, code)
		}
	}
}

// itoa64 是测试里拼 JSON 用的整数格式化。
func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}
