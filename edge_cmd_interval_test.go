package weave

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// cmdTicker 写一个只数轮次的假 list-cmd：每跑一次就把计数器文件加一，
// 返回的会话列表为空，因此每轮都是「0 个会话、0 新增」。
func cmdTicker(t *testing.T, dir string) (string, string) {
	t.Helper()
	counter := filepath.Join(dir, "rounds.txt")
	script := cmdWrite(t, dir, "tick.sh",
		"#!/bin/sh\n"+
			"echo . >> "+counter+"\n"+
			"printf '%s\\n' '{\"ok\":true,\"data\":{\"sessions\":[]}}'\n")
	return "sh " + script, counter
}

// cmdRoundCount 读计数器，得到已经跑过的轮数。
func cmdRoundCount(t *testing.T, counter string) int {
	t.Helper()
	b, err := os.ReadFile(counter)
	if err != nil {
		t.Fatalf("计数器文件缺失: %v", err)
	}
	return strings.Count(string(b), "\n")
}

// TestEdgeCmdIntervalHonored 校验 Interval=100ms 时常驻模式 1 秒内至少跑 5 轮。
func TestEdgeCmdIntervalHonored(t *testing.T) {
	list, counter := cmdTicker(t, t.TempDir())
	// 会话列表为空，整轮不会请求 hub，可以直接指向一个不存在的地址。
	e := &EdgeCmd{
		Hub: "ws://127.0.0.1:1", Machine: "m1", Harness: "fake", Home: t.TempDir(),
		ListCmd: list, FetchCmd: "true", Interval: 100 * time.Millisecond,
		Log: slog.New(slog.DiscardHandler), Out: &strings.Builder{},
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.Run(ctx); err != nil {
		t.Fatalf("常驻循环返回错误: %v", err)
	}
	if n := cmdRoundCount(t, counter); n < 5 {
		t.Fatalf("1 秒内只跑了 %d 轮，期望至少 5 轮", n)
	}
}

// TestEdgeCmdDefaultIntervalConstant 校验 cmd 源缺省间隔是 60s，不被 fs 源的 2s 覆盖。
func TestEdgeCmdDefaultIntervalConstant(t *testing.T) {
	if CmdScanInterval != 60*time.Second {
		t.Fatalf("CmdScanInterval = %v，期望 60s", CmdScanInterval)
	}
	e := &EdgeCmd{
		Hub: "ws://127.0.0.1:1", Machine: "m1", Harness: "fake", Home: t.TempDir(),
		ListCmd: "true", FetchCmd: "true",
		Log: slog.New(slog.DiscardHandler), Out: &strings.Builder{},
	}
	if err := e.init(); err != nil {
		t.Fatalf("init 失败: %v", err)
	}
	if e.Interval != CmdScanInterval {
		t.Fatalf("cmd 源缺省 Interval = %v，期望 %v", e.Interval, CmdScanInterval)
	}
	if CmdScanInterval == edgeScanInterval {
		t.Fatal("cmd 源与 fs 源的缺省间隔不该相同")
	}
	// fs 源不传 --interval 时仍然是 2s，行为没变。
	fs := &Edge{Hub: "ws://127.0.0.1:1", Machine: "m1", Home: t.TempDir(),
		Log: slog.New(slog.DiscardHandler)}
	if err := fs.init(); err != nil {
		t.Fatalf("fs init 失败: %v", err)
	}
	if fs.Interval != edgeScanInterval {
		t.Fatalf("fs 源缺省 Interval = %v，期望 %v", fs.Interval, edgeScanInterval)
	}
}

// TestEdgeCmdQuietRoundsAreThrottled 校验无新增时不刷屏：假命令固定返回 0 新增，
// 跑 3 轮后汇总行不超过 1 行。
func TestEdgeCmdQuietRoundsAreThrottled(t *testing.T) {
	srv := cmdTestHub(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	dir := t.TempDir()
	list := cmdFakeList(t, dir, cmdStdSessions())
	fetch := cmdFakeFetch(t, dir, cmdStdMsgs())
	home := t.TempDir()
	// 位点预置到最新，让每一轮都是 0 新增。
	if err := os.MkdirAll(filepath.Join(home, cmdStateDirRel), 0o755); err != nil {
		t.Fatal(err)
	}
	seed := `{"s-a":{"msg_total":2,"event_seq":4},"s-b":{"msg_total":1,"event_seq":1}}`
	if err := os.WriteFile(filepath.Join(home, cmdStateDirRel, "cmd-fake.json"), []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	e := cmdNewEdge(t, home, ts.URL, list, cmdFetchCmd(fetch))
	e.Out = &out

	for i := 0; i < 3; i++ {
		if _, err := e.RunOnce(context.Background()); err != nil {
			t.Fatalf("第 %d 轮失败: %v", i+1, err)
		}
	}
	if n := strings.Count(out.String(), "\n"); n > 1 {
		t.Fatalf("跑 3 轮 0 新增后日志 %d 行，期望 ≤ 1 行:\n%s", n, out.String())
	}
	if n := len(cmdEventRows(t, srv)); n != 0 {
		t.Fatalf("位点已是最新，不该再有事件，实际 %d 条", n)
	}
}

// TestEdgeCmdQuietHeartbeat 校验连续无新增到第 20 轮时打一次心跳，第 21 轮不再打。
func TestEdgeCmdQuietHeartbeat(t *testing.T) {
	dir := t.TempDir()
	list := cmdFakeList(t, dir, nil)
	var out strings.Builder
	e := cmdNewEdge(t, t.TempDir(), "ws://127.0.0.1:1", list, "true")
	e.Out = &out

	for i := 0; i < 20; i++ {
		if _, err := e.RunOnce(context.Background()); err != nil {
			t.Fatalf("第 %d 轮失败: %v", i+1, err)
		}
	}
	want := "cmd 源：0 个会话，新增 0 事件（已连续 20 轮无变化）\n"
	if got := out.String(); got != want {
		t.Fatalf("前 20 轮日志 = %q，期望 %q", got, want)
	}
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatalf("第 21 轮失败: %v", err)
	}
	if got := out.String(); got != want {
		t.Fatalf("第 21 轮不该打日志，实际 %q", got)
	}
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatalf("第 22 轮失败: %v", err)
	}
	if got := strings.Count(out.String(), "\n"); got != 1 {
		t.Fatalf("第 22 轮仍不该打日志，日志共 %d 行:\n%s", got, out.String())
	}
}

// TestEdgeCmdQuietResetOnNewEvents 校验心跳计数在有新增时归零，不是按总轮数打。
func TestEdgeCmdQuietResetOnNewEvents(t *testing.T) {
	srv := cmdTestHub(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	dir := t.TempDir()
	list := cmdWrite(t, dir, "list.json",
		`{"ok":true,"data":{"sessions":[{"session_id":"s-q","title":"静默","started_at":"2026-11-29 10:00","last_active":"2026-11-29 11:00","message_count":0}]}}`)
	// 假 CLI 每次现读 msgs.jsonl，按 {offset}/{limit} 切页；文件为空时返回空页。
	msgs := filepath.Join(dir, "msgs.jsonl")
	script := cmdWrite(t, dir, "fetch.sh", "#!/bin/sh\n"+
		"awk -v off=\"$2\" -v lim=\"$3\" '\n"+
		"  NR>off && NR<=off+lim { buf = buf (cnt++ ? \",\" : \"\") $0 }\n"+
		"  END { printf \"{\\\"ok\\\":true,\\\"data\\\":{\\\"total\\\":%d,\\\"messages\\\":[%s]}}\\n\", NR, buf }\n"+
		"' "+msgs+"\n")
	var out strings.Builder
	e := cmdNewEdge(t, t.TempDir(), ts.URL, "cat "+list,
		"sh "+script+" {sid} {offset} {limit}")
	e.Out = &out

	// 先安静跑 19 轮，再塞一条新消息：第 20 轮应当打「有新增」而不是心跳。
	for i := 0; i < 19; i++ {
		if _, err := e.RunOnce(context.Background()); err != nil {
			t.Fatalf("第 %d 轮失败: %v", i+1, err)
		}
	}
	if err := os.WriteFile(msgs, []byte(cmdMsg("user", "2026-11-29 10:00", "补一条", "")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatalf("有新增的一轮失败: %v", err)
	}
	if got := out.String(); !strings.HasSuffix(got, "cmd 源：1 个会话，新增 1 事件\n") {
		t.Fatalf("有新增时的汇总 = %q，期望末行「cmd 源：1 个会话，新增 1 事件」", got)
	}
	if e.quietRounds != 0 {
		t.Fatalf("有新增后 quietRounds = %d，期望归零", e.quietRounds)
	}
}

// TestEdgeCmdQuietRoundsSurviveRounds 校验 quietRounds 在 Run 的多轮之间累计，
// 而不是每轮重置，否则心跳永远不会打。
func TestEdgeCmdQuietRoundsSurviveRounds(t *testing.T) {
	dir := t.TempDir()
	list, _ := cmdTicker(t, dir)
	var out strings.Builder
	e := cmdNewEdge(t, t.TempDir(), "ws://127.0.0.1:1", list, "true")
	e.Out = &out
	e.Interval = 10 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if err := e.Run(ctx); err != nil {
		t.Fatalf("常驻循环返回错误: %v", err)
	}
	body := out.String()
	if !strings.Contains(body, "（已连续 20 轮无变化）") {
		t.Fatalf("常驻 %v 没有打出心跳:\n%s", 400*time.Millisecond, body)
	}
	if n := strings.Count(body, "\n"); n > 4 {
		t.Fatalf("日志 %d 行，节流没生效:\n%s", n, body)
	}
}

// TestEdgeCmdSavesStateAcrossRounds 校验空转轮次不影响位点文件的形状。
func TestEdgeCmdSavesStateAcrossRounds(t *testing.T) {
	srv := cmdTestHub(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	dir := t.TempDir()
	list := cmdFakeList(t, dir, cmdStdSessions())
	fetch := cmdFakeFetch(t, dir, cmdStdMsgs())
	home := t.TempDir()
	e := cmdNewEdge(t, home, ts.URL, list, cmdFetchCmd(fetch))
	e.Out = &strings.Builder{}
	for i := 0; i < 3; i++ {
		if _, err := e.RunOnce(context.Background()); err != nil {
			t.Fatalf("第 %d 轮失败: %v", i+1, err)
		}
	}
	b, err := os.ReadFile(filepath.Join(home, cmdStateDirRel, "cmd-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]cmdSessionState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatalf("状态文件不是 JSON: %v", err)
	}
	if st["s-a"] != (cmdSessionState{MsgTotal: 2, EventSeq: 4}) {
		t.Fatalf("s-a 位点 = %+v，期望 {2 4}", st["s-a"])
	}
	if got := strconv.Itoa(len(cmdEventRows(t, srv))); got != "5" {
		t.Fatalf("空转轮次后事件数 = %s，期望 5", got)
	}
}
