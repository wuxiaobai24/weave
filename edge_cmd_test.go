package weave

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// cmdMsg 是一行消息 JSON，被假 CLI 按 offset/limit 切出来。
func cmdMsg(role, ts, text string, extra string) string {
	return fmt.Sprintf(`{"role":%q,"created_at":%q,"text":%q%s}`, role, ts, text, extra)
}

// cmdWrite 写一个临时文件，返回绝对路径。
func cmdWrite(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// cmdFakeList 写一个会话列表的 JSON 文件，返回读取它的命令。
func cmdFakeList(t *testing.T, dir string, sessions []cmdSession) string {
	t.Helper()
	var sb strings.Builder
	sb.WriteString(`{"ok":true,"data":{"sessions":[`)
	for i, s := range sessions {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"session_id":%q,"title":%q,"started_at":%q,"last_active":%q,"message_count":%d}`,
			s.SessionID, s.Title, s.StartedAt, s.LastActive, s.MessageCount)
	}
	sb.WriteString(`]}}`)
	return "cat " + cmdWrite(t, dir, "list.json", sb.String())
}

// cmdFakeFetch 写一个真的按 {offset}/{limit} 分页的假 CLI：
// 每个会话一个 JSONL 文件，脚本用 awk 切 [offset, offset+limit) 这一段。
// 返回脚本路径；调用时在末尾接 " {sid} {offset} {limit}"。
func cmdFakeFetch(t *testing.T, dir string, msgs map[string][]string) string {
	t.Helper()
	for sid, lines := range msgs {
		cmdWrite(t, dir, "msgs-"+sid+".jsonl", strings.Join(lines, "\n")+"\n")
	}
	script := "#!/bin/sh\n" +
		"F=\"$WEDIR/msgs-$1.jsonl\"\n" +
		"if [ ! -f \"$F\" ]; then\n" +
		"  echo \"没有这个会话: $1\" >&2\n" +
		"  exit 4\n" +
		"fi\n" +
		"awk -v off=\"$2\" -v lim=\"$3\" '\n" +
		"  NR>off && NR<=off+lim { buf = buf (cnt++ ? \",\" : \"\") $0 }\n" +
		"  END { printf \"{\\\"ok\\\":true,\\\"data\\\":{\\\"total\\\":%d,\\\"messages\\\":[%s]}}\\n\", NR, buf }\n" +
		"' \"$F\"\n"
	return cmdWrite(t, dir, "fetch.sh", script)
}

// cmdFetchCmd 组出调用假 CLI 的完整命令。
func cmdFetchCmd(script string) string {
	return "WEDIR=" + filepath.Dir(script) + " sh " + script + " {sid} {offset} {limit}"
}

// cmdTestHub 起一个带鉴权的临时 hub。
func cmdTestHub(t *testing.T) *Server {
	t.Helper()
	data := t.TempDir()
	db, err := Open(filepath.Join(data, "weave.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &Server{DB: db, Token: "tok", Data: data}
}

// cmdNewEdge 组一个指向临时 hub 的 cmd 源。
func cmdNewEdge(t *testing.T, home, hub, listCmd, fetchCmd string) *EdgeCmd {
	t.Helper()
	return &EdgeCmd{
		Hub: hub, Token: "tok", Machine: "m1", Harness: "fake", Home: home,
		ListCmd: listCmd, FetchCmd: fetchCmd,
	}
}

// cmdEvent 是库里一条事件的投影。
type cmdEvent struct {
	SID  string
	Seq  int
	TS   string
	Role string
	Kind string
	Tool string
	Text string
}

// cmdEventRows 读全部事件，按 (sid, seq) 排序。
func cmdEventRows(t *testing.T, srv *Server) []cmdEvent {
	t.Helper()
	rows, err := srv.DB.Query(`SELECT s.sid, e.seq, COALESCE(e.ts,''), e.role, e.kind,
		COALESCE(e.tool,''), COALESCE(e.text,'') FROM events e JOIN sessions s ON s.id=e.sid
		ORDER BY s.sid, e.seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []cmdEvent
	for rows.Next() {
		var e cmdEvent
		if err := rows.Scan(&e.SID, &e.Seq, &e.TS, &e.Role, &e.Kind, &e.Tool, &e.Text); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// cmdStdSessions 是两段会话的列表：s-a 两条消息，s-b 一条。
func cmdStdSessions() []cmdSession {
	return []cmdSession{
		{SessionID: "s-a", Title: "Agent 文档 Wiki 工具", StartedAt: "2026-11-28 18:48",
			LastActive: "2026-11-29 19:17", MessageCount: 2},
		{SessionID: "s-b", Title: "短会话", StartedAt: "2026-11-29 09:00",
			LastActive: "2026-11-29 09:05", MessageCount: 1},
	}
}

// cmdStdMsgs 是两段会话各自的消息，第一条带一次工具调用与一次工具结果。
func cmdStdMsgs() map[string][]string {
	return map[string][]string{
		"s-a": {
			cmdMsg("user", "2026-11-28 18:48", "看看目录", ""),
			cmdMsg("assistant", "2026-11-28 18:49", "已经列好了",
				`,"tool_calls":[{"name":"shell_execute","input":{"command":"ls"}}]`+
					`,"tool_results":[{"success":true,"output":"a.txt\nb.txt"}]`),
		},
		"s-b": {cmdMsg("user", "2026-11-29 09:00", "早上好", "")},
	}
}

// TestEdgeCmdOnceFirstRunPushesAll 校验首次运行推送全部事件、生成状态文件，
// 且一条消息按 message + tool_call + tool_result 展开成多个事件。
func TestEdgeCmdOnceFirstRunPushesAll(t *testing.T) {
	srv := cmdTestHub(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	dir := t.TempDir()
	list := cmdFakeList(t, dir, cmdStdSessions())
	fetch := cmdFakeFetch(t, dir, cmdStdMsgs())
	home := t.TempDir()
	var out strings.Builder
	e := cmdNewEdge(t, home, ts.URL, list, cmdFetchCmd(fetch))
	e.Out = &out

	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatalf("首轮失败: %v", err)
	}
	if got, want := out.String(), "cmd 源：2 个会话，新增 5 事件\n"; got != want {
		t.Fatalf("汇总行 = %q，期望 %q", got, want)
	}
	rows := cmdEventRows(t, srv)
	if len(rows) != 5 {
		t.Fatalf("事件数 = %d，期望 5: %v", len(rows), rows)
	}
	kinds := []string{rows[1].Kind, rows[2].Kind, rows[3].Kind}
	if got := strings.Join(kinds, ","); got != "message,tool_call,tool_result" {
		t.Fatalf("第二条消息的展开 = %s，期望 message,tool_call,tool_result", got)
	}
	if rows[2].Tool != "shell_execute" || rows[2].Text != `{"command":"ls"}` {
		t.Fatalf("tool_call 内容不对: %+v", rows[2])
	}
	if rows[3].Role != "tool" || !strings.Contains(rows[3].Text, "a.txt") {
		t.Fatalf("tool_result 内容不对: %+v", rows[3])
	}
	// created_at 是 +08:00 本地时间，入库要转成 UTC。
	if rows[0].TS != "2026-11-28T10:48:00.000000Z" {
		t.Fatalf("ts = %q，期望 2026-11-28T10:48:00.000000Z", rows[0].TS)
	}
	stPath := filepath.Join(home, cmdStateDirRel, "cmd-fake.json")
	b, err := os.ReadFile(stPath)
	if err != nil {
		t.Fatalf("状态文件未生成: %v", err)
	}
	var st map[string]cmdSessionState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatalf("状态文件不是 JSON: %v", err)
	}
	if st["s-a"] != (cmdSessionState{MsgTotal: 2, EventSeq: 4}) {
		t.Fatalf("s-a 位点 = %+v，期望 {2 4}", st["s-a"])
	}
	if st["s-b"] != (cmdSessionState{MsgTotal: 1, EventSeq: 1}) {
		t.Fatalf("s-b 位点 = %+v，期望 {1 1}", st["s-b"])
	}
}

