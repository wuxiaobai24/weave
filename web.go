package weave

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Web 页面用到的常量。
const (
	// tokenCookie 是登录后写入的令牌 cookie 名。
	tokenCookie = "weave_token"
	// webSessionsPerPage 是会话列表每页条数。
	webSessionsPerPage = 30
	// webSearchPerPage 是搜索页每页命中数。
	webSearchPerPage = 30
	// webSessionPerPage 是会话详情每页消息数。
	webSessionPerPage = 200
	// webTimelineLimit 是时间线单次渲染的最大条目数。
	webTimelineLimit = 300
	// foldLines 是消息正文超过多少行开始折叠。
	foldLines = 40
)

// tokenEqual 常数时间比较两个令牌。
func tokenEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// safeNext 只接受站内相对路径，避免 /login?next= 变成开放重定向。
func safeNext(v string) string {
	if v == "" || !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.HasPrefix(v, "/\\") {
		return "/"
	}
	return v
}

// serveWeb 处理全部非 /v1 路径：页面渲染与登录。
func (s *Server) serveWeb(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodPost:
		if r.URL.Path != "/login" && r.URL.Path != settingsThemePath &&
			!isReviewAction(r.URL.Path) && !isInboxAction(r.URL.Path) {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 带 ?token=<有效令牌> 的访问视为一次登录：写 cookie 后跳回同一地址。
	if v := r.URL.Query().Get("token"); v != "" && s.Token != "" && tokenEqual(v, s.Token) {
		http.SetCookie(w, &http.Cookie{
			Name: tokenCookie, Value: v, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		})
		q := r.URL.Query()
		q.Del("token")
		target := safeNext(r.URL.Path)
		if enc := q.Encode(); enc != "" {
			target += "?" + enc
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	}

	if r.URL.Path == "/login" {
		s.handleWebLogin(w, r)
		return
	}
	if !s.webAuthorized(r) {
		next := safeNext(r.URL.Path)
		if enc := r.URL.RawQuery; enc != "" {
			next += "?" + enc
		}
		http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusFound)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), HandlerTimeout)
	defer cancel()

	switch {
	case r.URL.Path == "/":
		s.handleWebTimeline(ctx, w, r)
	case r.URL.Path == "/sessions":
		s.handleWebSessions(ctx, w, r)
	case r.URL.Path == "/search":
		s.handleWebSearch(ctx, w, r)
	case r.URL.Path == wikiURLPrefix:
		s.handleWikiIndex(ctx, w, r)
	case r.URL.Path == "/settings":
		s.handleWebSettings(ctx, w, r)
	case r.URL.Path == settingsThemePath:
		s.handleWebTheme(ctx, w, r)
	case r.URL.Path == "/reviews":
		s.handleWebReviews(ctx, w, r)
	case r.URL.Path == inboxURLPrefix || strings.HasPrefix(r.URL.Path, inboxURLPrefix+"/"):
		s.handleWebInboxAny(ctx, w, r)
	default:
		if id, ok := webSessionID(r.URL.Path); ok {
			s.handleWebSession(ctx, w, r, id)
			return
		}
		if _, _, ok := reviewPath(r.URL.Path); ok {
			s.handleWebReview(ctx, w, r)
			return
		}
		if p, ok := wikiPath(r.URL.Path); ok {
			s.handleWikiPage(ctx, w, r, p)
			return
		}
		s.renderError(ctx, w, http.StatusNotFound, "没有这个页面")
	}
}

// webAuthorized 校验 Web 访问：Bearer 头、weave_token cookie，或 --no-auth 模式。
func (s *Server) webAuthorized(r *http.Request) bool {
	if s.Token == "" {
		return true
	}
	if s.authorized(r) {
		return true
	}
	c, err := r.Cookie(tokenCookie)
	return err == nil && tokenEqual(c.Value, s.Token)
}

