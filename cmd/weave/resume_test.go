package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/wuxiaobai24/weave"
)

// resumeDB 在临时数据目录里铺一条会话，返回它的 id 与数据目录。
func resumeDB(t *testing.T, machine, harness, nativeID, cwd string) (int64, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := weave.Open(weave.DbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	res, err := db.Exec(`INSERT INTO sessions(machine,harness,native_id,sid,title,cwd,
		started_at,ended_at,n_msg) VALUES(?,?,?,?,'续接',?,
		'2026-01-01T00:00:00.000000Z','2026-01-01T01:00:00.000000Z',1)`,
		machine, harness, nativeID, "k:"+nativeID, cwd)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id, dir
}

// TestCmdResumePrintsCommand 校验默认只打印命令，不执行。
func TestCmdResumePrintsCommand(t *testing.T) {
	id, dir := resumeDB(t, weave.MachineID(), "pi", "abc", "/proj")
	out := runCmdOutput(t, func() error {
		return cmdResume([]string{strconv.FormatInt(id, 10), "--data", dir})
	})
	want := "cd '/proj' && pi --session 'abc'\n"
	if out != want {
		t.Fatalf("输出 = %q，想要 %q", out, want)
	}
}

// TestCmdResumeUnsupported 校验跨机与不支持的 harness 直接报错退出。
func TestCmdResumeUnsupported(t *testing.T) {
	id, dir := resumeDB(t, "elsewhere", "pi", "abc", "/proj")
	err := cmdResume([]string{strconv.FormatInt(id, 10), "--data", dir})
	if err == nil || !strings.Contains(err.Error(), "需要在 elsewhere 上执行") {
		t.Fatalf("跨机应报原因，得到 %v", err)
	}
	id, dir = resumeDB(t, weave.MachineID(), "hermes", "h-1", "/proj")
	err = cmdResume([]string{strconv.FormatInt(id, 10), "--data", dir})
	if err == nil || !strings.Contains(err.Error(), "不提供 resume 入口") {
		t.Fatalf("hermes 应报原因，得到 %v", err)
	}
}

// TestCmdResumeBadArgs 校验缺参与非整数 id 的报错。
func TestCmdResumeBadArgs(t *testing.T) {
	if err := cmdResume([]string{"--data", filepath.Join(t.TempDir(), "d")}); err == nil {
		t.Fatal("缺 id 应报错")
	}
	if err := cmdResume([]string{"x", "--data", filepath.Join(t.TempDir(), "d")}); err == nil {
		t.Fatal("非整数 id 应报错")
	}
}

// TestResumeInHelp 校验 resume 已登记进 --help，且用法行以 weave 开头。
func TestResumeInHelp(t *testing.T) {
	c, ok := lookupUsage("resume")
	if !ok || !strings.HasPrefix(c.use, "weave resume <id>") || c.desc == "" {
		t.Fatalf("resume 的帮助行 = %+v %v", c, ok)
	}
}
