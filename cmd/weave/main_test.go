package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/wxb24/weave"
)

// TestParseRef 校验 <id>:<seq> 解析。
func TestParseRef(t *testing.T) {
	id, seq, err := parseRef("42:7")
	if err != nil || id != 42 || seq != 7 {
		t.Fatalf("parseRef = %d %d %v", id, seq, err)
	}
	for _, bad := range []string{"42", "x:1", "1:y", ":1"} {
		if _, _, err := parseRef(bad); err == nil {
			t.Fatalf("parseRef(%q) should fail", bad)
		}
	}
}

// TestPermute 校验位置参数与选项的相对位置不影响解析。
func TestPermute(t *testing.T) {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	limit := fs.Int("limit", 20, "")
	asJSON := fs.Bool("json", false, "")
	args := permute(fs, []string{"超时", "--limit", "3", "--json"})
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	if *limit != 3 || !*asJSON || fs.NArg() != 1 || fs.Arg(0) != "超时" {
		t.Fatalf("limit=%d json=%v args=%v", *limit, *asJSON, fs.Args())
	}
	// --limit=3 的写法同样能带走位置参数。
	fs2 := flag.NewFlagSet("search", flag.ContinueOnError)
	l2 := fs2.Int("limit", 20, "")
	if err := fs2.Parse(permute(fs2, []string{"--limit=5", "abc"})); err != nil {
		t.Fatal(err)
	}
	if *l2 != 5 || fs2.Arg(0) != "abc" {
		t.Fatalf("limit=%d args=%v", *l2, fs2.Args())
	}
}

// TestComma 校验千位分隔。
func TestComma(t *testing.T) {
	cases := map[int64]string{0: "0", 999: "999", 1000: "1,000", 59131: "59,131", -1234: "-1,234"}
	for in, want := range cases {
		if got := comma(in); got != want {
			t.Fatalf("comma(%d) = %q, want %q", in, got, want)
		}
	}
}

// TestShortDate 校验日期截断。
func TestShortDate(t *testing.T) {
	if got := shortDate("2026-11-28T15:59:09.493+00:00"); got != "2026-11-28" {
		t.Fatalf("shortDate = %q", got)
	}
	if got := shortDate(""); got != "" {
		t.Fatalf("shortDate empty = %q", got)
	}
}

// TestDataDirSharedByAll 校验 send/msg/serve 用的是同一个归一结果，
// 优先级 --data > WEAVE_DATA > $HOME/.weave。t-08 复验回归。
func TestDataDirSharedByAll(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WEAVE_DB", "")
	t.Setenv("WEAVE_DATA", "/tmp/wx9")
	if got, want := weave.DbPath(dataFlag("")), "/tmp/wx9/weave.db"; got != want {
		t.Fatalf("WEAVE_DATA 下库路径 = %q，想要 %q", got, want)
	}
	if got, want := weave.DbPath(dataFlag("/tmp/flag")), "/tmp/flag/weave.db"; got != want {
		t.Fatalf("--data 应优先，得到 %q，想要 %q", got, want)
	}
	t.Setenv("WEAVE_DATA", "")
	if got, want := weave.DbPath(dataFlag("")), filepath.Join(home, ".weave", "weave.db"); got != want {
		t.Fatalf("缺省库路径 = %q，想要 %q", got, want)
	}
}

// TestSendPrintsDBPath 校验 send 打印的「库文件:」行能自证用了哪个库。
func TestSendPrintsDBPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WEAVE_DATA", dir)
	t.Setenv("WEAVE_DB", "")
	st, used, closer, err := openMessages(dataFlag(""), "")
	if err != nil {
		t.Fatal(err)
	}
	defer closer()
	if used != filepath.Join(dir, "weave.db") {
		t.Fatalf("send 用的库 = %q，不在 WEAVE_DATA 下", used)
	}
	if _, err := st.Send(weave.Message{Body: "自证库路径"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(used); err != nil {
		t.Fatalf("库文件没落到 %q: %v", used, err)
	}
}