// webSessionID 从 /s/{id} 里取出 id。
func webSessionID(path string) (int64, bool) {
	const prefix = "/s/"
	if !strings.HasPrefix(path, prefix) {
		return 0, false
	}
	rest := strings.TrimSuffix(path[len(prefix):], "/")
	if rest == "" || strings.Contains(rest, "/") {
		return 0, false
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// pageCommon 是每个页面都有的字段：shell 的标题、搜索框、侧栏与页脚。
type pageCommon struct {
	Title  string
	Query  string
	Totals string
	Nav    []navItem
	Stats  string
	Side   []machineView
	// Version 是左栏底部的版本号。
	Version string
	// Theme 是本次渲染的主题名，写进 <html data-theme>。
	Theme string
	// CSS 是 baseCSS + 本次主题变量块，内联进 <style>。
	CSS template.CSS
}

// themeFields 按请求填好主题相关的两个字段。
func themeFields(r *http.Request) (string, template.CSS) {
	name := themeOf(r)
	return name, template.CSS(webCSS + themeCSS(name))
}

// navItem 是顶栏的一个导航项，On 为真时高亮当前页。
type navItem struct {
	Label string
	Href  string
	On    bool
}

// navPrefix 按 URL 前缀依次匹配，决定顶栏哪一项高亮。
var navPrefix = []struct {
	Label string
	Href  string
	Keys  []string
}{
	{"时间线", "/", []string{"/"}},
	{"会话", "/sessions", []string{"/sessions", "/s/"}},
	{"review", "/reviews", []string{"/reviews", "/review/"}},
	{"wiki", "/wiki", []string{"/wiki"}},
	{"inbox", "/inbox", []string{"/inbox"}},
}

// navFor 按当前请求路径生成导航项；r 为空时全部不高亮。
func navFor(r *http.Request) []navItem {
	path := ""
	if r != nil {
		path = r.URL.Path
	}
	out := make([]navItem, 0, len(navPrefix))
	for _, n := range navPrefix {
		on := false
		for _, k := range n.Keys {
			if path == k || (k != "/" && strings.HasPrefix(path, k)) {
				on = true
				break
			}
		}
		out = append(out, navItem{Label: n.Label, Href: n.Href, On: on})
	}
	return out
}

// common 收集 shell 需要的公共数据。
func (s *Server) common(ctx context.Context, r *http.Request, title string) pageCommon {
	c := pageCommon{Title: title, Totals: "weave " + Version, Nav: navFor(r),
		Side: s.machines(ctx), Version: Version}
	c.Theme, c.CSS = themeFields(r)
	if r != nil {
		c.Query = r.URL.Query().Get("q")
	}
	if ev, ss, err := CountContext(ctx, s.DB); err == nil {
		c.Totals = fmt.Sprintf("%d 会话 · %d 事件 · weave %s", ss, ev, Version)
		c.Stats = fmt.Sprintf("%d 会话 · %s 事件", ss, fmtCount(ev))
	}
	return c
}

// fmtCount 把大数字缩成 69.7k 这样的短形式，用于顶栏小字。
func fmtCount(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%.1fk", float64(n)/1000)
}

// render 输出 html。头已发出后模板报错只能记日志。
func (s *Server) render(w http.ResponseWriter, status int, t *template.Template, v any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if err := t.Execute(w, v); err != nil {
		s.logf("web: 渲染模板失败: %v", err)
	}
}

// notFoundPage 是 404 / 500 共用的提示页。
type notFoundPage struct {
	pageCommon
	Message string
}

func (s *Server) renderError(ctx context.Context, w http.ResponseWriter, status int, msg string) {
	title := "出错了"
	if status == http.StatusNotFound {
		title = "没找到"
	}
	s.render(w, status, webTmplError, notFoundPage{pageCommon: s.common(ctx, nil, title), Message: msg})
}

// machineView 是侧栏里的一台机器。
type machineView struct {
	Machine  string
	Sessions int
}

// machines 取侧栏用的机器列表。
func (s *Server) machines(ctx context.Context) []machineView {
	stats, err := Machines(ctx, s.DB)
	if err != nil {
		s.logf("web: 取机器列表失败: %v", err)
		return nil
	}
	out := make([]machineView, 0, len(stats))
	for _, m := range stats {
		out = append(out, machineView{Machine: m.Machine, Sessions: m.Sessions})
	}
	return out
}

// queryValue 取查询参数并裁剪空白。
func queryValue(r *http.Request, name string) string {
	return strings.TrimSpace(r.URL.Query().Get(name))
}

// parseTSLocal 把库里的 UTC 时间转成本地时间。
func parseTSLocal(v string) (time.Time, bool) {
	d, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}, false
	}
	return d.Local(), true
}

