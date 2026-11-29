package weave

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestCardTitle 校验派活首句缩成票号、宽松形态缩成任务名，其余按字符截断。
func TestCardTitle(t *testing.T) {
	cases := []struct{ in, want string }{
		{"读 /home/wxb24/tickets/t-09/brief.md，按里面的目标和纪律执行。先在 .audit/trail.tsv 记第一行，然后开始。", "票 t-09"},
		{"读 /home/wxb24/tickets/t-01/brief.md 按里面的目标", "票 t-01"},
		{"读   tickets/t-12/brief.md", "票 t-12"},
		{"读 /home/wxb24/work/widget/brief.md，改布局", "任务 widget"},
		{"读 ~/specs/web_ui.v2/brief.md", "任务 web_ui.v2"},
		{"读 /home/wxb24/tickets/t-09/brief.md.bak，别缩", "读 /home/wxb24/tickets/t-09/brief.md.bak，别缩"},
		{"查看当前改动", "查看当前改动"},
		{"", ""},
		// 72 个字符以内原样保留，超出补省略号，且按 rune 不按 byte 计数。
		{strings.Repeat("长", cardTitleRunes), strings.Repeat("长", cardTitleRunes)},
		{strings.Repeat("长", cardTitleRunes+5), strings.Repeat("长", cardTitleRunes) + "…"},
	}
	for _, c := range cases {
		if got := cardTitle(c.in); got != c.want {
			t.Fatalf("cardTitle(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// TestCardBody 校验正文按字符裁到上限，交给 CSS 做两行 clamp。
func TestCardBody(t *testing.T) {
	long := strings.Repeat("行", cardBodyRunes+30)
	got := cardBody(long)
	if n := len([]rune(got)); n != cardBodyRunes {
		t.Fatalf("cardBody 裁出 %d 个字符，期望 %d", n, cardBodyRunes)
	}
	if got := cardBody("  短正文  "); got != "短正文" {
		t.Fatalf("cardBody 未裁空白 = %q", got)
	}
}

// TestDurOf 校验时长格式与进行中语义。
func TestDurOf(t *testing.T) {
	const base = "2026-01-01T00:00:00.000000Z"
	cases := []struct{ started, ended, want string }{
		{base, "2026-01-01T00:12:32.000000Z", "12m32s"},
		{base, "2026-01-01T01:04:00.000000Z", "1h04m"},
		{base, "2026-01-01T00:00:05.000000Z", "0m05s"},
		{base, "", "进行中"},
		{base, "2025-12-31T00:00:00.000000Z", ""},
		{"", "2026-01-01T00:00:05.000000Z", ""},
	}
	for _, c := range cases {
		if got := durOf(c.started, c.ended); got != c.want {
			t.Fatalf("durOf(%q,%q) = %q，期望 %q", c.started, c.ended, got, c.want)
		}
	}
}

// TestModelShort 校验模型名取最后一段并去掉 provider 后缀。
func TestModelShort(t *testing.T) {
	cases := map[string]string{
		"magpie/codex/deepseek/deepseek-v4.1-flash": "deepseek-v4.1-flash",
		"qwen/qwen3.6-plus:free":                    "qwen3.6-plus",
		"gpt-5.4":                                   "gpt-5.4",
		"":                                          "",
	}
	for in, want := range cases {
		if got := modelShort(in); got != want {
			t.Fatalf("modelShort(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// TestBarClass 校验 harness 配色映射，未知 harness 退回 dim。
func TestBarClass(t *testing.T) {
	cases := map[string]string{"pi": " hb-pi", "omp": " hb-omp", "codex": " hb-codex",
		"claude": " hb-claude", "hermes": " hb-hermes", "PI": " hb-pi", "nope": " hb-other", "": " hb-other"}
	for in, want := range cases {
		if got := barClass(in); got != want {
			t.Fatalf("barClass(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// TestParseDays 校验 ?days= 的缺省、全部与非法值。
func TestParseDays(t *testing.T) {
	for in, want := range map[string]int{"": webDefaultDays, "1": 1, "3": 3, "7": 7, "0": 0} {
		if got, err := parseDays(in); err != nil || got != want {
			t.Fatalf("parseDays(%q) = %d %v，期望 %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"-1", "abc", "3651"} {
		if _, err := parseDays(bad); err == nil {
			t.Fatalf("parseDays(%q) 应当报错", bad)
		}
	}
}

// TestWindowRange 校验窗口按本地零点切分，边界是 UTC 字符串。
func TestWindowRange(t *testing.T) {
	now := time.Date(2026, 1, 8, 15, 30, 0, 0, time.Local)
	from, to := windowRange(now, 3)
	wantFrom, _ := dayRange(time.Date(2026, 1, 6, 0, 0, 0, 0, time.Local))
	_, wantTo := dayRange(time.Date(2026, 1, 8, 0, 0, 0, 0, time.Local))
	if from != wantFrom || to != wantTo {
		t.Fatalf("windowRange(3) = %q %q，期望 %q %q", from, to, wantFrom, wantTo)
	}
	if f, t2 := windowRange(now, 0); f != "" || t2 != "9999" {
		t.Fatalf("windowRange(0) = %q %q", f, t2)
	}
}

// TestQueryWebStats 校验四个数字与 SQL 直查一致。
func TestQueryWebStats(t *testing.T) {
	srv, id, _ := webServer(t)
	now := srv.now()
	st, err := queryWebStats(context.Background(), srv.DB, now)
	if err != nil {
		t.Fatal(err)
	}
	today, _ := dayRange(now)
	var wantSess, wantEv int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE started_at>=?`, today).Scan(&wantSess); err != nil {
		t.Fatal(err)
	}
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM events WHERE ts>=?`, today).Scan(&wantEv); err != nil {
		t.Fatal(err)
	}
	if st.TodaySessions != wantSess || st.TodayEvents != wantEv || st.TodayEvents == 0 {
		t.Fatalf("今日会话/事件 = %d/%d，期望 %d/%d", st.TodaySessions, st.TodayEvents, wantSess, wantEv)
	}
	if st.ActiveHarness != 1 || len(st.Harnesses) != 1 || st.Harnesses[0] != "pi" {
		t.Fatalf("活跃 harness = %d %v，期望 1 [pi]", st.ActiveHarness, st.Harnesses)
	}
	if _, err := srv.DB.Exec(`INSERT INTO pages(path,hash,title,status) VALUES('a.md','h','A','draft')`); err != nil {
		t.Fatal(err)
	}
	if st, err = queryWebStats(context.Background(), srv.DB, now); err != nil {
		t.Fatal(err)
	}
	if st.WikiPages != 1 || st.WikiDrafts != 1 {
		t.Fatalf("wiki = %d/%d，期望 1/1", st.WikiPages, st.WikiDrafts)
	}
	// 会话挪到窗口之外后活跃 harness 归零。
	if _, err := srv.DB.Exec(`UPDATE sessions SET started_at='2000-01-01T00:00:00.000000Z',
		ended_at='2000-01-01T00:00:01.000000Z'`); err != nil {
		t.Fatal(err)
	}
	if st, err = queryWebStats(context.Background(), srv.DB, now); err != nil {
		t.Fatal(err)
	}
	if st.ActiveHarness != 0 || len(st.Harnesses) != 0 {
		t.Fatalf("窗口外的会话仍算活跃: %d %v", st.ActiveHarness, st.Harnesses)
	}
	_ = id
}

// TestQueryWebCounts 校验各档位计数与窗口一致，且「全部」不小于任一档。
func TestQueryWebCounts(t *testing.T) {
	srv, _, _ := webServer(t)
	now := srv.now()
	counts, err := queryWebCounts(context.Background(), srv.DB, now, webWindows)
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != len(webWindows)+1 {
		t.Fatalf("counts 长度 = %d", len(counts))
	}
	for i, d := range webWindows {
		from, to := windowRange(now, d)
		var want int
		if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM sessions s
			WHERE COALESCE(s.ended_at,s.started_at)>=? AND COALESCE(s.ended_at,s.started_at)<?`,
			from, to).Scan(&want); err != nil {
			t.Fatal(err)
		}
		if counts[i+1] != want {
			t.Fatalf("days=%d 计数 %d，SQL 直查 %d", d, counts[i+1], want)
		}
		if counts[i+1] > counts[0] {
			t.Fatalf("days=%d 计数 %d 超过全部 %d", d, counts[i+1], counts[0])
		}
	}
}

// TestWebStatsAndGridInHTML 校验首页确实渲染了统计条与两列 grid 容器。
func TestWebStatsAndGridInHTML(t *testing.T) {
	srv, _, _ := webServer(t)
	_, _, body := get(t, srv, "/", nil)
	for _, want := range []string{`class="statbar"`, "今日会话", "今日事件", "活跃 harness",
		"今日 00:00 起", `class="grid2"`, `class="sidebar"`, `class="shell"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("首页缺 %q", want)
		}
	}
	// 统计条的数字必须与库内直查一致。
	var ss int
	if err := srv.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE started_at>=?`,
		mustDayRange(t, srv.now())).Scan(&ss); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `<div class="sv">`+strconv.Itoa(ss)+`</div>`) {
		t.Fatalf("统计条的今日会话不是 %d", ss)
	}
}

// mustDayRange 取今日 [from, to) 的 from，供测试比对。
func mustDayRange(t *testing.T, now time.Time) string {
	t.Helper()
	from, _ := dayRange(now)
	return from
}

// TestShellLayout 校验外框把导航放进 .sidebar、窄屏保留顶部 pill，
// 两列 grid 与统计条都靠同一个 media query 打开，不依赖 JS。
func TestShellLayout(t *testing.T) {
	srv, _, _ := webServer(t)
	_, _, body := get(t, srv, "/", nil)
	side := between(body, `<nav class="sidebar"`, `</nav>`)
	if side == "" {
		t.Fatal("页面没有 .sidebar 左栏")
	}
	for _, want := range []string{`href="/"`, `href="/sessions"`, `href="/reviews"`,
		`href="/wiki"`, `href="/inbox"`, "weave " + Version} {
		if !strings.Contains(side, want) {
			t.Fatalf(".sidebar 缺 %q", want)
		}
	}
	// 窄屏的顶部导航仍在，宽屏由 media query 换成左栏。
	if top := between(body, `<header class="top">`, `</header>`); !strings.Contains(top, "<nav>") {
		t.Fatal("窄屏顶部导航没有渲染")
	}
	if !strings.Contains(webCSS, "@media (min-width:1080px)") ||
		!strings.Contains(webCSS, "grid-template-columns:208px minmax(0,1fr)") ||
		!strings.Contains(webCSS, "grid-template-columns:repeat(2,minmax(0,1fr))") ||
		!strings.Contains(webCSS, ".top{display:none}") {
		t.Fatal("缺少 1080px 断点的左栏与两列规则")
	}
	if strings.Contains(webCSS, "innerWidth") || strings.Contains(webCSS, "matchMedia") {
		t.Fatal("布局里混进了 JS 探测")
	}
}

// between 取出 start 之后到 end 之前的一段；找不到返回空串。
func between(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return ""
	}
	rest := s[i+len(start):]
	j := strings.Index(rest, end)
	if j < 0 {
		return ""
	}
	return rest[:j]
}

// TestCardRendering 校验时间线卡片带 harness 左沿色类、时长、模型短名与两行正文。
func TestCardRendering(t *testing.T) {
	srv, id, _ := webServer(t)
	if _, err := srv.DB.Exec(`UPDATE sessions SET harness='omp',
		model='magpie/codex/deepseek/deepseek-v4.1-flash',
		title='读 /home/wxb24/tickets/t-42/brief.md，按里面的目标执行' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	_, _, body := get(t, srv, "/?days=0", nil)
	for _, want := range []string{`class="sess card hb-omp"`, "票 t-42", "deepseek-v4.1-flash",
		`class="cbody"`, "打开 →"} {
		if !strings.Contains(body, want) {
			t.Fatalf("时间线卡片缺 %q", want)
		}
	}
	// 没有结束时间时显示「进行中」。
	if _, err := srv.DB.Exec(`UPDATE sessions SET ended_at=NULL WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	_, _, body = get(t, srv, "/?days=0", nil)
	if !strings.Contains(body, "进行中") {
		t.Fatal("未结束的会话没有显示进行中")
	}
}
