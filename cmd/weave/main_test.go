package main

import (
	"flag"
	"testing"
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
