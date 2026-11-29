package main

import (
	"strings"
	"testing"

	"github.com/wuxiaobai24/weave"
)

// TestSearchInModes 校验 --in 的取值校验与 stringIn 的匹配规则。
func TestSearchInModes(t *testing.T) {
	for _, ok := range searchInModes {
		if !stringIn(ok, searchInModes) {
			t.Fatalf("%q 应该是合法取值", ok)
		}
	}
	for _, bad := range []string{"", "session", "wikis", "ALL"} {
		if stringIn(bad, searchInModes) {
			t.Fatalf("%q 不该被接受", bad)
		}
	}
	if err := cmdSearch([]string{"x", "--in", "nope"}); err == nil {
		t.Fatal("非法 --in 应报错")
	}
}

// TestSearchSessionsEmptyUnchanged 校验 --in sessions 在空库上仍打印改动前那一行。
func TestSearchSessionsEmptyUnchanged(t *testing.T) {
	dir := t.TempDir()
	out := runCmdOutput(t, func() error {
		return cmdSearch([]string{"超时", "--in", "sessions", "--data", dir})
	})
	if strings.TrimSpace(out) != "no hits" {
		t.Fatalf("空库 --in sessions 输出 = %q，想要 no hits", out)
	}
}

// TestPrintSessionHitsFormat 钉住会话命中的两行格式：一行元信息、四格缩进的摘要。
func TestPrintSessionHitsFormat(t *testing.T) {
	out := runCmdOutput(t, func() error {
		printSessionHits([]weave.Hit{{SID: 42, Seq: 7, TS: "2026-11-29T09:00:00.000000Z",
			Machine: "ob", Harness: "pi", Role: "assistant", Kind: "message",
			Text: "上游超时导致 502"}}, "超时", sessionSnippetWidth)
		return nil
	})
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("应打印两行，得到 %d 行: %q", len(lines), out)
	}
	if !strings.HasPrefix(lines[0], "[1] id=42:7  machine=ob harness=pi  ") ||
		!strings.HasSuffix(lines[0], "assistant/message") {
		t.Fatalf("首行格式不对: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "    ") || !strings.Contains(lines[1], "超时") {
		t.Fatalf("摘要行格式不对: %q", lines[1])
	}
}