// dayRange 返回本地某天的 [from, to)：已归一成 tsLayout 的 UTC 字符串。
func dayRange(day time.Time) (string, string) {
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
	return from.UTC().Format(tsLayout), from.AddDate(0, 0, 1).UTC().Format(tsLayout)
}

// timelineRow 是时间线里的一行卡片。
type timelineRow struct {
	cardView
}

// timelineGroup 是按天聚集的一组卡片。
type timelineGroup struct {
	Label string
	Items []timelineRow
}

// dayWindow 是时间线顶部的一个档位按钮。
type dayWindow struct {
	Label  string
	Href   string
	Active bool
}

// timelinePage 是聚合时间线页面。
type timelinePage struct {
	pageCommon
	Groups    []timelineGroup
	Switch    []dayWindow
	Label     string
	Empty     bool
	Truncated bool
	Stats     statsView
}

// handleWebTimeline 渲染 `/`：默认近 3 天，按天分组，顶部带统计条。
func (s *Server) handleWebTimeline(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	now := s.now()
	days, err := parseDays(queryValue(r, "days"))
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	st, err := queryWebStats(ctx, s.DB, now)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	counts, err := queryWebCounts(ctx, s.DB, now, webWindows)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	items, err := queryWebTimeline(ctx, s.DB, now, days, webTimelineLimit)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}

	p := timelinePage{pageCommon: s.common(ctx, r, "时间线"), Label: windowLabel(days),
		Stats: statsViewOf(st)}
	// 档位按天数列出，末尾补上「全部」；数字与当前窗口来自同一次聚合。
	for i, d := range webWindows {
		p.Switch = append(p.Switch, dayWindow{Label: fmt.Sprintf("%s · %d", windowLabel(d), counts[i+1]),
			Href: "/?days=" + strconv.Itoa(d), Active: d == days})
	}
	p.Switch = append(p.Switch, dayWindow{Label: fmt.Sprintf("%s · %d", windowLabel(0), counts[0]),
		Href: "/?days=0", Active: days == 0})
	p.Groups = groupTimeline(items, now)
	p.Empty = len(p.Groups) == 0
	p.Truncated = len(items) >= webTimelineLimit
	s.render(w, http.StatusOK, webTmplTimeline, p)
}

// groupTimeline 按本地日期把卡片聚起来，同一天内保持时间倒序。
func groupTimeline(items []webTimelineRow, now time.Time) []timelineGroup {
	today := localMidnight(now)
	var (
		out    []timelineGroup
		curKey string
	)
	for _, it := range items {
		clock, key, label := "", "unknown", "时间未知"
		if t, ok := parseTSLocal(it.TS); ok {
			clock = t.Format("15:04")
			key = t.Format("2006-01-02")
			label = dayLabel(t, today)
		}
		if len(out) == 0 || key != curKey {
			out = append(out, timelineGroup{Label: label})
			curKey = key
		}
		out[len(out)-1].Items = append(out[len(out)-1].Items, timelineRow{
			newCard(it.ID, clock, it.Title, it.Machine, it.Harness, it.Model,
				it.Started, it.Ended, it.NMsg),
		})
	}
	return out
}

// statsView 是首页统计条的四个格子。
type statsView struct {
	Sessions int
	SessNote string
	Events   int
	EvNote   string
	Harness  int
	HarNames string
	HarNote  string
	Wiki     int
	WikiNote string
}

