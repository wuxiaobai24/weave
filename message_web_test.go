package weave

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// inboxServer 造一个带固定时钟的 serve，库是空的，只有 messages 表。
func inboxServer(t *testing.T) *Server {
	t.Helper()
	srv := testServer(t)
	srv.Token = ""
	srv.Now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC) }
	return srv
}

// postFormBody 发一个带表单体的 POST，同时返回响应体文本。
func postFormBody(t *testing.T, srv *Server, target string, form url.Values) (int, http.Header, string) {
	t.Helper()
	req := httptest.NewRequest("POST", target, strings.NewReader(withCSRFValues(srv, form).Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Header(), rec.Body.String()
}

// sendMsg 往库里塞一条消息，返回它的 id。
func sendMsg(t *testing.T, srv *Server, m Message) int64 {
	t.Helper()
	got, err := (&MessageStore{DB: srv.DB, Author: "agent:pi@ob", Now: srv.Now}).Send(m)
	if err != nil {
		t.Fatal(err)
	}
	return got.ID
}

// TestMessageSendAndInboxGroups 校验 action 进「需要你」、note 进「通知」，都已附加字段。
func TestMessageSendAndInboxGroups(t *testing.T) {
	srv := inboxServer(t)
	sendMsg(t, srv, Message{Body: "hc-tui 速查写完了", RefPage: "topics/hc-tui.md"})
	sendMsg(t, srv, Message{Body: "部署等你批准，我停在这了", Kind: KindAction})

	code, _, body := get(t, srv, "/inbox", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /inbox = %d", code)
	}
	for _, want := range []string{"需要你 · 1", "通知 · 1", "部署等你批准", "hc-tui 速查写完了",
		`href="/wiki/topics/hc-tui.md"`, `class="badge action"`, `class="badge note"`,
		"agent:pi@ob", "刚刚", `action="/inbox/2/reply"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("/inbox 缺 %q", want)
		}
	}
	// action 组要排在 note 组前面。
	if strings.Index(body, "部署等你批准") > strings.Index(body, "hc-tui 速查写完了") {
		t.Fatal("action 组没有置顶")
	}
	if m := externalRef.FindAllString(body, -1); len(m) > 0 {
		t.Fatalf("页面引用了外部资源: %v", m)
	}
}

// TestInboxRefSessionLink 校验 ref_session 链到 /s/{id}。
func TestInboxRefSessionLink(t *testing.T) {
	srv := inboxServer(t)
	sendMsg(t, srv, Message{Body: "这条挂会话", RefSession: 7, Kind: KindAction})
	_, _, body := get(t, srv, "/inbox", nil)
	if !strings.Contains(body, `href="/s/7"`) {
		t.Fatal("ref_session 没渲染成链接")
	}
}

// TestInboxEmptyState 校验空库时给出「没有等你处理的事」。
func TestInboxEmptyState(t *testing.T) {
	srv := inboxServer(t)
	_, _, body := get(t, srv, "/inbox", nil)
	if !strings.Contains(body, "没有等你处理的事") {
		t.Fatal("空状态文案缺失")
	}
	if strings.Contains(body, `class="inbox"`) {
		t.Fatal("空库不该渲染卡片列表")
	}
}

// TestInboxReadMarksGone 校验标记已读后从两个分组消失，且已读计数出现。
func TestInboxReadMarksGone(t *testing.T) {
	srv := inboxServer(t)
	noteID := sendMsg(t, srv, Message{Body: "索引跑完了"})
	sendMsg(t, srv, Message{Body: "部署等你批准", Kind: KindAction})

	code, hdr := postForm(t, srv, "/inbox/"+strconv.FormatInt(noteID, 10)+"/read", url.Values{})
	if code != http.StatusFound || hdr.Get("Location") != "/inbox" {
		t.Fatalf("POST read = %d %q", code, hdr.Get("Location"))
	}
	_, _, body := get(t, srv, "/inbox", nil)
	if strings.Contains(body, "索引跑完了") {
		t.Fatal("已读消息仍在未读区")
	}
	if !strings.Contains(body, "已读 · 1") {
		t.Fatal("已读计数没出现")
	}
	// 已读区折叠，正文不出现，但 action 那条还在原组。
	if !strings.Contains(body, "需要你 · 1") || !strings.Contains(body, "部署等你批准") {
		t.Fatal("未读 action 被误删")
	}
	// 重复标记已读不报错，也不改首次时间。
	first := readAtOf(t, srv, noteID)
	if code, _ := postForm(t, srv, "/inbox/"+strconv.FormatInt(noteID, 10)+"/read", url.Values{}); code != http.StatusFound {
		t.Fatalf("重复已读 = %d", code)
	}
	if again := readAtOf(t, srv, noteID); again != first {
		t.Fatalf("重复已读改了首次时间: %q → %q", first, again)
	}
}

// readAtOf 读一条消息的 read_at。
func readAtOf(t *testing.T, srv *Server, id int64) string {
	t.Helper()
	var v string
	if err := srv.DB.QueryRow(`SELECT COALESCE(read_at,'') FROM messages WHERE id=?`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// TestInboxReplyWritesAndEchoes 校验回复写入 reply/replied_at、同时标记已读并回显。
func TestInboxReplyWritesAndEchoes(t *testing.T) {
	srv := inboxServer(t)
	id := sendMsg(t, srv, Message{Body: "部署等你批准", Kind: KindAction})

	code, hdr := postForm(t, srv, "/inbox/"+strconv.FormatInt(id, 10)+"/reply",
		url.Values{"reply": {"批准了，继续"}})
	if code != http.StatusFound || hdr.Get("Location") != "/inbox" {
		t.Fatalf("POST reply = %d %q", code, hdr.Get("Location"))
	}
	ms, err := (&MessageStore{DB: srv.DB}).List(MessageFilter{})
	if err != nil || len(ms) != 1 {
		t.Fatalf("List = %v %v", ms, err)
	}
	if ms[0].Reply != "批准了，继续" || ms[0].RepliedAt == "" || ms[0].ReadAt == "" {
		t.Fatalf("回复没落库: %+v", ms[0])
	}
	_, _, body := get(t, srv, "/inbox", nil)
	if !strings.Contains(body, "批准了，继续") {
		t.Fatal("回复没有回显")
	}
	if strings.Contains(body, "需要你 · 1") {
		t.Fatal("回复后该条仍留在需要你组")
	}
}

// TestInboxReplyEmptyRejected 校验空回复返回 400 且不落库。
func TestInboxReplyEmptyRejected(t *testing.T) {
	srv := inboxServer(t)
	id := sendMsg(t, srv, Message{Body: "等你确认"})
	if code, _, body := postFormBody(t, srv, "/inbox/"+strconv.FormatInt(id, 10)+"/reply",
		url.Values{"reply": {"  "}}); code != http.StatusBadRequest {
		t.Fatalf("空回复 = %d", code)
	} else if !strings.Contains(body, "回复不能为空") {
		t.Fatal("错误原因没有显示在页面上")
	}
}

// TestInboxMissingID 校验不存在 id 返回 404。
func TestInboxMissingID(t *testing.T) {
	srv := inboxServer(t)
	if code, _ := postForm(t, srv, "/inbox/999/read", url.Values{}); code != http.StatusNotFound {
		t.Fatalf("不存在 id 已读 = %d", code)
	}
	if code, _ := postForm(t, srv, "/inbox/999/reply", url.Values{"reply": {"x"}}); code != http.StatusNotFound {
		t.Fatalf("不存在 id 回复 = %d", code)
	}
}

// TestInboxMethodAndPath 校验方法和路径边界。
func TestInboxMethodAndPath(t *testing.T) {
	srv := inboxServer(t)
	if code, _ := postForm(t, srv, "/inbox", url.Values{}); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /inbox = %d", code)
	}
	if code, _, _ := get(t, srv, "/inbox/1/read", nil); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /inbox/1/read = %d", code)
	}
	for _, p := range []string{"/inbox/", "/inbox/abc/read", "/inbox/1/delete", "/inbox/1"} {
		if code, _, _ := get(t, srv, p, nil); code != http.StatusNotFound {
			t.Fatalf("GET %s = %d", p, code)
		}
	}
	if _, _, ok := inboxPath("/inbox/12/read"); !ok {
		t.Fatal("inboxPath(/inbox/12/read) 应成立")
	}
}

// TestMessageStoreFilter 校验 kind 与 unread 过滤。
func TestMessageStoreFilter(t *testing.T) {
	srv := inboxServer(t)
	st := &MessageStore{DB: srv.DB, Author: "agent", Now: srv.Now}
	a, err := st.Send(Message{Body: "要你批准", Kind: KindAction})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Send(Message{Body: "跑完了"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Read(a.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.List(MessageFilter{Unread: true}); len(got) != 1 || got[0].Body != "跑完了" {
		t.Fatalf("unread 过滤 = %+v", got)
	}
	if got, _ := st.List(MessageFilter{Kind: KindAction}); len(got) != 1 || got[0].Body != "要你批准" {
		t.Fatalf("kind 过滤 = %+v", got)
	}
	if _, err := st.Send(Message{Body: "  "}); err == nil {
		t.Fatal("空正文应被拒绝")
	}
	if _, err := st.Send(Message{Body: "x", Kind: "chat"}); err == nil {
		t.Fatal("非法 kind 应被拒绝")
	}
}

// TestFmtAgo 校验相对时间的分档。
func TestFmtAgo(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(tsLayout) }
	cases := []struct {
		in   string
		want string
	}{
		{at(10 * time.Second), "刚刚"},
		{at(12 * time.Minute), "12 分钟前"},
		{at(3 * time.Hour), "3 小时前"},
		{at(5 * 24 * time.Hour), "5 天前"},
		{"", ""},
	}
	for _, c := range cases {
		if got := fmtAgo(c.in, now); got != c.want && c.in != "" {
			t.Fatalf("fmtAgo(%q) = %q，想要 %q", c.in, got, c.want)
		}
	}
	if got := fmtAgo(at(400*24*time.Hour), now); !regexp.MustCompile(`^\d{4}-`).MatchString(got) {
		t.Fatalf("过久应退回绝对时间，得到 %q", got)
	}
}

// TestInboxSameDBAsSend 复现 t-08 回归：只设 WEAVE_DATA、不给 --data 时，
// send 写的库必须就是 serve 打开的库，/inbox 要能看到那条消息。
func TestInboxSameDBAsSend(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WEAVE_DATA", dir)
	t.Setenv("WEAVE_DB", "")

	db, err := Open(DbPath(""))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := func() time.Time { return time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC) }
	if _, err := (&MessageStore{DB: db, Author: "agent:pi@ob", Now: now}).Send(
		Message{Body: "环境变量这条也要看到", Kind: KindAction}); err != nil {
		t.Fatal(err)
	}
	if DbPath("") != dir+"/weave.db" {
		t.Fatalf("send 的库不在 WEAVE_DATA 下: %q", DbPath(""))
	}
	// serve 走同一份归一结果，读到的是同一张表。
	srv := &Server{DB: db, Token: "", Data: DataDir(""), Now: now}
	_, _, body := get(t, srv, "/inbox", nil)
	if !strings.Contains(body, "环境变量这条也要看到") {
		t.Fatal("serve 与 send 不是同一个库，/inbox 看不到消息")
	}
	if !strings.Contains(body, "需要你 · 1") {
		t.Fatal("action 消息没进「需要你」组")
	}
}