// TestEdgeCmdOnceSecondRunNoNew 校验第二次运行不重复推送。
func TestEdgeCmdOnceSecondRunNoNew(t *testing.T) {
	srv := cmdTestHub(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	dir := t.TempDir()
	list := cmdFakeList(t, dir, cmdStdSessions())
	fetch := cmdFakeFetch(t, dir, cmdStdMsgs())
	home := t.TempDir()
	first := cmdNewEdge(t, home, ts.URL, list, cmdFetchCmd(fetch))
	if _, err := first.RunOnce(context.Background()); err != nil {
		t.Fatalf("首轮失败: %v", err)
	}
	before := len(cmdEventRows(t, srv))

	var out strings.Builder
	second := cmdNewEdge(t, home, ts.URL, list, cmdFetchCmd(fetch))
	second.Out = &out
	if _, err := second.RunOnce(context.Background()); err != nil {
		t.Fatalf("第二轮失败: %v", err)
	}
	if got, want := out.String(), "cmd 源：2 个会话，新增 0 事件\n"; got != want {
		t.Fatalf("第二轮汇总 = %q，期望 %q", got, want)
	}
	if after := len(cmdEventRows(t, srv)); after != before {
		t.Fatalf("事件数从 %d 变成 %d", before, after)
	}
}

// TestEdgeCmdSkipsFailingFetch 校验单个会话 fetch 非 0 退出时跳过，其他会话照常。
func TestEdgeCmdSkipsFailingFetch(t *testing.T) {
	srv := cmdTestHub(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	dir := t.TempDir()
	list := cmdFakeList(t, dir, cmdStdSessions())
	fetch := cmdFakeFetch(t, dir, map[string][]string{
		// 只给 s-a 写消息文件，s-b 落到「没有这个会话」分支并 exit 4。
		"s-a": cmdStdMsgs()["s-a"],
	})
	var out strings.Builder
	e := cmdNewEdge(t, t.TempDir(), ts.URL, list, cmdFetchCmd(fetch))
	e.Out = &out

	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatalf("单会话失败不该中断整轮: %v", err)
	}
	rows := cmdEventRows(t, srv)
	for _, r := range rows {
		if r.SID == "s-b" {
			t.Fatalf("失败的会话不该有事件: %+v", r)
		}
	}
	if len(rows) != 4 {
		t.Fatalf("s-a 的事件数 = %d，期望 4", len(rows))
	}
	if got, want := out.String(), "cmd 源：2 个会话，新增 4 事件\n"; got != want {
		t.Fatalf("汇总 = %q，期望 %q", got, want)
	}
}

// TestEdgeCmdListBadJSON 校验 list 阶段非法 JSON 时返回错误并指明阶段。
func TestEdgeCmdListBadJSON(t *testing.T) {
	ts := httptest.NewServer(cmdTestHub(t).Handler())
	defer ts.Close()
	dir := t.TempDir()
	bad := cmdWrite(t, dir, "bad.json", "not json at all")
	e := cmdNewEdge(t, t.TempDir(), ts.URL, "cat "+bad, "cat "+bad)
	_, err := e.RunOnce(context.Background())
	if err == nil {
		t.Fatal("非法 JSON 应当报错")
	}
	if !strings.Contains(err.Error(), "list 阶段") {
		t.Fatalf("错误未指明阶段: %v", err)
	}
}

// TestEdgeCmdCorruptState 校验状态文件损坏时从零开始且不 panic。
func TestEdgeCmdCorruptState(t *testing.T) {
	srv := cmdTestHub(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	dir := t.TempDir()
	list := cmdFakeList(t, dir, cmdStdSessions())
	fetch := cmdFakeFetch(t, dir, cmdStdMsgs())
	home := t.TempDir()
	stDir := filepath.Join(home, cmdStateDirRel)
	if err := os.MkdirAll(stDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stDir, "cmd-fake.json"), []byte("{{{"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	e := cmdNewEdge(t, home, ts.URL, list, cmdFetchCmd(fetch))
	e.Out = &out
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatalf("损坏状态不该让整轮失败: %v", err)
	}
	if got, want := out.String(), "cmd 源：2 个会话，新增 5 事件\n"; got != want {
		t.Fatalf("汇总 = %q，期望 %q", got, want)
	}
	if len(cmdEventRows(t, srv)) != 5 {
		t.Fatal("损坏状态后应当从零重推全部事件")
	}
	// 状态被重写之后，再跑一轮不再新增。
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatalf("第二轮失败: %v", err)
	}
	if len(cmdEventRows(t, srv)) != 5 {
		t.Fatal("第二轮不该新增事件")
	}
}

// TestEdgeCmdPlaceholders 校验 {sid} {offset} {limit} 被替换成实际值。
func TestEdgeCmdPlaceholders(t *testing.T) {
	srv := cmdTestHub(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	dir := t.TempDir()
	list := cmdFakeList(t, dir, cmdStdSessions())
	fetch := cmdFakeFetch(t, dir, cmdStdMsgs())
	argFile := filepath.Join(dir, "args.txt")
	script := cmdWrite(t, dir, "args.sh", "#!/bin/sh\n"+
		"printf '%s|%s|%s\\n' \"$1\" \"$2\" \"$3\" >> "+argFile+"\n"+
		"WEDIR="+dir+" sh "+fetch+" \"$1\" \"$2\" \"$3\"\n")
	// 让首个会话只取一条：这样 s-a 的第二页仍会被请求，能同时验证 offset 前进。
	var out strings.Builder
	e := cmdNewEdge(t, t.TempDir(), ts.URL, list,
		"sh "+script+" {sid} {offset} {limit}")
	e.Out = &out
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatalf("首轮失败: %v", err)
	}
	b, err := os.ReadFile(argFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "s-a|0|100\ns-b|0|100\n"
	if got := string(b); got != want {
		t.Fatalf("占位符替换 = %q，期望 %q", got, want)
	}
}

// TestEdgeCmdPagesAndAdvancesOffset 校验一页取满时继续取下一页，
// 且下一页的 {offset} 是本页末的消息序号。
func TestEdgeCmdPagesAndAdvancesOffset(t *testing.T) {
	srv := cmdTestHub(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	dir := t.TempDir()
	total := cmdPageLimit + 5
	lines := make([]string, 0, total)
	for i := 0; i < total; i++ {
		lines = append(lines, cmdMsg("user", "2026-11-29 10:00", "第 "+strconv.Itoa(i)+" 条", ""))
	}
	list := cmdFakeList(t, dir, []cmdSession{
		{SessionID: "s-p", Title: "长会话", StartedAt: "2026-11-29 10:00",
			LastActive: "2026-11-29 11:00", MessageCount: total},
	})
	fetch := cmdFakeFetch(t, dir, map[string][]string{"s-p": lines})
	argFile := filepath.Join(dir, "args.txt")
	script := cmdWrite(t, dir, "log.sh", "#!/bin/sh\n"+
		"printf '%s|%s|%s\\n' \"$1\" \"$2\" \"$3\" >> "+argFile+"\n"+
		"WEDIR="+dir+" sh "+fetch+" \"$1\" \"$2\" \"$3\"\n")
	var out strings.Builder
	e := cmdNewEdge(t, t.TempDir(), ts.URL, list, "sh "+script+" {sid} {offset} {limit}")
	e.Out = &out

	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatalf("首轮失败: %v", err)
	}
	if got, want := out.String(), "cmd 源：1 个会话，新增 "+strconv.Itoa(total)+" 事件\n"; got != want {
		t.Fatalf("汇总 = %q，期望 %q", got, want)
	}
	b, err := os.ReadFile(argFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "s-p|0|100\ns-p|100|100\n"
	if got := string(b); got != want {
		t.Fatalf("分页 offset 序列 = %q，期望 %q", got, want)
	}
	rows := cmdEventRows(t, srv)
	if len(rows) != total {
		t.Fatalf("事件数 = %d，期望 %d", len(rows), total)
	}
	for i, r := range rows {
		if r.Seq != i+1 {
			t.Fatalf("第 %d 条 seq = %d，期望 %d", i, r.Seq, i+1)
		}
	}
}

// TestEdgeCmdTruncatesText 校验 4000 字符截断与提示后缀。
func TestEdgeCmdTruncatesText(t *testing.T) {
	long := strings.Repeat("字", cmdTextLimit+10)
	got := cmdClampText(long)
	if want := strings.Repeat("字", cmdTextLimit) + "…（已截断，原文 4010 字符）"; got != want {
		t.Fatalf("截断结果 = %q，期望 %q", got, want)
	}
	if short := cmdClampText("短文本"); short != "短文本" {
		t.Fatalf("短文本被改动: %q", short)
	}
}

// TestEdgeCmdSkipsOversizePayload 校验单页载荷超过 7.5MB 时跳过、记日志，
// 且位点仍然前进（不会因为跳过而永远卡在同一页）。
func TestEdgeCmdSkipsOversizePayload(t *testing.T) {
	srv := cmdTestHub(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	dir := t.TempDir()
	list := cmdFakeList(t, dir, []cmdSession{
		{SessionID: "s-big", Title: "巨型会话", StartedAt: "2026-11-29 10:00",
			LastActive: "2026-11-29 11:00", MessageCount: cmdPageLimit},
	})
	// 一页 100 条消息，每条带 20 个 4000 字符的 tool_result，单页约 8MB。
	body := strings.Repeat("x", cmdTextLimit)
	var results []string
	for i := 0; i < 20; i++ {
		results = append(results, `{"success":true,"output":"`+body+`"}`)
	}
	one := `{"role":"tool","created_at":"2026-11-29 10:00","tool_results":[` +
		strings.Join(results, ",") + `]}`
	lines := make([]string, cmdPageLimit)
	for i := range lines {
		lines[i] = one
	}
	fetch := cmdFakeFetch(t, dir, map[string][]string{"s-big": lines})

	var logs strings.Builder
	var out strings.Builder
	e := cmdNewEdge(t, t.TempDir(), ts.URL, list, cmdFetchCmd(fetch))
	e.Out = &out
	e.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))

	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatalf("超大页不该让整轮失败: %v", err)
	}
	if got, want := out.String(), "cmd 源：1 个会话，新增 0 事件\n"; got != want {
		t.Fatalf("汇总 = %q，期望 %q", got, want)
	}
	if !strings.Contains(logs.String(), "载荷过大") {
		t.Fatalf("缺少跳过日志: %q", logs.String())
	}
	if n := len(cmdEventRows(t, srv)); n != 0 {
		t.Fatalf("超大页不该写库，实际 %d 条", n)
	}
	b, err := os.ReadFile(filepath.Join(e.Home, cmdStateDirRel, "cmd-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]cmdSessionState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	// 跳过之后位点仍然前进，避免同一页被无限重试。
	if st["s-big"].MsgTotal != cmdPageLimit {
		t.Fatalf("位点 = %+v，期望 msg_total 前进到 %d", st["s-big"], cmdPageLimit)
	}
}
