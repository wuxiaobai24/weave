package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wuxiaobai24/weave"
)

// gateFixture 在临时目录里开一个库，返回 GateStore 与它的数据目录。
// 时间与 sleep 全部由测试注入，wait 的循环不必真睡。
func gateFixture(t *testing.T) (*weave.GateStore, string, func()) {
	t.Helper()
	dir := t.TempDir()
	db, err := weave.Open(filepath.Join(dir, "weave.db"))
	if err != nil {
		t.Fatal(err)
	}
	st := &weave.GateStore{DB: db, Author: "agent:box",
		Now: func() time.Time { return time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC) }}
	return st, dir, func() { db.Close() }
}

const gateCliBody = "# 执行计划\n\n先改退避，再降上限。\n"

// TestGateWaitDecision 校验 wait 循环：pending 会继续等，离开 pending 就返回，退出码只认批准。
func TestGateWaitDecision(t *testing.T) {
	st, _, closer := gateFixture(t)
	defer closer()
	g, err := st.Open(weave.Gate{Title: "执行计划", Body: gateCliBody})
	if err != nil {
		t.Fatal(err)
	}
	// 第一次探查还是 pending。
	res, err := gateWaitPollOnce(st, g.ID, func() time.Time { return time.Date(2026, 3, 1, 10, 0, 5, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	if !res.Waiting || res.Decision != nil {
		t.Fatalf("pending 探查 = %+v", res)
	}
	// 人批准之后，下一次探查交出完整决定。
	if _, err := st.Decide(g.ID, weave.GateApproved, "human", "按这个来"); err != nil {
		t.Fatal(err)
	}
	res, err = gateWaitPollOnce(st, g.ID, func() time.Time { return time.Date(2026, 3, 1, 10, 1, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Waiting || res.Decision == nil {
		t.Fatalf("已决探查 = %+v", res)
	}
	d := res.Decision
	if d.Decision != weave.GateApproved || d.Note != "按这个来" || len(d.Comments) != 0 {
		t.Fatalf("决定 = %+v", d)
	}
	if d.Gate.Comments != nil {
		t.Fatal("批注应当只出现在 comments 字段里")
	}
	if code := gateWaitExit(d); code != gateExitApproved {
		t.Fatalf("批准退出码 = %d", code)
	}
	// 没批准的三态都是 1。
	for _, status := range []string{weave.GateAnnotated, weave.GateDismissed, weave.GateExpired} {
		if code := gateWaitExit(&gateDecision{Decision: status}); code != gateExitNotOK {
			t.Fatalf("%s 退出码 = %d", status, code)
		}
	}
}

// TestGateWaitLoop 校验循环：没决就一直轮询，到点由外部决定让它返回。
func TestGateWaitLoop(t *testing.T) {
	st, _, closer := gateFixture(t)
	defer closer()
	g, err := st.Open(weave.Gate{Title: "执行计划", Body: gateCliBody})
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	polls := 0
	sleep := func(d time.Duration) {
		polls++
		clock = clock.Add(d)
		// 第三次轮询时人做了决定。
		if polls == 3 {
			if _, err := st.Decide(g.ID, weave.GateAnnotated, "human", "补一下来源"); err != nil {
				t.Fatal(err)
			}
		}
	}
	d, err := gateWaitLoop(st, g.ID, now, time.Second, time.Minute, sleep)
	if err != nil {
		t.Fatal(err)
	}
	if polls != 3 || d.Decision != weave.GateAnnotated {
		t.Fatalf("polls=%d decision=%+v", polls, d)
	}
	if code := gateWaitExit(d); code != gateExitNotOK {
		t.Fatalf("没批准的退出码 = %d", code)
	}
}

// TestGateWaitLoopTimeout 校验超时退 2，并且超时不是人的决定。
func TestGateWaitLoopTimeout(t *testing.T) {
	st, _, closer := gateFixture(t)
	defer closer()
	g, err := st.Open(weave.Gate{Title: "执行计划", Body: gateCliBody})
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	_, err = gateWaitLoop(st, g.ID, func() time.Time { return clock },
		time.Second, 3*time.Second, func(d time.Duration) { clock = clock.Add(d) })
	if err == nil {
		t.Fatal("超时应当报错")
	}
	if code := exitWith(gateExitFailed, err); !strings.Contains(err.Error(), "超过 3s") {
		t.Fatalf("超时文案 = %v", err)
	} else if code.(*exitCodeError).Code != gateExitFailed {
		t.Fatalf("超时退出码 = %d", code.(*exitCodeError).Code)
	}
}

// TestGateWaitExpiresOnTTL 校验 ttl 到点时轮询自己把闸门转成 expired，不依赖 Web 有人操作。
func TestGateWaitExpiresOnTTL(t *testing.T) {
	st, _, closer := gateFixture(t)
	defer closer()
	g, err := st.Open(weave.Gate{Title: "执行计划", Body: gateCliBody, TTLSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	res, err := gateWaitPollOnce(st, g.ID, func() time.Time { return time.Date(2026, 3, 1, 10, 1, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Waiting || res.Decision.Decision != weave.GateExpired {
		t.Fatalf("过期探查 = %+v", res)
	}
	if code := gateWaitExit(res.Decision); code != gateExitNotOK {
		t.Fatalf("过期退出码 = %d", code)
	}
}

// TestGateWaitUnknownID 校验 id 不存在时按闸门自身失败退 2。
func TestGateWaitUnknownID(t *testing.T) {
	st, _, closer := gateFixture(t)
	defer closer()
	if _, err := gateWaitPollOnce(st, 9999, time.Now); !errors.Is(err, weave.ErrGateNotFound) {
		t.Fatalf("不存在的 id err = %v", err)
	}
}

// TestGateResultFile 校验结果文件：目标必须不存在、父目录必须存在、内容与 JSON 输出一致。
func TestGateResultFile(t *testing.T) {
	dir := t.TempDir()
	d := &gateDecision{Decision: weave.GateApproved,
		Gate:     weave.Gate{ID: 7, Title: "执行计划", Hash: weave.GateHashOf(gateCliBody)},
		Comments: []weave.WikiComment{}, Note: "按这个来"}
	path := filepath.Join(dir, "result.json")
	if err := writeGateResult(path, d); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["decision"] != weave.GateApproved || got["note"] != "按这个来" {
		t.Fatalf("结果内容 = %s", b)
	}
	if _, ok := got["comments"].([]any); !ok {
		t.Fatalf("comments 应当是数组: %s", b)
	}
	// 目标已存在就拒绝，绝不覆盖上一轮的结论。
	if err := writeGateResult(path, d); err == nil {
		t.Fatal("目标已存在时应当拒绝")
	}
	// 父目录不存在时报错，不静默建目录。
	missing := filepath.Join(dir, "nope", "result.json")
	if err := writeGateResult(missing, d); err == nil {
		t.Fatal("父目录不存在时应当报错")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("失败时留下了文件: %v", err)
	}
}

// TestGateOpenAndCommentCLI 端到端跑一遍 open / comment / decide，命令行与库两侧对得上。
func TestGateOpenAndCommentCLI(t *testing.T) {
	_, dir, closer := gateFixture(t)
	defer closer()
	src := filepath.Join(dir, "plan.md")
	if err := os.WriteFile(src, []byte(gateCliBody), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runCmdOutput(t, func() error {
		return gateOpen([]string{src, "--title", "执行计划", "--ttl", "30m", "--data", dir, "--json"})
	})
	var opened weave.Gate
	if err := json.Unmarshal([]byte(out), &opened); err != nil {
		t.Fatalf("open 输出不是 JSON: %q", out)
	}
	if opened.ID == 0 || opened.Status != weave.GatePending || opened.TTLSeconds != 1800 {
		t.Fatalf("open 结果 = %+v", opened)
	}
	if opened.Hash != weave.GateHashOf(gateCliBody) {
		t.Fatalf("hash = %q", opened.Hash)
	}
	// 按段落前缀加批注，锚点由正文算出。
	out = runCmdOutput(t, func() error {
		return gateComment([]string{strconvOf(opened.ID), "--quote", "先改退避", "--body", "这段没写回滚",
			"--data", dir})
	})
	if !strings.Contains(out, "anchor:") {
		t.Fatalf("comment 输出 = %q", out)
	}
	// 再决定一次，随后 wait 应当立刻拿到批准。
	runCmdOutput(t, func() error {
		return gateDecide([]string{strconvOf(opened.ID), "--approve", "--note", "按这个来", "--data", dir})
	})
	out = runCmdOutput(t, func() error {
		return gateShow([]string{strconvOf(opened.ID), "--json", "--data", dir})
	})
	var shown weave.Gate
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatal(err)
	}
	if shown.Status != weave.GateApproved || len(shown.Comments) != 1 {
		t.Fatalf("show 结果 = %+v", shown)
	}
	if shown.Comments[0].Path != weave.GateCommentPath(opened.ID) {
		t.Fatalf("批注 path = %q", shown.Comments[0].Path)
	}
	// 已决之后不再收批注。
	if err := gateComment([]string{strconvOf(opened.ID), "--quote", "先改退避", "--body", "迟到的意见",
		"--data", dir}); err == nil {
		t.Fatal("已决后仍能加批注")
	}
}

// TestGateTTLSeconds 校验 --ttl 的两种写法与非法输入。
func TestGateTTLSeconds(t *testing.T) {
	for _, one := range []struct {
		in   string
		want int64
	}{{"", 0}, {"30m", 1800}, {"2h", 7200}, {"0", 0}, {"600", 600}} {
		got, err := gateTTLSeconds(one.in)
		if err != nil || got != one.want {
			t.Fatalf("ttl %q = %d %v", one.in, got, err)
		}
	}
	for _, bad := range []string{"abc", "-5m", "-1"} {
		if _, err := gateTTLSeconds(bad); err == nil {
			t.Fatalf("ttl %q 应当被拒", bad)
		}
	}
}

// TestGateWaitExitCodes 校验 wait 子命令自己的退出码：没批准退 1 且不往 stderr 吐东西。
func TestGateWaitExitCodes(t *testing.T) {
	_, dir, closer := gateFixture(t)
	defer closer()
	st, closer2, err := openGates(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer closer2()
	g, err := st.Open(weave.Gate{Title: "执行计划", Body: gateCliBody})
	if err != nil {
		t.Fatal(err)
	}
	id := strconvOf(g.ID)
	args := []string{id, "--data", dir}
	if _, err := st.Decide(g.ID, weave.GateApproved, "human", ""); err != nil {
		t.Fatal(err)
	}
	if err := captureRun(func() error { return gateWaitCmd(args) }); err != nil {
		t.Fatalf("批准后 wait = %v", err)
	}
	// 换成没批准的两态：退出码 1，且不产生 stderr 文本。
	other, err := st.Open(weave.Gate{Title: "第二份", Body: gateCliBody + "\n补一句。\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Decide(other.ID, weave.GateAnnotated, "human", "补来源"); err != nil {
		t.Fatal(err)
	}
	err = captureRun(func() error {
		return gateWaitCmd([]string{strconvOf(other.ID), "--data", dir, "--json"})
	})
	var ec *exitCodeError
	if !errors.As(err, &ec) || ec.Code != gateExitNotOK {
		t.Fatalf("没批准 wait = %v", err)
	}
	if err.Error() != "" {
		t.Fatalf("退 1 不该带错误文本: %q", err.Error())
	}
}

// captureRun 跑一个写 stdout 的命令并吞掉输出，只把错误交回来。
func captureRun(fn func() error) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	old := os.Stdout
	os.Stdout = w
	runErr := fn()
	os.Stdout = old
	w.Close()
	r.Close()
	return runErr
}

// strconvOf 把 int64 转成字符串参数。
func strconvOf(v int64) string {
	return strconv.FormatInt(v, 10)
}