// statsViewOf 把查询结果摆成四个格子的文案，数字旁标注口径。
func statsViewOf(st webStats) statsView {
	names := "暂无"
	if len(st.Harnesses) > 0 {
		names = strings.Join(st.Harnesses, " · ")
	}
	if st.ActiveHarness > len(st.Harnesses) {
		names += fmt.Sprintf(" +%d", st.ActiveHarness-len(st.Harnesses))
	}
	return statsView{
		Sessions: st.TodaySessions, SessNote: "今日 00:00 起",
		Events: st.TodayEvents, EvNote: "今日 00:00 起",
		Harness: st.ActiveHarness, HarNames: names,
		HarNote: fmt.Sprintf("近 %d 天出现过", harnessDays),
		Wiki:    st.WikiPages, WikiNote: fmt.Sprintf("其中 draft %d", st.WikiDrafts),
	}
}

// sessionRow 是会话列表里的一张卡片。
type sessionRow struct {
	Card cardView
}

// sessionsPage 是会话列表页面。
type sessionsPage struct {
	pageCommon
	Rows      []sessionRow
	Harnesses []string
	Machine   string
	Harness   string
	Since     string
	Total     int
	Offset    int
	Prev      string
	Next      string
}

// handleWebSessions 渲染 `/sessions`：machine/harness/since 过滤 + 分页。
func (s *Server) handleWebSessions(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	offset, err := intParam(r, "offset", 0, 0)
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	since, err := parseSince(queryValue(r, "since"), s.now())
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := intParam(r, "limit", webSessionsPerPage, 1)
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	limit = min(limit, 200)
	f := SessionFilter{
		Machine: queryValue(r, "machine"),
		Harness: queryValue(r, "harness"),
		Since:   since,
		Limit:   limit,
		Offset:  offset,
	}
	total, err := SessionsTotal(ctx, s.DB, f)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	list, err := Sessions(ctx, s.DB, f)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	p := sessionsPage{
		pageCommon: s.common(ctx, r, "会话"),
		Harnesses:  SourceNames(),
		Machine:    f.Machine,
		Harness:    f.Harness,
		Since:      queryValue(r, "since"),
		Total:      total,
		Offset:     offset,
	}
	for _, it := range list {
		p.Rows = append(p.Rows, sessionRow{newCard(it.ID, fmtTS(it.StartedAt), it.Title,
			it.Machine, it.Harness, it.Model, it.StartedAt, it.EndedAt, it.NMsg)})
	}
	p.Prev = pageHref("/sessions", r.URL.Query(), offset-limit, offset > 0)
	p.Next = pageHref("/sessions", r.URL.Query(), offset+limit, offset+len(list) < total)
	s.render(w, http.StatusOK, webTmplSessions, p)
}

// pageHref 在保留现有查询参数的前提下换 offset；ok 为假时返回空串（不渲染链接）。
func pageHref(path string, q url.Values, off int, ok bool) string {
	if !ok {
		return ""
	}
	next := url.Values{}
	for k, v := range q {
		next[k] = v
	}
	next.Set("offset", strconv.Itoa(off))
	if enc := next.Encode(); enc != "" {
		return path + "?" + enc
	}
	return path
}

// msgView 是会话详情里的一条消息。
type msgView struct {
	Seq     int
	Role    string
	Kind    string
	Class   string
	T       string
	Summary string
	Tool    bool
	Head    string
	Tail    string
	Rest    int
	Fold    bool
}

// sessionDetailPage 是会话详情页面。
type sessionDetailPage struct {
	pageCommon
	S         Session
	StartedAt string
	EndedAt   string
	Summary   string
	Msgs      []msgView
	Total     int
	Offset    int
	Prev      string
	Next      string
}

