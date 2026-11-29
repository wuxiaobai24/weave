package weave

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 首页统计条、时间线档位与卡片文案用到的常量。
const (
	// webDefaultDays 是时间线的默认窗口：近 3 天。
	webDefaultDays = 3
	// harnessDays 是「活跃 harness」卡片回看的天数。
	harnessDays = 3
	// harnessNamesMax 是卡片上列出的 harness 名字个数上限。
	harnessNamesMax = 4
	// cardTitleRunes 是卡片标题的长度上限。
	cardTitleRunes = 72
	// cardBodyRunes 是卡片正文的长度上限，真正的两行截断交给 CSS clamp。
	cardBodyRunes = 240
	// modelRunes 是卡片上模型名的长度上限。
	modelRunes = 32
)

// webWindows 是时间线档位的天数，0（全部）由调用方单独补上。
var webWindows = []int{1, 3, 7}

// webStats 是首页统计条的四个数字，全部由库内实时查询得来。
type webStats struct {
	TodaySessions int
	TodayEvents   int
	ActiveHarness int
	Harnesses     []string
	WikiPages     int
	WikiDrafts    int
}

// webTimelineRow 是时间线卡片的一行：比 TimelineItem 多带模型与起止时间。
type webTimelineRow struct {
	ID      int64
	TS      string
	Machine string
	Harness string
	Title   string
	NMsg    int
	Model   string
	Started string
	Ended   string
}

// localMidnight 把时间归一到本地当天零点。
func localMidnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

// windowRange 返回 days 天的窗口 [from, to)：days 为 0 表示不限。
// 窗口按本地零点切分，边界换算成库内统一的 UTC tsLayout 字符串。
func windowRange(now time.Time, days int) (string, string) {
	if days <= 0 {
		return "", "9999"
	}
	from, _ := dayRange(now.AddDate(0, 0, -(days - 1)))
	_, to := dayRange(now)
	return from, to
}

