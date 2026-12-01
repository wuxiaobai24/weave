package weave

import (
	"context"
	"path/filepath"
	"testing"
)

// TestShellQuote 把 shellQuote 的每一类输入钉住：空串、空格、单引号、$ 与换行。
func TestShellQuote(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "''"},
		{"/proj", "'/proj'"},
		{"/my proj/x", "'/my proj/x'"},
		{"/it's here", `'/it'\''s here'`},
		{"$HOME", "'$HOME'"},
		{"a\nb", "'a\nb'"},
		{"it's $x\ny", `'it'\''s $x` + "\n" + `y'`},
	}
	for _, c := range cases {
		if got := shellQuote(c.in); got != c.want {
			t.Fatalf("shellQuote(%q) = %q，想要 %q", c.in, got, c.want)
		}
	}
}

// TestSessionResume 覆盖命令生成的全部分支：本机可续、跨机、不支持的 harness、
// 缺 native_id、缺 machine、缺 harness，以及 cwd 为空时不带 cd。
func TestSessionResume(t *testing.T) {
	t.Setenv("WEAVE_MACHINE", "here")
	me := MachineID()
	cases := []struct {
		name string
		s    Session
		ok   bool
		cmd  string
		why  string
	}{
		{name: "pi 本机", s: Session{Machine: me, Harness: "pi", NativeID: "abc",
			Cwd: "/proj"}, ok: true, cmd: `cd '/proj' && pi --session 'abc'`},
		{name: "codex 本机", s: Session{Machine: me, Harness: "codex",
			NativeID: "01a21d23-b98e-7542-8cfc-d9567f3ce9cb", Cwd: "/proj"},
			ok: true, cmd: `cd '/proj' && codex resume '01a21d23-b98e-7542-8cfc-d9567f3ce9cb'`},
		{name: "claude 本机", s: Session{Machine: me, Harness: "claude", NativeID: "s-1",
			Cwd: "/proj"}, ok: true, cmd: `cd '/proj' && claude --resume 's-1'`},
		// cwd 为空时不拼 cd，命令本身照发。
		{name: "cwd 为空", s: Session{Machine: me, Harness: "pi", NativeID: "abc"},
			ok: true, cmd: `pi --session 'abc'`},
		// cwd 带空格与单引号时按 shell 规则转义。
		{name: "cwd 带引号", s: Session{Machine: me, Harness: "pi", NativeID: "abc",
			Cwd: "/my proj/it's"}, ok: true,
			cmd: `cd '/my proj/it'\''s' && pi --session 'abc'`},
		{name: "跨机", s: Session{Machine: "other", Harness: "pi", NativeID: "abc",
			Cwd: "/proj"}, why: "会话在另一台机器上，需要在 other 上执行"},
		{name: "hermes", s: Session{Machine: me, Harness: "hermes", NativeID: "abc",
			Cwd: "/proj"}, why: "hermes 不提供 resume 入口，只能用 weave show 取出上下文喂给新会话"},
		{name: "omp", s: Session{Machine: me, Harness: "omp", NativeID: "abc",
			Cwd: "/proj"}, why: "omp 不提供 resume 入口，只能用 weave show 取出上下文喂给新会话"},
		{name: "空 harness", s: Session{Machine: me, NativeID: "abc"},
			why: "会话没有记录 harness，无法确定用什么命令续上"},
		{name: "空 native_id", s: Session{Machine: me, Harness: "pi", Cwd: "/proj"},
			why: "会话没有记录原始 id，续不上"},
		{name: "空 machine", s: Session{Harness: "pi", NativeID: "abc", Cwd: "/proj"},
			why: "会话没有记录所在机器，不知道在哪台机器上续上"},
	}
	for _, c := range cases {
		got := c.s.Resume()
		if got.Supported != c.ok {
			t.Fatalf("%s: Supported = %v，想要 %v（reason=%q）", c.name, got.Supported, c.ok, got.Reason)
		}
		if c.ok {
			if got.Command != c.cmd || got.Reason != "" {
				t.Fatalf("%s: 命令 = %q 理由 = %q，想要 %q", c.name, got.Command, got.Reason, c.cmd)
			}
			continue
		}
		if got.Reason != c.why || got.Command != "" {
			t.Fatalf("%s: 理由 = %q 命令 = %q，想要 %q", c.name, got.Reason, got.Command, c.why)
		}
	}
}

// TestResumeByID 校验从库里取出的会话能算出命令，不存在的 id 报「不存在」。
func TestResumeByID(t *testing.T) {
	home, _ := fixture(t)
	ix, closer := newIndexer(t, home, filepath.Join(t.TempDir(), "w.db"))
	defer closer()
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := ix.DB.QueryRow(`SELECT id FROM sessions WHERE harness='pi' AND native_id='abc123'`).
		Scan(&id); err != nil {
		t.Fatal(err)
	}
	r, err := ResumeByID(context.Background(), ix.DB, id)
	if err != nil {
		t.Fatal(err)
	}
	// newIndexer 把 WEAVE_MACHINE 设成 testbox，库里的会话都记在这台机器上。
	if !r.Supported || r.Command != `cd '/proj' && pi --session 'abc123'` {
		t.Fatalf("续接 = %+v", r)
	}
	if _, err := ResumeByID(context.Background(), ix.DB, 999999); err == nil {
		t.Fatal("不存在的会话应报错")
	}
}
