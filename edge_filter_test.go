package weave

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProjectWhitelistPrefixBoundary 校验前缀匹配必须落在目录边界上。
func TestProjectWhitelistPrefixBoundary(t *testing.T) {
	w := ProjectWhitelist{"/code/app"}
	for cwd, want := range map[string]bool{
		"/code/app":                  true,
		"/code/app/":                 true,
		"/code/app/sub":              true,
		"/code/app/sub/deep":         true,
		"/code/application":          false,
		"/code/app-old":              false,
		"/code":                      false,
		"/elsewhere/code/app":        false,
		"/code/app/sub/../../other":  false,
		"/code/app/sub/../sub2/file": true,
	} {
		if got := w.Contains(cwd); got != want {
			t.Fatalf("Contains(%q) = %v, want %v", cwd, got, want)
		}
	}
	if !(ProjectWhitelist{}).Contains("/anything/at/all") {
		t.Fatal("空白名单不应过滤")
	}
}

// TestParseProjectPaths 校验 ~ 展开、绝对化与归一。
func TestParseProjectPaths(t *testing.T) {
	home := t.TempDir()
	got := ParseProjectPaths(home, []string{"~/code/app", " " + home + "/x/../y/ ", "rel/dir", ""})
	if len(got) != 3 {
		t.Fatalf("解析结果 = %v", got)
	}
	if got[0] != filepath.Join(home, "code/app") {
		t.Fatalf("~ 没展开: %q", got[0])
	}
	if got[1] != filepath.Join(home, "y") {
		t.Fatalf("没归一: %q", got[1])
	}
	if !filepath.IsAbs(got[2]) {
		t.Fatalf("相对路径没转绝对: %q", got[2])
	}
}