// handleWebSession 渲染 `/s/{id}`：元信息 + 摘要 + 消息流。
func (s *Server) handleWebSession(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	offset, err := intParam(r, "offset", 0, 0)
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	sess, err := SessionByID(ctx, s.DB, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			s.renderError(ctx, w, http.StatusNotFound, "会话 "+strconv.FormatInt(id, 10)+" 不存在")
			return
		}
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	limit, err := intParam(r, "limit", webSessionPerPage, 1)
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	limit = min(limit, 1000)
	evs, err := SessionEvents(ctx, s.DB, id, limit, offset)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	p := sessionDetailPage{
		pageCommon: s.common(ctx, r, sess.Harness+" 会话"),
		S:          sess,
		StartedAt:  fmtTS(sess.StartedAt),
		EndedAt:    fmtTS(sess.EndedAt),
		Total:      sess.NMsg,
		Offset:     offset,
	}
	p.Summary = sessionSummary(evs)
	for _, e := range evs {
		p.Msgs = append(p.Msgs, msgViewOf(e))
	}
	p.Prev = pageHref("/s/"+strconv.FormatInt(id, 10), r.URL.Query(), offset-limit, offset > 0)
	p.Next = pageHref("/s/"+strconv.FormatInt(id, 10), r.URL.Query(), offset+limit, offset+len(evs) < sess.NMsg)
	s.render(w, http.StatusOK, webTmplSession, p)
}

// sessionSummary 取首条用户消息做摘要，取不到返回空。
func sessionSummary(evs []Event) string {
	for _, e := range evs {
		if e.Role == "user" && e.Kind == "message" {
			return cutRunes(squeeze(e.Text), 400)
		}
	}
	return ""
}

// msgViewOf 把一条事件转成渲染视图：tool 类折叠，长文本折叠，reasoning 走灰斜体。
func msgViewOf(e Event) msgView {
	v := msgView{Seq: e.Seq, Role: e.Role, Kind: e.Kind, T: fmtTS(e.TS), Class: roleClass(e)}
	if e.Kind == "tool_call" || e.Kind == "tool_result" {
		v.Tool = true
		v.Summary = toolSummary(e)
	}
	v.Head, v.Tail, v.Rest = foldText(e.Text)
	v.Fold = v.Rest > 0
	return v
}

// roleClass 给消息体一个样式类名。
func roleClass(e Event) string {
	if e.Kind == "reasoning" {
		return "reasoning"
	}
	switch e.Role {
	case "user", "assistant", "system", "tool":
		return e.Role
	}
	return "other"
}

// toolSummary 生成折叠标题，如「▸ exec · ls -la · 3 行」或「✓ 输出 · exit 0」。
func toolSummary(e Event) string {
	mark, fallback := "▸", "调用"
	if e.Kind == "tool_result" {
		mark, fallback = "✓", "输出"
	}
	name := e.Tool
	if name == "" {
		name = fallback
	}
	first := ""
	n := 0
	for _, ln := range strings.Split(e.Text, "\n") {
		if s := strings.TrimSpace(ln); s != "" && first == "" {
			first = squeeze(s)
		}
		n++
	}
	first = cutRunes(first, 80)
	if first == "" {
		first = "（空）"
	}
	out := mark + " " + name + " · " + first
	if n > 1 {
		out += " · " + strconv.Itoa(n) + " 行"
	}
	return out
}

// foldText 把超过 foldLines 行的正文拆成前段与折叠段。
func foldText(s string) (string, string, int) {
	lines := strings.Split(s, "\n")
	if len(lines) <= foldLines {
		return s, "", 0
	}
	return strings.Join(lines[:foldLines], "\n"), strings.Join(lines[foldLines:], "\n"), len(lines) - foldLines
}

// hitView 是搜索页的一条命中。
type hitView struct {
	ID      int64
	Ref     string
	TS      string
	Machine string
	Harness string
	Title   string
	Snippet template.HTML
	SrcPath string
	Line    int
}

// searchPage 是搜索页面。
type searchPage struct {
	pageCommon
	Hits      []hitView
	Harnesses []string
	Machine   string
	Harness   string
	Total     int
	Offset    int
	Prev      string
	Next      string
	Searched  bool
}

