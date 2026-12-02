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
	"sort"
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
	// webSearchExtrasLimit 是搜索页 wiki / 产物两段各自的上限。
	webSearchExtrasLimit = 10
	// webTimelineLimit 是时间线单次渲染的最大条目数。
	webTimelineLimit = 300
)

// tokenEqual 常数时间比较两个令牌。
func tokenEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// tokenCookieSecure 判断本次请求是不是 https，决定 tokenCookie 带不带 Secure。
//
// 不能无条加 Secure：README 里的 `weave serve --addr 127.0.0.1:18080` 是裸 http，
// 浏览器在 http 上直接丢弃带 Secure 的 cookie，登录会静默失败。所以只在
// 连接本身是 TLS（r.TLS != nil），或反向代理在 X-Forwarded-Proto 里声明了 https
// 时加；代理终止 TLS 是线上常见的部署形态，只有看 r.TLS 会漏掉这一类。
func tokenCookieSecure(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	// 代理可能把原请求的协议追加在逗号后面，取第一段。
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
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
	// 每个页面都取一个请求级 nonce，登录页也走这一步：
	// 模板里的内联脚本带上它，wiki 页面的 CSP 据此只放行页面自己的脚本。
	r = withCSPNonce(r, newCSPNonce())
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodPost:
		if r.URL.Path != "/login" && r.URL.Path != settingsThemePath &&
			!isReviewAction(r.URL.Path) && !isInboxAction(r.URL.Path) && !isWikiAction(r.URL.Path) &&
			!isGateAction(r.URL.Path) {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// 全部写入口过 CSRF：Origin 与派生令牌双保险，见 csrf.go。
		if !s.checkCSRF(w, r) {
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 带 ?token=<有效令牌> 的访问视为一次登录：写 cookie 后跳回同一地址。
	if v := r.URL.Query().Get("token"); v != "" && !s.noAuth() {
		if _, ok := s.authorOfToken(v); ok {
			http.SetCookie(w, &http.Cookie{
				Name: tokenCookie, Value: v, Path: "/", HttpOnly: true, Secure: tokenCookieSecure(r),
				SameSite: http.SameSiteLaxMode,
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
	}

	if r.URL.Path == "/login" {
		s.handleWebLogin(w, r)
		return
	}
	// /a/{id} 是签名链接唯一放行的读路径：带 t 且校验通过时不要求登录，
	// 其余 Web 路径照旧要登录。写入口不看 t，见 signed_url.go 的说明。
	if id, ok := artifactPath(r.URL.Path); ok && signedToken(r) != "" {
		allowed, why := s.artifactAccessible(r, id)
		ctx, cancel := context.WithTimeout(r.Context(), HandlerTimeout)
		defer cancel()
		if !allowed {
			s.renderError(ctx, w, http.StatusForbidden, why)
			return
		}
		s.handleArtifact(ctx, w, r, id)
		return
	}
	author, ok := s.webAuthenticate(r)
	if !ok {
		next := safeNext(r.URL.Path)
		if enc := r.URL.RawQuery; enc != "" {
			next += "?" + enc
		}
		http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusFound)
		return
	}
	r = withAuthor(r, author)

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
	case r.URL.Path == artifactsURLPrefix:
		s.handleWebArtifacts(ctx, w, r)
	case r.URL.Path == gatesURLPrefix:
		s.handleWebGates(ctx, w, r)
	case r.URL.Path == inboxURLPrefix || strings.HasPrefix(r.URL.Path, inboxURLPrefix+"/"):
		s.handleWebInboxAny(ctx, w, r)
	default:
		if id, ok := artifactPath(r.URL.Path); ok {
			s.handleArtifact(ctx, w, r, id)
			return
		}
		if id, ok := webSessionID(r.URL.Path); ok {
			s.handleWebSession(ctx, w, r, id)
			return
		}
		if id, ok := webSessionRawID(r.URL.Path); ok {
			s.handleWebSessionRaw(ctx, w, r, id)
			return
		}
		if _, _, ok := reviewPath(r.URL.Path); ok {
			s.handleWebReview(ctx, w, r)
			return
		}
		if _, _, ok := gatePath(r.URL.Path); ok {
			s.handleWebGate(ctx, w, r)
			return
		}
		if p, ok := wikiHistoryPath(r.URL.Path); ok {
			s.handleWikiHistory(ctx, w, r, p)
			return
		}
		if p, ok := wikiEditPath(r.URL.Path); ok {
			if r.Method == http.MethodPost {
				s.handleWikiEditPost(ctx, w, r, p)
			} else {
				s.handleWikiEditForm(ctx, w, r, p)
			}
			return
		}
		if p, ok := wikiPath(r.URL.Path); ok {
			if r.Method == http.MethodPost {
				switch {
				case strings.HasSuffix(r.URL.Path, wikiResolveSuffix):
					s.handleWikiCommentResolve(ctx, w, r, p)
				case strings.HasSuffix(r.URL.Path, wikiRenameSuffix):
					s.handleWikiRename(ctx, w, r, p)
				case strings.HasSuffix(r.URL.Path, wikiPublishSuffix):
					s.handleWikiPublish(ctx, w, r, p)
				case strings.HasSuffix(r.URL.Path, wikiConfirmSuffix):
					s.handleWikiConfirm(ctx, w, r, p)
				case strings.HasSuffix(r.URL.Path, wikiDeleteSuffix):
					s.handleWikiDelete(ctx, w, r, p)
				default:
					s.handleWikiCommentPost(ctx, w, r, p)
				}
				return
			}
			nonce := cspNonceOf(r)
			w.Header().Set("Content-Security-Policy", wikiCSP(nonce))
			s.handleWikiPage(ctx, w, r, p)
			return
		}
		s.renderError(ctx, w, http.StatusNotFound, "没有这个页面")
	}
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

// webSessionRawID 从 /s/{id}/raw 里取出 id。
func webSessionRawID(path string) (int64, bool) {
	rest, ok := strings.CutSuffix(path, "/raw")
	if !ok {
		return 0, false
	}
	return webSessionID(rest)
}

// webAuthed 标记本次请求已经通过 Web 鉴权，页面据此决定是否露出写入口。
// 调用点都在 webAuthenticate 之后，所以它等价于「这次请求能看页面」。
func (s *Server) webAuthed() bool { return true }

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
	// CSRF 是本次渲染该注入表单的隐藏字段值。
	CSRF string
	// Nonce 是本次请求的 CSP nonce，页面自带的内联 <script> 都带上它。
	Nonce string
	// WikiDrafts 是待确认页面数，wiki 导航项的角标用它；为 0 时不出现。
	WikiDrafts int
	// GatePending 是待决定的闸门数，闸门导航项的角标用它，取法与 WikiDrafts 一致。
	GatePending int
}

// themeFields 按请求填好主题相关的两个字段。
func themeFields(r *http.Request) (string, template.CSS) {
	name := themeOf(r)
	return name, template.CSS(webCSS + themeCSS(name))
}

// navItem 是顶栏的一个导航项，On 为真时高亮当前页。
// Badge 是项后面的数字角标，空串时不渲染。
type navItem struct {
	Label string
	Href  string
	On    bool
	Badge string
}

// navPrefix 按 URL 前缀依次匹配，决定顶栏哪一项高亮。
var navPrefix = []struct {
	Label string
	Href  string
	Keys  []string
}{
	{"时间线", "/", []string{"/"}},
	{"会话", "/sessions", []string{"/sessions", "/s/"}},
	{"产物", "/artifacts", []string{"/artifacts", "/a/"}},
	{"review", "/reviews", []string{"/reviews", "/review/"}},
	{"闸门", "/gates", []string{"/gates", "/gate/"}},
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
		Side: s.machines(ctx), Version: Version, CSRF: CSRFFor(r), WikiDrafts: s.wiki().CountDrafts(),
		Nonce: cspNonceOf(r), GatePending: s.countPendingGates()}
	// 三个数字角标都是实时查库：wiki 看待确认页，inbox 看未读消息，闸门看还等着的。
	badges := map[string]int{wikiURLPrefix: c.WikiDrafts, inboxURLPrefix: s.messages().CountUnread(),
		gatesURLPrefix: c.GatePending}
	for i := range c.Nav {
		c.Nav[i].Badge = badgeText(badges[c.Nav[i].Href])
	}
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

// badgeText 把角标数字渲染成文本：0 不显示，超过 99 收成 99+。
func badgeText(n int) string {
	switch {
	case n <= 0:
		return ""
	case n > 99:
		return "99+"
	}
	return strconv.Itoa(n)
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
	// NAttach 是这个会话的产物数量，为 0 时不渲染标记。
	NAttach int
}

// timelineSIDs 取时间线卡片的会话 id，供批量统计产物数量。
func timelineSIDs(items []webTimelineRow) []int64 {
	out := make([]int64, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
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
	Cards     statsView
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
		Cards: statsViewOf(st)}
	// 档位按天数列出，末尾补上「全部」；数字与当前窗口来自同一次聚合。
	for i, d := range webWindows {
		p.Switch = append(p.Switch, dayWindow{Label: fmt.Sprintf("%s · %d", windowLabel(d), counts[i+1]),
			Href: "/?days=" + strconv.Itoa(d), Active: d == days})
	}
	p.Switch = append(p.Switch, dayWindow{Label: fmt.Sprintf("%s · %d", windowLabel(0), counts[0]),
		Href: "/?days=0", Active: days == 0})
	attach, err := artifactCounts(ctx, s.DB, timelineSIDs(items))
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	p.Groups = groupTimeline(items, now, attach)
	p.Empty = len(p.Groups) == 0
	p.Truncated = len(items) >= webTimelineLimit
	s.render(w, http.StatusOK, webTmplTimeline, p)
}

// groupTimeline 按本地日期把卡片聚起来，同一天内保持时间倒序。
// counts 是会话 id → 产物数量，有产物的卡片在底部标一个 📎N。
func groupTimeline(items []webTimelineRow, now time.Time, counts map[int64]int) []timelineGroup {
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
		row := timelineRow{cardView: newCard(it.ID, clock, it.Title, it.Machine, it.Harness,
			it.Model, it.Started, it.Ended, it.NMsg)}
		row.NAttach = counts[it.ID]
		out[len(out)-1].Items = append(out[len(out)-1].Items, row)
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
	since, err := ParseSince(queryValue(r, "since"), s.now())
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
		p.Rows = append(p.Rows, newListRow(it))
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

// handleWebSession 渲染 `/s/{id}`：一行元信息 + transcript 消息流。
// `?before=<seq>&limit=N` 取 seq<before 的最后 N 条，默认渲染最新一页。
// `?seq=N` 是 wiki sources 的回跳地址：窗口按 N 居中并高亮该条。
func (s *Server) handleWebSession(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	limit, err := intParam(r, "limit", webSessionPerPage, 1)
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	limit = min(limit, 500)
	before, err := intParam(r, "before", 0, 0)
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	seq, err := intParam(r, "seq", 0, 0)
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
	sp, err := querySessionSpan(ctx, s.DB, id)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	if seq > 0 {
		// 指定了回跳的 seq：窗口以它为中心，before 由它算出来。
		before = seqWindowBefore(seq, limit, sp)
	} else if before <= 0 || before > sp.MaxSeq+1 {
		before = sp.MaxSeq + 1
	}
	evs, err := querySessionEventsBefore(ctx, s.DB, id, before, limit)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	first, err := querySessionFirstText(ctx, s.DB, id)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	firstBefore, err := querySessionFirstBefore(ctx, s.DB, id, limit, sp)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	p := sessionDetailPage{
		pageCommon: s.common(ctx, r, sess.Harness+" 会话"),
		S:          sess,
		Head:       sessionHead(sess),
		Meta:       sessionMeta(sess),
		Summary:    sessionLead(sess.Title, first),
		Span:       spanText(evs, sp),
		Per:        limit,
	}
	srcPath, err := querySessionSrcPath(ctx, s.DB, id)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	if srcPath != "" {
		p.SrcHref = "/s/" + strconv.FormatInt(id, 10) + "/raw"
	}
	// 续接结论只读 sessions 表，出错说明库里读不到这一行，按 500 报。
	p.Resume, err = ResumeByID(ctx, s.DB, id)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	arts, err := s.artifacts().List(ctx, id, 50)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, a := range arts {
		p.Artifacts = append(p.Artifacts, newArtifactView(a))
	}
	p.Blocks = buildTranscript(evs)
	// 窗口已经包含该 seq 才算命中；会话变过、消息被挤掉时只给提示。
	if seq > 0 && seqInWindow(seq, before, limit) && markJump(p.Blocks, seq) {
		p.Jump = sessionJump{Seq: seq, Found: true}
	} else if seq > 0 {
		p.Jump = sessionJump{Seq: seq}
	}
	oldest, newest := sp.MinSeq, sp.MaxSeq+1
	if len(evs) > 0 {
		oldest, newest = evs[0].Seq, evs[len(evs)-1].Seq
	}
	p.Links = sessionLinksOf(id, limit, sp, oldest, newest, firstBefore)
	s.render(w, http.StatusOK, webTmplSession, p)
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
// 会话段走分页；wiki 与产物只有个位数到几十条，一次全出，不受 offset 影响。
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
	WikiHits  []wikiHitView
	ArtHits   []artifactHitView
}

// wikiHitView 是搜索页的一条 wiki 命中。Anchor 非空时链接落到该段锚点。
type wikiHitView struct {
	Path    string
	Title   string
	Snippet template.HTML
	Anchor  string
}

// artifactHitView 是搜索页的一条产物命中。
type artifactHitView struct {
	ID    int64
	Name  string
	Title string
	Mime  string
	Size  string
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
			TS: fmtTS(h.TS), Machine: h.Machine, Harness: h.Harness, Title: listTitle(h.Title),
			Snippet: highlight(Snippet(h.Text, q, 140), q), SrcPath: h.Path, Line: h.Line,
		})
	}
	p.WikiHits = nil
	p.ArtHits = nil
	wikiHits, artHits := s.searchWikiAndArtifacts(ctx, q)
	for _, h := range wikiHits {
		v := wikiHitView{Path: h.Path, Title: h.Title, Snippet: highlight(h.Snippet, q), Anchor: h.Anchor}
		if v.Title == "" {
			v.Title = h.Path
		}
		p.WikiHits = append(p.WikiHits, v)
	}
	for _, a := range artHits {
		p.ArtHits = append(p.ArtHits, artifactHitView{ID: a.ID, Name: a.Name, Title: a.Title,
			Mime: a.Mime, Size: ArtifactSize(a.Size)})
	}
	p.Prev = pageHref("/search", r.URL.Query(), offset-webSearchPerPage, offset > 0)
	p.Next = pageHref("/search", r.URL.Query(), offset+webSearchPerPage, offset+len(hits) < total)
	s.render(w, http.StatusOK, webTmplSearch, p)
}

// searchWikiAndArtifacts 取本次搜索的 wiki 与产物命中；出错只丢弃该段，不影响会话段。
func (s *Server) searchWikiAndArtifacts(ctx context.Context, q string) ([]WikiHit, []ArtifactHit) {
	wikiHits, err := SearchWiki(s.wiki(), q, webSearchExtrasLimit)
	if err != nil {
		s.logf("search: wiki 段失败: %v", err)
	}
	artHits, err := SearchArtifacts(ctx, s.DB, q, webSearchExtrasLimit)
	if err != nil {
		s.logf("search: 产物段失败: %v", err)
	}
	return wikiHits, artHits
}

// highlight 按 rune 扫描原文，命中段与普通段各自 HTML 转义后再拼 <mark>。
// 逐段转义保证实体不会被高亮切开，任何原文都无法注入标签。
// 查询按空白拆词逐词高亮：多词命中不一定相邻，按整串比对会一处都不标。
func highlight(s, q string) template.HTML {
	needles := highlightNeedles(q)
	if len(needles) == 0 {
		return template.HTML(html.EscapeString(s))
	}
	runes := []rune(s)
	var b strings.Builder
	for i := 0; i < len(runes); {
		if n := needleAt(runes[i:], needles); n > 0 {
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

// highlightNeedles 把查询拆成待高亮的词，长词在前，让重叠处标到更长的那段。
func highlightNeedles(q string) [][]rune {
	var out [][]rune
	for _, f := range strings.Fields(q) {
		out = append(out, []rune(f))
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// needleAt 返回 s 开头命中的最长词长度（不分大小写），没命中返回 0。
func needleAt(s []rune, needles [][]rune) int {
	for _, n := range needles {
		if len(n) <= len(s) && strings.EqualFold(string(s[:len(n)]), string(n)) {
			return len(n)
		}
	}
	return 0
}

// loginPage 是登录页面。
type loginPage struct {
	pageCommon
	Next  string
	Error string
}

// loginCommon 是登录页的公共字段：没有侧栏数据，只带上当前主题。
func loginCommon(r *http.Request, totals string) pageCommon {
	c := pageCommon{Title: "登录", Totals: totals, CSRF: CSRFFor(r)}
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
		if s.noAuth() {
			http.SetCookie(w, &http.Cookie{
				Name: tokenCookie, Value: "", Path: "/", HttpOnly: true, Secure: tokenCookieSecure(r),
				SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600,
			})
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		// cookie 里存登录用的 token 本身，每次请求按表重新查 author。
		if tok := strings.TrimSpace(r.PostFormValue("token")); tok != "" {
			if _, ok := s.authorOfToken(tok); ok {
				http.SetCookie(w, &http.Cookie{
					Name: tokenCookie, Value: tok, Path: "/", HttpOnly: true, Secure: tokenCookieSecure(r),
					SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600,
				})
				http.Redirect(w, r, next, http.StatusSeeOther)
				return
			}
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
