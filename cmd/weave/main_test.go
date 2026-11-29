package main

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/wuxiaobai24/weave"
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

// TestArtifactPutSessionLastDefault 校验产物默认就按 --session last 推断，
// 库里有本机本 harness 会话时自动挂上，--session none 则不挂。
func TestArtifactPutSessionLastDefault(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WEAVE_DATA", dir)
	t.Setenv("WEAVE_DB", "")
	db, err := weave.Open(weave.DbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	res, err := db.Exec(`INSERT INTO sessions(machine,harness,native_id,sid,title,started_at,ended_at,n_msg)
		VALUES(?,?,?,?,?,?,?,0)`, weave.MachineID(), "pi", "n1", "m:pi:n1", "最近会话",
		"2031-01-01T00:00:00.000000Z", "2031-01-01T01:00:00.000000Z")
	if err != nil {
		t.Fatal(err)
	}
	want, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	src := filepath.Join(t.TempDir(), "auto.html")
	if err := os.WriteFile(src, []byte("<p>auto</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runCmdOutput(t, func() error { return artifactPut([]string{src, "--json"}) })
	var got struct {
		ID  int64 `json:"id"`
		SID int64 `json:"sid"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("输出不是 JSON: %q %v", out, err)
	}
	if got.SID != want {
		t.Fatalf("默认 --session last 的 sid = %d，期望 %d", got.SID, want)
	}

	src2 := filepath.Join(t.TempDir(), "none.html")
	if err := os.WriteFile(src2, []byte("<p>none</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	got = struct {
		ID  int64 `json:"id"`
		SID int64 `json:"sid"`
	}{}
	out = runCmdOutput(t, func() error {
		return artifactPut([]string{src2, "--session", "none", "--json"})
	})
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("输出不是 JSON: %q %v", out, err)
	}
	if got.SID != 0 {
		t.Fatalf("--session none 的 sid = %d，期望 0", got.SID)
	}
}

// TestArtifactPutSessionLastFromEnv 校验 $WEAVE_SESSION_ID 覆盖最近会话的推断。
func TestArtifactPutSessionLastFromEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WEAVE_DATA", dir)
	t.Setenv("WEAVE_DB", "")
	db, err := weave.Open(weave.DbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	res, err := db.Exec(`INSERT INTO sessions(machine,harness,native_id,sid,title,started_at,ended_at,n_msg)
		VALUES(?,?,?,?,?,?,?,0)`, weave.MachineID(), "pi", "n1", "m:pi:n1", "别的会话",
		"2020-01-01T00:00:00.000000Z", "2020-01-01T01:00:00.000000Z")
	if err != nil {
		t.Fatal(err)
	}
	other, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	t.Setenv("WEAVE_SESSION_ID", "1134")

	src := filepath.Join(t.TempDir(), "env.html")
	if err := os.WriteFile(src, []byte("<p>env</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runCmdOutput(t, func() error { return artifactPut([]string{src, "--json"}) })
	var got struct {
		SID int64 `json:"sid"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("输出不是 JSON: %q %v", out, err)
	}
	if got.SID != 1134 {
		t.Fatalf("$WEAVE_SESSION_ID 的 sid = %d，期望 1134（库里那条是 %d）", got.SID, other)
	}
}

// TestServeLoadsUsersTable 校验 serve 启动时读 users.tsv；
// 文件缺失时生成模板并退回单 token 模式。
func TestServeLoadsUsersTable(t *testing.T) {
	dir := t.TempDir()
	users := []weave.User{{Token: "tok-hank-9f2a", Author: "hank"}}
	if err := os.WriteFile(filepath.Join(dir, weave.UsersFileName),
		[]byte(users[0].Token+"\t"+users[0].Author+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := weave.LoadUsers(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Author != "hank" {
		t.Fatalf("读表 = %+v", got)
	}

	// 缺文件时启动流程先补模板，再走单 token 回退。
	empty := t.TempDir()
	t.Setenv("WEAVE_TOKEN", "legacy")
	p, created, err := weave.EnsureUsersTemplate(empty)
	if err != nil || !created {
		t.Fatalf("补模板 = %v %v", created, err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("模板没写出来: %v", err)
	}
	if list, err := weave.LoadUsers(empty); err != nil || len(list) != 0 {
		t.Fatalf("模板应当解析出空表（退回单 token）: %+v %v", list, err)
	}
}
