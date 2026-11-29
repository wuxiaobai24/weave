package weave

import (
	"fmt"
	"strings"
	"testing"
)

// evOf 造一条事件，方便测分组与分页。
func evOf(seq int, ts, role, kind, text, tool string) Event {
	return Event{Seq: seq, TS: ts, Role: role, Kind: kind, Text: text, Tool: tool}
}

// TestBuildTranscriptGroupsTools 校验相邻工具事件合成一块、同名工具去重、
// 行数合计正确，且同分钟的时间戳只在第一块上出现。
func TestBuildTranscriptGroupsTools(t *testing.T) {
	evs := []Event{
		evOf(0, "2026-01-01T10:00:00.000Z", "user", "message", "读一下配置", ""),
		evOf(1, "2026-01-01T10:00:05.000Z", "assistant", "message", "好的", ""),
		evOf(2, "2026-01-01T10:00:06.000Z", "tool", "tool_result", "a\nb", "bash"),
		evOf(3, "2026-01-01T10:00:07.000Z", "tool", "tool_result", "c", "bash"),
		evOf(4, "2026-01-01T10:00:08.000Z", "tool", "tool_result", "d\ne\nf", "read"),
		evOf(5, "2026-01-01T10:01:00.000Z", "assistant", "message", "再试一次", ""),
	}
	got := buildTranscript(evs)
	if len(got) != 4 {
		t.Fatalf("块数 = %d，期望 4（user / assistant / 工具组 / assistant）", len(got))
	}
	g := got[2]
	if !g.Group || g.N != 3 || len(g.Items) != 3 {
		t.Fatalf("工具组 = %+v", g)
	}
	if g.Names != "bash/read" {
		t.Fatalf("去重后的工具名 = %q", g.Names)
	}
	if g.Lines != 6 {
		t.Fatalf("工具组行数 = %d，期望 6", g.Lines)
	}
	if g.Items[0].Head != "a" || g.Items[2].Lines != 3 {
		t.Fatalf("工具行 = %+v", g.Items)
	}
	// 10:00 那分钟只写在第一块上，10:01 才切一次。
	if got[0].T == "" || got[1].T != "" || g.T != "" || got[3].T == "" {
		t.Fatalf("时间戳去重不对: %q %q %q %q", got[0].T, got[1].T, g.T, got[3].T)
	}
	// 工具名多于 3 个时只列前 3 个。
	g = buildTranscript([]Event{
		evOf(0, "", "tool", "tool_result", "x", "a"),
		evOf(1, "", "tool", "tool_result", "x", "b"),
		evOf(2, "", "tool", "tool_result", "x", "c"),
		evOf(3, "", "tool", "tool_result", "x", "d"),
	})[0]
	if g.Names != "a/b/c" || g.N != 4 {
		t.Fatalf("工具名上限不对: %q n=%d", g.Names, g.N)
	}
}

// TestMessageSegsFoldsLongBodies 校验超长正文与长代码段默认收起，短正文不折叠。
func TestMessageSegsFoldsLongBodies(t *testing.T) {
	short := messageSegs("一句话。")
	if len(short) != 1 || short[0].Fold || short[0].Code {
		t.Fatalf("短正文 = %+v", short)
	}
	long := messageSegs(strings.Repeat("很长的一行正文，", 200))
	if len(long) != 2 || long[0].Fold || !long[1].Fold {
		t.Fatalf("超长正文 = %+v", long)
	}
	if n := blkLines(long[0].Text); n > longBodyLines {
		t.Fatalf("先显示的部分有 %d 行，超过 %d", n, longBodyLines)
	}
	// 围栏代码段超过 codeFoldLines 行就折叠，展开后那一层同样是切好的段。
	code := "说明：\n```\n" + strings.Repeat("echo hi\n", codeFoldLines+2) + "```\n"
	segs := messageSegs(code)
	if !hasCodeFold(segs) {
		t.Fatalf("长代码段没有折叠: %+v", segs)
	}
}

// hasCodeFold 递归检查段里有没有「展开 N 行代码」这一层。
func hasCodeFold(segs []textSeg) bool {
	for _, s := range segs {
		if s.Code && s.Fold && strings.Contains(s.Label, "行代码") {
			return true
		}
		if hasCodeFold(s.Sub) {
			return true
		}
	}
	return false
}

// TestSessionLead 校验标题与首条消息相同时不另起摘要。
func TestSessionLead(t *testing.T) {
	if got := sessionLead("读 a/brief.md", "读 a/brief.md"); got != "" {
		t.Fatalf("标题与首条消息相同时不该有摘要: %q", got)
	}
	if got := sessionLead("挂个标题", " 首条   消息 "); got != "首条 消息" {
		t.Fatalf("摘要 = %q", got)
	}
}