// writeSession 在临时 HOME 的某个 harness 目录下写一个带 cwd 的 pi 会话。
func writeSession(t *testing.T, home, name, cwd string) string {
	t.Helper()
	dir := filepath.Join(home, ".pi", "agent", "sessions", "--proj--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	body := `{"type":"session","id":"` + strings.TrimSuffix(name, ".jsonl") + `","cwd":"` + cwd + `"}` + "\n" +
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"会话 ` + name + `"}]}}` + "\n"
	write(t, p, body)
	return p
}

// TestEdgeWhitelistFiltersByCwd 校验白名单只放行 cwd 落在其中的会话，其余字节不出网。
func TestEdgeWhitelistFiltersByCwd(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "code", "app")
	inside := writeSession(t, home, "in.jsonl", proj)
	insideSub := writeSession(t, home, "insub.jsonl", filepath.Join(proj, "web"))
	sibling := writeSession(t, home, "out.jsonl", proj+"lication")
	other := writeSession(t, home, "other.jsonl", filepath.Join(home, "code", "other"))

	e := &Edge{Hub: "ws://127.0.0.1:1", Machine: "m1", Home: home, Log: slog.New(slog.DiscardHandler)}
	if err := e.init(); err != nil {
		t.Fatal(err)
	}
	e.SetProjects([]string{"~/code/app"})
	for p, want := range map[string]bool{inside: true, insideSub: true, sibling: false, other: false} {
		if got := e.Allow(p, "pi"); got != want {
			t.Fatalf("Allow(%s) = %v, want %v", filepath.Base(p), got, want)
		}
	}
}

// TestEdgeWhitelistEmptyAllowsAll 校验不给白名单时保持原有行为：全部上传。
func TestEdgeWhitelistEmptyAllowsAll(t *testing.T) {
	home := t.TempDir()
	p := writeSession(t, home, "s.jsonl", "/nowhere")
	e := &Edge{Hub: "ws://127.0.0.1:1", Machine: "m1", Home: home, Log: slog.New(slog.DiscardHandler)}
	if err := e.init(); err != nil {
		t.Fatal(err)
	}
	if !e.Allow(p, "pi") {
		t.Fatal("空白名单不应过滤")
	}
	// 连读都不用读：文件不存在也照样放行。
	missing := filepath.Join(home, ".pi", "agent", "sessions", "gone.jsonl")
	if !e.Allow(missing, "pi") {
		t.Fatal("空白名单下不存在的文件也应放行")
	}
}

// TestEdgeWhitelistNoCwdSkips 校验解不出 cwd 的会话默认不上传：
// 白名单是隐私边界，不确定归属就不出网。
func TestEdgeWhitelistNoCwdSkips(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent", "sessions", "--proj--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "nocwd.jsonl")
	write(t, p, `{"type":"message","message":{"role":"user","content":[{"type":"text","text":"没有 cwd"}]}}`+"\n")

	var log strings.Builder
	e := &Edge{Hub: "ws://127.0.0.1:1", Machine: "m1", Home: home,
		Log: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	if err := e.init(); err != nil {
		t.Fatal(err)
	}
	e.SetProjects([]string{filepath.Join(home, "code", "app")})
	if e.Allow(p, "pi") {
		t.Fatal("cwd 解析失败时不该放行")
	}
	if !strings.Contains(log.String(), "找不到 cwd") {
		t.Fatalf("缺少拦下日志: %q", log.String())
	}
	// 第二轮命中缓存，不再重复打日志。
	before := log.Len()
	e.Allow(p, "pi")
	if log.Len() != before {
		t.Fatalf("拦下日志刷屏了: %q", log.String()[before:])
	}
}

// TestEdgeWhitelistPersists 校验 --project 只在首次给一次就够，之后从状态文件读回。
func TestEdgeWhitelistPersists(t *testing.T) {
	home := t.TempDir()
	e := &Edge{Hub: "ws://127.0.0.1:1", Machine: "m1", Home: home}
	if err := e.init(); err != nil {
		t.Fatal(err)
	}
	e.SetProjects([]string{"~/code/app"})

	b, err := os.ReadFile(filepath.Join(home, edgeStateRel))
	if err != nil {
		t.Fatal(err)
	}
	var st edgeState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Projects) != 1 || st.Projects[0] != filepath.Join(home, "code/app") {
		t.Fatalf("状态文件里的白名单 = %v", st.Projects)
	}

	// 第二次启动不给 --project，白名单从状态文件恢复。
	e2 := &Edge{Hub: "ws://127.0.0.1:1", Machine: "m1", Home: home}
	if err := e2.init(); err != nil {
		t.Fatal(err)
	}
	if len(e2.projects) != 1 || e2.projects[0] != filepath.Join(home, "code/app") {
		t.Fatalf("重载后的白名单 = %v", e2.projects)
	}
	if !e2.Allow(writeSession(t, home, "in.jsonl", filepath.Join(home, "code", "app", "sub")), "pi") {
		t.Fatal("重载后白名单没生效")
	}
}

// TestReadCwdHeadShapes 校验各 harness 的 cwd 都能从文件头部取到。
func TestReadCwdHeadShapes(t *testing.T) {
	dir := t.TempDir()
	cases := []struct{ harness, body, want string }{
		{"pi", `{"type":"session","id":"a","cwd":"/proj/pi"}` + "\n", "/proj/pi"},
		{"omp", `{"type":"session","id":"a","cwd":"/proj/omp"}` + "\n", "/proj/omp"},
		{"claude", `{"type":"summary","summary":"t"}` + "\n" + `{"type":"user","cwd":"/proj/claude"}` + "\n", "/proj/claude"},
		{"codex", `{"type":"session_meta","payload":{"id":"a","cwd":"/proj/codex"}}` + "\n", "/proj/codex"},
		{"hermes", `{"role":"session_meta","cwd":"/proj/hermes"}` + "\n", "/proj/hermes"},
		// 子会话把 cwd 包在外层容器里，精确形状取不到时退一步用任意一行的 cwd。
		{"pi", `{"type":"search_subagent","payload":{"cwd":"/proj/nested"}}` + "\n", "/proj/nested"},
		{"pi", `{"type":"message","message":{"role":"user"}}` + "\n", ""},
	}
	for _, c := range cases {
		p := filepath.Join(dir, c.harness+"-"+strings.ReplaceAll(c.want, "/", "_")+".jsonl")
		write(t, p, c.body)
		if got := readCwdHead(p, c.harness); got != c.want {
			t.Fatalf("%s: readCwdHead = %q, want %q", c.harness, got, c.want)
		}
	}
}