// handleWebSearch 渲染 `/search`：服务端高亮命中词。
func (s *Server) handleWebSearch(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	q := queryValue(r, "q")
	offset, err := intParam(r, "offset", 0, 0)
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	p := searchPage{
		pageCommon: s.common(ctx, r, "搜索"),
		Harnesses:  SourceNames(),
		Machine:    queryValue(r, "machine"),
		Harness:    queryValue(r, "harness"),
		Offset:     offset,
	}
	if q == "" {
		s.render(w, http.StatusOK, webTmplSearch, p)
		return
	}
	opts := SearchOpts{
		Query: q, Limit: webSearchPerPage, Offset: offset,
		Machine: p.Machine, Harness: p.Harness,
	}
	total, err := SearchTotal(ctx, s.DB, opts)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	hits, err := SearchContext(ctx, s.DB, opts)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	p.Searched = true
	p.Total = total
	for _, h := range hits {
		p.Hits = append(p.Hits, hitView{
			ID: h.SID, Ref: strconv.FormatInt(h.SID, 10) + ":" + strconv.Itoa(h.Seq),
			TS: fmtTS(h.TS), Machine: h.Machine, Harness: h.Harness, Title: h.Title,
			Snippet: highlight(Snippet(h.Text, q, 140), q), SrcPath: h.Path, Line: h.Line,
		})
	}
	p.Prev = pageHref("/search", r.URL.Query(), offset-webSearchPerPage, offset > 0)
	p.Next = pageHref("/search", r.URL.Query(), offset+webSearchPerPage, offset+len(hits) < total)
	s.render(w, http.StatusOK, webTmplSearch, p)
}

// highlight 按 rune 扫描原文，命中段与普通段各自 HTML 转义后再拼 <mark>。
// 逐段转义保证实体不会被高亮切开，任何原文都无法注入标签。
func highlight(s, q string) template.HTML {
	needle := strings.TrimSpace(q)
	if needle == "" {
		return template.HTML(html.EscapeString(s))
	}
	runes := []rune(s)
	n := len([]rune(needle))
	var b strings.Builder
	for i := 0; i < len(runes); {
		if i+n <= len(runes) && strings.EqualFold(string(runes[i:i+n]), needle) {
			b.WriteString("<mark>")
			b.WriteString(html.EscapeString(string(runes[i : i+n])))
			b.WriteString("</mark>")
			i += n
			continue
		}
		b.WriteString(html.EscapeString(string(runes[i])))
		i++
	}
	return template.HTML(b.String())
}

// loginPage 是登录页面。
type loginPage struct {
	pageCommon
	Next  string
	Error string
}

// loginCommon 是登录页的公共字段：没有侧栏数据，只带上当前主题。
func loginCommon(r *http.Request, totals string) pageCommon {
	c := pageCommon{Title: "登录", Totals: totals}
	c.Theme, c.CSS = themeFields(r)
	return c
}

// handleWebLogin 处理登录表单：GET 出表单，POST 校验令牌写 cookie。
func (s *Server) handleWebLogin(w http.ResponseWriter, r *http.Request) {
	next := safeNext(queryValue(r, "next"))
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			s.render(w, http.StatusBadRequest, webTmplLogin, loginPage{pageCommon: loginCommon(r, ""),
				Next: next, Error: "表单格式不正确"})
			return
		}
		next = safeNext(strings.TrimSpace(r.PostFormValue("next")))
		if s.Token == "" || tokenEqual(strings.TrimSpace(r.PostFormValue("token")), s.Token) {
			http.SetCookie(w, &http.Cookie{
				Name: tokenCookie, Value: s.Token, Path: "/", HttpOnly: true,
				SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600,
			})
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		s.render(w, http.StatusUnauthorized, webTmplLogin, loginPage{
			pageCommon: loginCommon(r, "weave "+Version),
			Next:       next, Error: "令牌不正确",
		})
		return
	}
	s.render(w, http.StatusOK, webTmplLogin, loginPage{
		pageCommon: loginCommon(r, "weave "+Version), Next: next,
	})
}