// TestListTitle 校验列表标题复用票号改写，改写不动时截到 60 字。
func TestListTitle(t *testing.T) {
	cases := []struct{ in, want string }{
		{"读 /home/wxb24/tickets/t-15/brief.md，按里面的目标和纪律执行。", "票 t-15"},
		{"读 ~/specs/web_ui.v2/brief.md", "任务 web_ui.v2"},
		{"普通标题", "普通标题"},
	}
	for _, c := range cases {
		if got := listTitle(c.in); got != c.want {
			t.Fatalf("listTitle(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
	long := strings.Repeat("长", listTitleRunes+30)
	if n := len([]rune(listTitle(long))); n > listTitleRunes+1 {
		t.Fatalf("列表标题 %d 字，超过上限", n)
	}
	// 详情页 h1 复用同一套票号规则。
	if got := sessionHead(Session{Title: "读 /home/wxb24/tickets/t-15/brief.md", Harness: "pi"}); got != "票 t-15 · pi 会话" {
		t.Fatalf("sessionHead = %q", got)
	}
}

// seedLongSession 铺一个 200 条事件、标题为派活首句的会话，返回它的 id。
func seedLongSession(t *testing.T, srv *Server, n int) int64 {
	t.Helper()
	res, err := srv.DB.Exec(`INSERT INTO sessions(sid, machine, harness, title, cwd, model,
		started_at, ended_at, n_msg, src_path) VALUES('seed-1','testbox','pi',
		'读 /home/wxb24/tickets/t-15/brief.md，按里面的目标和纪律执行','/proj','magpie/pi/gpt-x',
		'2026-01-01T00:00:00.000000Z','2026-01-01T01:00:00.000000Z',?,
		'/tmp/does-not-exist.jsonl')`, n)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		ts := fmt.Sprintf("2026-01-01T00:%02d:%02d.000000Z", i/60, i%60)
		var role, kind, text, tool string
		switch i % 3 {
		case 0:
			role, kind, text = "user", "message", fmt.Sprintf("第 %d 条消息", i)
		case 1:
			role, kind, text = "assistant", "message", fmt.Sprintf("回答 %d", i)
		default:
			role, kind, text, tool = "tool", "tool_result", fmt.Sprintf("输出 %d", i), "bash"
		}
		if _, err := srv.DB.Exec(`INSERT INTO events(sid, seq, ts, role, kind, text, tool, line)
			VALUES(?,?,?,?,?,?,?,?)`, id, i, ts, role, kind, text, tool, i+1); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// TestSessionPagination 校验默认只渲染最后 webSessionPerPage 条、?before= 往前翻，
// 两次请求的事件数不同且首尾相接。
func TestSessionPagination(t *testing.T) {
	srv, _, _ := webServer(t)
	id := seedLongSession(t, srv, 200)
	path := fmt.Sprintf("/s/%d", id)

	_, _, body := get(t, srv, path, nil)
	// 块数不多于事件数，默认窗口正好是最后 80 条。
	if n := strings.Count(body, `class="tl-item `) + strings.Count(body, `class="tl-tools"`); n > webSessionPerPage {
		t.Fatalf("默认页渲染了 %d 块，超过 %d", n, webSessionPerPage)
	}
	if !strings.Contains(body, "显示 #120–#199 · 共 200 条") {
		t.Fatalf("默认页窗口 = %q", between(body, `class="sspan">`, "</p>"))
	}
	// 默认页拿到的是最后 80 条：seq 199 在，seq 0 不在。
	if !strings.Contains(body, `id="e199"`) && !strings.Contains(body, "#199") {
		t.Fatal("默认页没有最后一条")
	}
	if strings.Contains(body, `id="e0"`) {
		t.Fatal("默认页不该从第 0 条开始")
	}
	if !strings.Contains(body, "加载更早的 ") || !strings.Contains(body, "共 200 条") {
		t.Fatal("缺少翻页入口或总数提示")
	}
	// 第一页的 before 应该是 200-80=120。
	if !strings.Contains(body, "before=120") {
		t.Fatalf("默认页的 before 不是 120: %s", between(body, `class="tl-older"`, "</p>"))
	}

	_, _, older := get(t, srv, path+"?before=120&limit=80", nil)
	if !strings.Contains(older, "#119") || strings.Contains(older, "#199") {
		t.Fatal("?before=120 没有落在 40..119 这一段")
	}
	if !strings.Contains(older, "显示 #40–#119 · 共 200 条") {
		t.Fatalf("窗口提示 = %q", between(older, `class="sspan">`, "</p>"))
	}
	// 最早一页不再给「更早」，页脚给「最新」跳回。
	first := sessionLink(id, 80, webSessionPerPage)
	_, _, oldest := get(t, srv, first, nil)
	if strings.Contains(oldest, "加载更早的 ") || strings.Contains(oldest, `rel="prev"`) {
		t.Fatal("最早一页仍有更早的链接")
	}
	if !strings.Contains(oldest, "显示 #0–#79") {
		t.Fatalf("最早一页窗口 = %q", between(oldest, `class="sspan">`, "</p>"))
	}
	if !strings.Contains(oldest, fmt.Sprintf(`href="/s/%d"`, id)) {
		t.Fatal("最早一页没有回最新的链接")
	}
	// 越界的 before 退回最后一页，非法值 400。
	if _, _, body := get(t, srv, path+"?before=99999", nil); !strings.Contains(body, "#199") {
		t.Fatal("越界 before 没有退回最后一页")
	}
	if code, _, _ := get(t, srv, path+"?before=-1", nil); code != 400 {
		t.Fatalf("非法 before = %d", code)
	}
	// 原始文件：路径存在与否分别给 200 与 404。
	if code, _, _ := get(t, srv, path+"/raw", nil); code != 404 {
		t.Fatalf("不存在的原始文件 = %d", code)
	}
}

// TestSessionDetailHeader 校验页头压成一行元信息、无重复摘要。
func TestSessionDetailHeader(t *testing.T) {
	srv, _, _ := webServer(t)
	id := seedLongSession(t, srv, 6)
	_, _, body := get(t, srv, fmt.Sprintf("/s/%d", id), nil)
	for _, want := range []string{"票 t-15 · pi 会话", `class="smeta"`, "testbox", "gpt-x", "/proj"} {
		if !strings.Contains(body, want) {
			t.Fatalf("页头缺 %q", want)
		}
	}
	if strings.Contains(body, "摘要</h2>") || strings.Contains(body, "<dl") {
		t.Fatal("页头仍有摘要块或 dt/dd 竖排块")
	}
	// 标题与首条消息不同（首条是「第 0 条消息」）时才给一行摘要。
	if !strings.Contains(body, `class="slead"`) {
		t.Fatal("标题与首条消息不同时应显示摘要")
	}
}
