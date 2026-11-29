package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// edgeTestBinary 把测试二进制本身当 weave 用：TestMain 在 helper 分支里不跑测试，
// 而是显式调用 cmdEdge，因此能直接验证 flag 解析与信号收尾。
const edgeHelperEnv = "WEAVE_EDGE_HELPER"

// TestMain 让 helper 分支不执行正常测试流程。
func TestMain(m *testing.M) {
	if os.Getenv(edgeHelperEnv) == "1" {
		edgeHelperMain()
		return
	}
	os.Exit(m.Run())
}

// edgeHelperMain 是子进程入口：去掉子命令名，把剩下的参数转给 cmdEdge；
// 出错就按 CLI 的方式打印并退出 1。
func edgeHelperMain() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "edge" {
		args = args[1:]
	}
	if err := cmdEdge(args); err != nil {
		os.Stderr.WriteString("weave: " + err.Error() + "\n")
		os.Exit(1)
	}
	os.Exit(0)
}

// edgeSelf 返回以 helper 身份运行的当前测试二进制命令。
func edgeSelf() *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), edgeHelperEnv+"=1")
	return cmd
}

// TestEdgeIntervalInvalidValueFails 校验 --interval abc 在启动时直接失败。
func TestEdgeIntervalInvalidValueFails(t *testing.T) {
	cmd := edgeSelf()
	cmd.Args = append(cmd.Args, "edge", "--source", "cmd", "--interval", "abc")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("非法 --interval 应当启动失败，实际成功:\n%s", out)
	}
	if !strings.Contains(string(out), `invalid value "abc" for flag -interval`) {
		t.Fatalf("报错文本不含 flag 解析错误:\n%s", out)
	}
}

// TestEdgeDefaultIntervalLogged 校验 cmd 源不传 --interval 时启动日志写 interval=1m0s。
func TestEdgeCmdDefaultIntervalLogged(t *testing.T) {
	dir := t.TempDir()
	list := filepath.Join(dir, "list.json")
	if err := os.WriteFile(list, []byte(`{"ok":true,"data":{"sessions":[]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := edgeSelf()
	cmd.Args = append(cmd.Args, "edge", "--source", "cmd", "--hub", "ws://127.0.0.1:1",
		"--machine", "m1", "--home", t.TempDir(), "--once", "--harness", "fake",
		"--list-cmd", "cat "+list, "--fetch-cmd", "true")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--once 跑一轮失败: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "interval=1m0s") {
		t.Fatalf("cmd 源缺省间隔不是 60s:\n%s", out)
	}
}

// TestEdgeOnceIgnoresInterval 校验 --once 时忽略 --interval：即使给 5s 也立刻跑完一轮退出。
func TestEdgeOnceIgnoresInterval(t *testing.T) {
	dir := t.TempDir()
	list := filepath.Join(dir, "list.json")
	if err := os.WriteFile(list, []byte(`{"ok":true,"data":{"sessions":[]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := edgeSelf()
	cmd.Args = append(cmd.Args, "edge", "--source", "cmd", "--hub", "ws://127.0.0.1:1",
		"--machine", "m1", "--home", t.TempDir(), "--once", "--interval", "5s",
		"--harness", "fake", "--list-cmd", "cat "+list, "--fetch-cmd", "true")
	start := time.Now()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--once 失败: %v\n%s", err, out)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("--once 跑了 %v，说明被 --interval 拖住了", took)
	}
}

// TestEdgeSIGTERMExitsZero 校验常驻模式收到 SIGTERM 后打印「收到信号，退出」并以 0 退出。
func TestEdgeSIGTERMExitsZero(t *testing.T) {
	dir := t.TempDir()
	list := filepath.Join(dir, "list.json")
	if err := os.WriteFile(list, []byte(`{"ok":true,"data":{"sessions":[]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := edgeSelf()
	cmd.Args = append(cmd.Args, "edge", "--source", "cmd", "--hub", "ws://127.0.0.1:1",
		"--machine", "m1", "--home", t.TempDir(), "--harness", "fake",
		"--list-cmd", "cat "+list, "--fetch-cmd", "true", "--interval", "50ms")
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// 等它跑过至少一轮，再发信号。
	time.Sleep(300 * time.Millisecond)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	if err != nil {
		t.Fatalf("收到 SIGTERM 后应当正常退出，实际 %v:\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "收到信号，退出") {
		t.Fatalf("缺少收尾日志:\n%s", out.String())
	}
}
