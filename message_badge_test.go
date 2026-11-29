package weave

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// badgeOf 从整页 HTML 里取出某个导航项的角标文本；没有角标时返回空串。
func badgeOf(body, href string) string {
	needle := `href="` + href + `"`
	i := strings.Index(body, needle)
	if i < 0 {
		return ""
	}
	rest := body[i:]
	j := strings.Index(rest, "</a>")
	if j < 0 {
		return ""
	}
	seg := rest[:j]
	k := strings.Index(seg, `<span class="badge">`)
	if k < 0 {
		return ""
	}
	seg = seg[k+len(`<span class="badge">`):]
	e := strings.Index(seg, "</span>")
	if e < 0 {
		return ""
	}
	return seg[:e]
}

// TestInboxNavBadge 校验 `/` 的 inbox 项按未读数显示角标，清零后消失。
func TestInboxNavBadge(t *testing.T) {
	srv := inboxServer(t)
	_, _, body := get(t, srv, "/", nil)
	if got := badgeOf(body, "/inbox"); got != "" {
		t.Fatalf("没有未读时不该有角标，得到 %q", got)
	}
	sendMsg(t, srv, Message{Body: "一条通知"})
	sendMsg(t, srv, Message{Body: "另一条", Kind: KindAction})
	_, _, body = get(t, srv, "/", nil)
	if got := badgeOf(body, "/inbox"); got != "2" {
		t.Fatalf("两条未读时角标 = %q，想要 2", got)
	}
	// 角标用的是 t-22 的 .badge 基类，不是另起一套。
	if !strings.Contains(body, `<a href="/inbox">inbox<span class="badge">2</span></a>`) {
		t.Fatalf("inbox 项 HTML 形状不对: %q", badgeOf(body, "/inbox"))
	}
	// 导航下方那个孤立的未读圆点已经删掉。
	if strings.Contains(body, `class="dot"`) {
		t.Fatal("页面上还留着 class=\"dot\" 的孤立圆点")
	}
}

// TestInboxNavBadgeCapped 校验未读数超过 99 时显示 99+。
func TestInboxNavBadgeCapped(t *testing.T) {
	srv := inboxServer(t)
	for i := 0; i < 100; i++ {
		sendMsg(t, srv, Message{Body: "第 " + strconv.Itoa(i) + " 条"})
	}
	_, _, body := get(t, srv, "/", nil)
	// html/template 会把 + 写成实体，浏览器里看到的仍是 99+。
	if got := badgeOf(body, "/inbox"); got != "99&#43;" {
		t.Fatalf("100 条未读时角标 = %q，想要 99&#43;（渲染成 99+）", got)
	}
}

// TestBadgeText 校验数字到角标文本的换算。
func TestBadgeText(t *testing.T) {
	cases := map[int]string{0: "", -1: "", 1: "1", 99: "99", 100: "99+", 12345: "99+"}
	for in, want := range cases {
		if got := badgeText(in); got != want {
			t.Fatalf("badgeText(%d) = %q，想要 %q", in, got, want)
		}
	}
}

// TestMessagesAPI 校验 /v1/messages 的信封形状、unread 过滤与 total 口径。
func TestMessagesAPI(t *testing.T) {
	srv := inboxServer(t)
	id1 := sendMsg(t, srv, Message{Body: "未读通知"})
	sendMsg(t, srv, Message{Body: "未读待办", Kind: KindAction})
	if err := (&MessageStore{DB: srv.DB, Author: SenderHuman, Now: srv.Now}).Read(id1); err != nil {
		t.Fatal(err)
	}

	code, env := messagesEnvelopeOf(t, srv, "/v1/messages?unread=1")
	if code != http.StatusOK {
		t.Fatalf("GET /v1/messages?unread=1 = %d", code)
	}
	if env.Total != 1 || len(env.Messages) != 1 {
		t.Fatalf("unread=1 的 total=%d len=%d，想要 1/1", env.Total, len(env.Messages))
	}
	if env.Messages[0].Body != "未读待办" {
		t.Fatalf("拿到的不是未读那条: %q", env.Messages[0].Body)
	}

	code, env = messagesEnvelopeOf(t, srv, "/v1/messages")
	if code != http.StatusOK || env.Total != 2 || len(env.Messages) != 2 {
		t.Fatalf("不带过滤时 total=%d len=%d code=%d，想要 2/2/200", env.Total, len(env.Messages), code)
	}

	// total 是满足条件的全量，不随 limit 缩水。
	code, env = messagesEnvelopeOf(t, srv, "/v1/messages?limit=1")
	if code != http.StatusOK || env.Total != 2 || len(env.Messages) != 1 {
		t.Fatalf("limit=1 时 total=%d len=%d，想要 2/1", env.Total, len(env.Messages))
	}

	// 非法参数要 400。
	for _, target := range []string{"/v1/messages?unread=maybe", "/v1/messages?kind=nope"} {
		if code, _, _ := get(t, srv, target, nil); code != http.StatusBadRequest {
			t.Fatalf("%s = %d，想要 400", target, code)
		}
	}
}

// TestMessagesAPIMatchesDB 校验接口条数与直接查库一致。
func TestMessagesAPIMatchesDB(t *testing.T) {
	srv := inboxServer(t)
	for i := 0; i < 5; i++ {
		sendMsg(t, srv, Message{Body: "消息 " + strconv.Itoa(i)})
	}
	var inDB int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM messages WHERE read_at IS NULL`).Scan(&inDB); err != nil {
		t.Fatal(err)
	}
	_, env := messagesEnvelopeOf(t, srv, "/v1/messages?unread=1")
	if env.Total != inDB {
		t.Fatalf("接口 total=%d，库内未读=%d", env.Total, inDB)
	}
}

// TestCountUnread 校验 CountUnread 与 Count 的筛选口径一致。
func TestCountUnread(t *testing.T) {
	srv := inboxServer(t)
	st := &MessageStore{DB: srv.DB, Author: "agent:pi@ob", Now: srv.Now}
	if n := st.CountUnread(); n != 0 {
		t.Fatalf("空库未读 = %d", n)
	}
	m, err := st.Send(Message{Body: "x", Kind: KindAction})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Send(Message{Body: "y"}); err != nil {
		t.Fatal(err)
	}
	if n := st.CountUnread(); n != 2 {
		t.Fatalf("未读 = %d，想要 2", n)
	}
	if n := st.Count(MessageFilter{Kind: KindAction}); n != 1 {
		t.Fatalf("action 条数 = %d，想要 1", n)
	}
	if err := st.Read(m.ID); err != nil {
		t.Fatal(err)
	}
	if n := st.CountUnread(); n != 1 {
		t.Fatalf("标记已读后未读 = %d，想要 1", n)
	}
}

// messagesEnvelopeOf 请求 /v1/messages 并把响应解成信封。
func messagesEnvelopeOf(t *testing.T, srv *Server, target string) (int, messagesEnvelope) {
	t.Helper()
	code, _, body := get(t, srv, target, nil)
	var env messagesEnvelope
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("%s 的响应不是 JSON 信封: %q", target, body)
	}
	return code, env
}