// parseDays 解析 ?days=：0 表示全部，缺省近 3 天，其余必须是 1-3650。
func parseDays(v string) (int, error) {
	if v == "" {
		return webDefaultDays, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 3650 {
		return 0, fmt.Errorf("days 必须是 0（全部）或 1-3650")
	}
	return n, nil
}

// windowLabel 是档位按钮上的名字。
func windowLabel(days int) string {
	switch days {
	case 1:
		return "今天"
	case 0:
		return "全部"
	}
	return fmt.Sprintf("近 %d 天", days)
}

// queryWebStats 查统计条的四个数字。今日取本地零点起，活跃 harness 回看 harnessDays 天。
func queryWebStats(ctx context.Context, db *sql.DB, now time.Time) (webStats, error) {
	var st webStats
	today, _ := dayRange(now)
	since, _ := windowRange(now, harnessDays)
	if err := db.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM sessions WHERE started_at >= ?),
			(SELECT COUNT(*) FROM events WHERE ts >= ?),
			(SELECT COUNT(*) FROM pages),
			(SELECT COUNT(*) FROM pages WHERE status=?)`,
		today, today, PageStatusDraft).Scan(&st.TodaySessions, &st.TodayEvents,
		&st.WikiPages, &st.WikiDrafts); err != nil {
		return st, err
	}
	rows, err := db.QueryContext(ctx, `SELECT harness, COUNT(*) FROM sessions
		WHERE COALESCE(ended_at,started_at) >= ?
		GROUP BY harness ORDER BY 2 DESC, 1`, since)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			name string
			n    int
		)
		if err := rows.Scan(&name, &n); err != nil {
			return st, err
		}
		st.ActiveHarness++
		if len(st.Harnesses) < harnessNamesMax {
			st.Harnesses = append(st.Harnesses, name)
		}
	}
	return st, rows.Err()
}

// queryWebCounts 一次聚合出全部会话数与前 len(days) 个窗口的条目数。
// 返回值第 0 项是全部，其余与 days 一一对应。
func queryWebCounts(ctx context.Context, db *sql.DB, now time.Time, days []int) ([]int, error) {
	const la = `COALESCE(s.ended_at,s.started_at)`
	var (
		sb   strings.Builder
		args []any
	)
	sb.WriteString("SELECT COUNT(*)")
	for _, d := range days {
		sb.WriteString(", COALESCE(SUM(CASE WHEN " + la + " >= ? THEN 1 ELSE 0 END),0)")
		from, _ := windowRange(now, d)
		args = append(args, from)
	}
	sb.WriteString(" FROM sessions s")
	out := make([]int, len(days)+1)
	dest := make([]any, 0, len(out))
	dest = append(dest, &out[0])
	for i := range days {
		dest = append(dest, &out[i+1])
	}
	if err := db.QueryRowContext(ctx, sb.String(), args...).Scan(dest...); err != nil {
		return nil, err
	}
	return out, nil
}

// queryWebTimeline 取 days 天窗口内按最后活动时间倒序的会话，供卡片渲染。
func queryWebTimeline(ctx context.Context, db *sql.DB, now time.Time, days, limit int) ([]webTimelineRow, error) {
	const la = `COALESCE(s.ended_at,s.started_at)`
	from, to := windowRange(now, days)
	rows, err := db.QueryContext(ctx, `SELECT s.id, `+la+`, s.machine, s.harness,
			COALESCE(s.title,''), COALESCE(s.n_msg,0), COALESCE(s.model,''),
			COALESCE(s.started_at,''), COALESCE(s.ended_at,'')
		FROM sessions s WHERE `+la+` >= ? AND `+la+` < ?
		ORDER BY `+la+` DESC, s.id DESC LIMIT ?`, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []webTimelineRow
	for rows.Next() {
		var it webTimelineRow
		if err := rows.Scan(&it.ID, &it.TS, &it.Machine, &it.Harness, &it.Title, &it.NMsg,
			&it.Model, &it.Started, &it.Ended); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ticketTitleRe 匹配派活的首句：读 <路径>/tickets/t-09/brief.md，按里面的目标…
var ticketTitleRe = regexp.MustCompile(`^读\s+(?:\S*/)?tickets/(t-\d+)/brief\.md(?:[^\w.-]|$)`)

// taskTitleRe 是宽松形态：读 <路径>/<名字>/brief.md。
var taskTitleRe = regexp.MustCompile(`^读\s+(?:\S*/)?([\w.-]+)/brief\.md(?:[^\w.-]|$)`)

// cardTitle 把会话标题改写成卡片上显示的形式：
// 派活首句缩成「票 t-09」或「任务 <名字>」，其余取前 cardTitleRunes 个字符。
func cardTitle(s string) string {
	if m := ticketTitleRe.FindStringSubmatch(s); m != nil {
		return "票 " + m[1]
	}
	if m := taskTitleRe.FindStringSubmatch(s); m != nil {
		return "任务 " + m[1]
	}
	if len([]rune(s)) <= cardTitleRunes {
		return s
	}
	return strings.TrimRight(cutRunes(s, cardTitleRunes), " \t") + "…"
}

// cardBody 是卡片正文：与标题同源，截到 cardBodyRunes 后交给 CSS 两行 clamp。
func cardBody(s string) string {
	return cutRunes(strings.TrimSpace(s), cardBodyRunes)
}

// durOf 把起止时间化成 12m32s / 1h04m；缺结束时间表示会话还在进行。
func durOf(started, ended string) string {
	if ended == "" {
		return "进行中"
	}
	a, ok := parseTSLocal(started)
	if !ok {
		return ""
	}
	b, ok := parseTSLocal(ended)
	if !ok || b.Before(a) {
		return ""
	}
	d := b.Sub(a).Round(time.Second)
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// modelShort 取模型名的最后一段：magpie/codex/deepseek-v4.1-flash → deepseek-v4.1-flash，
// 顺带去掉 qwen3.6-plus:free 这类 provider 后缀。
func modelShort(m string) string {
	m = strings.TrimSpace(m)
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	if i := strings.LastIndexByte(m, ':'); i > 0 {
		m = m[:i]
	}
	return cutRunes(m, modelRunes)
}

// barClass 按 harness 给卡片左沿一个颜色类：pi=accent、omp=h1、codex=h2、
// claude=h3、hermes=ok，其余退回 dim。
func barClass(harness string) string {
	switch strings.ToLower(harness) {
	case "pi":
		return " hb-pi"
	case "omp":
		return " hb-omp"
	case "codex":
		return " hb-codex"
	case "claude":
		return " hb-claude"
	case "hermes":
		return " hb-hermes"
	}
	return " hb-other"
}

// cardView 是时间线与会话列表共用的一份卡片数据。
type cardView struct {
	ID      int64
	T       string
	Title   string
	Body    string
	Machine string
	Model   string
	Harness string
	Bar     string
	NMsg    int
	Dur     string
}

// newCard 把一条会话化开成卡片视图；t 是卡片头部左侧显示的时间文本。
func newCard(id int64, t, title, machine, harness, model, started, ended string, nmsg int) cardView {
	return cardView{
		ID: id, T: t, Title: cardTitle(title), Body: cardBody(title),
		Machine: machine, Harness: harness, Bar: barClass(harness),
		Model: modelShort(model), NMsg: nmsg, Dur: durOf(started, ended),
	}
}

// zhWeekdays 是分组标签里的中文星期。
var zhWeekdays = [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// dayLabel 是时间线的日期分组标签：今天 / 昨天 / 01-02 周X。
func dayLabel(t, today time.Time) string {
	d := localMidnight(t)
	switch {
	case d.Equal(today):
		return "今天 · " + d.Format("01-02")
	case d.Equal(today.AddDate(0, 0, -1)):
		return "昨天 · " + d.Format("01-02")
	}
	return d.Format("01-02") + " " + zhWeekdays[int(d.Weekday())]
}
