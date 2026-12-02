package weave

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Version 是 /v1/health 里报的版本号。
const Version = "0.1.0"

// HandlerTimeout 是单个请求内查询的最长耗时。
const HandlerTimeout = 10 * time.Second

// summaryRunes 是检索结果 text 摘要的字数上限。
const summaryRunes = 300

// Server 承载查询 API 与采集入口。Token 与 Users 都为空表示不鉴权。
// Data 是数据目录。为空时仅支持结构化会话采集。
type Server struct {
	DB *sql.DB
	// Token 是单 token 模式下的凭据；Author 是它对应的署名，为空按 human。
	Token  string
	Author string
	// Users 是 users.tsv 里的 token → author 映射；非空时覆盖 Token，表外凭据一律 401。
	Users []User
	Data  string
	// Now 供测试替换时钟；为空时用 time.Now。
	Now func() time.Time
	// edges 是已注册的 edge 连接，ingest 与 WS 都会用到。
	edges edgeRegistry
	// 同一 raw 路径的归档与索引按顺序更新。
	ingestLocks [64]sync.Mutex
	// Logf 接收采集链路的告警；为空时丢弃。
	Logf func(format string, args ...any)
}

func (s *Server) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

// Handler 返回装配好鉴权、CORS 与超时的 http.Handler。
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.serve)
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	// 页面走 html/template 与 cookie 鉴权，和 /v1 的 JSON + Bearer 完全分开。
	if !isAPIPath(r.URL.Path) {
		s.serveWeb(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	writeCORS(w)
	// 预检带不了 Authorization，必须在鉴权之前放行。
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	author, ok := s.authenticate(r)
	if !ok && r.URL.Path != "/v1/health" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid bearer token")
		return
	}
	// 鉴权通过后才把 author 挂进 context，下游写入接口只从 context 取署名。
	r = withAuthor(r, author)
	// 采集入口是写请求：/v1/ingest 按 Content-Type 分两种载荷，/v1/edge 升级成 WS。
	// application/json 是「会话 + 事件」的结构化上传，其余按 edge 的原始字节分块。
	if r.URL.Path == "/v1/ingest" {
		if isJSONContent(r) {
			s.handleSessionIngest(w, r)
			return
		}
		s.handleIngest(w, r)
		return
	}
	if r.URL.Path == "/v1/edge" {
		s.handleEdge(w, r)
		return
	}
	// 产物上传也是写请求：body 是文件字节，元信息在 X-Weave-Artifact-* 头里。
	if r.URL.Path == "/v1/artifacts" && r.Method == http.MethodPost {
		s.handleArtifactUpload(w, r)
		return
	}
	// 除采集入口外，非读请求只在明确的写端点上放行：产物的 DELETE、
	// wiki / review / gate / message 的写入口。其余一概不收。
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		allowed := (r.Method == http.MethodDelete && isArtifactAPIPath(r.URL.Path)) ||
			(r.Method == http.MethodPost && isArtifactAPISign(r.URL.Path)) ||
			(r.Method == http.MethodPost && r.URL.Path == "/v1/messages") ||
			isWikiAPIWrite(r.Method, r.URL.Path) || isWikiCommentAPIWrite(r.URL.Path) ||
			isReviewAPIWrite(r.URL.Path) || isGateAPIWrite(r.URL.Path) ||
			isMessageAPIWrite(r.URL.Path)
		if !allowed {
			writeError(w, http.StatusBadRequest, "bad_request", "only GET is supported")
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), HandlerTimeout)
	defer cancel()

	switch r.URL.Path {
	case "/v1/health":
		s.handleHealth(ctx, w)
	case "/v1/search":
		s.handleSearch(ctx, w, r)
	case "/v1/sessions":
		s.handleSessions(ctx, w, r)
	case "/v1/timeline":
		s.handleTimeline(ctx, w, r)
	case "/v1/machines":
		s.handleMachines(ctx, w)
	case "/v1/artifacts":
		s.handleArtifactsAPI(ctx, w, r)
	case "/v1/messages":
		// POST 是 agent → 人发消息，与 GET 共用路径。
		if r.Method == http.MethodPost {
			s.handleMessageAPISend(w, r)
			return
		}
		s.handleMessagesAPI(w, r)
	default:
		// 写端点各自成族，先按前缀分派再落到具体动作。
		switch {
		case r.URL.Path == "/v1/messages/read" || r.URL.Path == "/v1/messages/reply":
			s.handleMessageAPIWrite(w, r)
			return
		case r.URL.Path == "/v1/wiki" || strings.HasPrefix(r.URL.Path, "/v1/wiki/"):
			s.handleWikiAPI(ctx, w, r)
			return
		case r.URL.Path == "/v1/reviews" || strings.HasPrefix(r.URL.Path, "/v1/reviews/"):
			s.handleReviewAPI(ctx, w, r)
			return
		case r.URL.Path == "/v1/gates" || strings.HasPrefix(r.URL.Path, "/v1/gates/"):
			s.handleGateAPI(ctx, w, r)
			return
		}
		if id, ok := sessionID(r.URL.Path); ok {
			s.handleSession(ctx, w, r, id)
			return
		}
		if id, sub, ok := artifactAPIPath(r.URL.Path); ok {
			s.handleArtifactAPIRoute(ctx, w, r, id, sub)
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+r.URL.Path)
	}
}

// isAPIPath 判断路径是否属于只读 JSON API；其余路径归 Web UI。
func isAPIPath(p string) bool {
	return p == "/v1" || strings.HasPrefix(p, "/v1/")
}

// isJSONContent 报告请求体是否按「会话 + 事件」的 JSON 处理。
func isJSONContent(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return strings.EqualFold(strings.TrimSpace(ct), "application/json")
}

// writeCORS 放行跨源调用。
//
// /v1 的鉴权只认 Bearer 头，不读 cookie，所以这里可以用 `*`。
// 独立前端若改用 cookie，必须把这里的 `*` 换成回显请求方的具体 Origin 并加
// Access-Control-Allow-Credentials: true —— 浏览器不接受 `*` 配凭据。
// 现在不这么做：回显 Origin 等于允许任意站点带凭据打进来，而 /v1 并不需要 cookie。
func writeCORS(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Weave-Machine, X-Weave-Harness, X-Weave-Path, X-Weave-Offset, X-Weave-Size, X-Weave-Total-Size, X-Weave-Artifact-Name, X-Weave-Artifact-Title, X-Weave-Artifact-Session")
	h.Set("Access-Control-Max-Age", "600")
}

// errorBody 是所有错误共用的信封。
type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	var b errorBody
	b.Error.Code = code
	b.Error.Message = msg
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(b)
}

// writeJSON 输出 200 与 JSON 主体。
func writeJSON(w http.ResponseWriter, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	// 头已发出后编码失败无法改状态码，只能让连接就此结束。
	_ = enc.Encode(v)
}

// sessionID 从 /v1/sessions/{id} 里取出 id。
func sessionID(path string) (int64, bool) {
	const prefix = "/v1/sessions/"
	if !strings.HasPrefix(path, prefix) {
		return 0, false
	}
	rest := path[len(prefix):]
	if rest == "" || strings.Contains(rest, "/") {
		return 0, false
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// SessionSummary 是 CLI 与 API 共用的会话摘要。
type SessionSummary struct {
	ID        int64  `json:"id"`
	Machine   string `json:"machine"`
	Harness   string `json:"harness"`
	Title     string `json:"title"`
	Cwd       string `json:"cwd"`
	Model     string `json:"model"`
	StartedAt string `json:"started_at"`
	EndedAt   string `json:"ended_at"`
	NMsg      int    `json:"n_msg"`
}

func (s Session) Summary() SessionSummary {
	return SessionSummary{ID: s.ID, Machine: s.Machine, Harness: s.Harness, Title: s.Title,
		Cwd: s.Cwd, Model: s.Model, StartedAt: s.StartedAt, EndedAt: s.EndedAt, NMsg: s.NMsg}
}

func (s *Server) handleHealth(ctx context.Context, w http.ResponseWriter) {
	events, sessions, err := CountContext(ctx, s.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, struct {
		OK       bool   `json:"ok"`
		Version  string `json:"version"`
		Sessions int    `json:"sessions"`
		Events   int    `json:"events"`
	}{true, Version, sessions, events})
}

// limitOf 读 limit 参数，非法或非正数时用 def。
func limitOf(r *http.Request, def int) (int, error) {
	return intParam(r, "limit", def, 1)
}

func offsetOf(r *http.Request) (int, error) {
	return intParam(r, "offset", 0, 0)
}

// intParam 读整数查询参数；缺省返回 def，min 是最小允许值。
func intParam(r *http.Request, name string, def, min int) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min {
		return 0, errors.New(name + " must be an integer >= " + strconv.Itoa(min))
	}
	return n, nil
}

// ParseSince 接受 7d / 24h / RFC3339，返回可用于会话查询的 UTC 下界。
func ParseSince(v string, now time.Time) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if d, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return d.UTC().Format(tsLayout), nil
	}
	if n, ok := parseSpan(v); ok {
		return now.Add(-n).UTC().Format(tsLayout), nil
	}
	return "", errors.New("since must be 7d, 24h or RFC3339")
}

// parseSpan 解析 <数字><d|h|m|s> 形式的时间跨度。
func parseSpan(v string) (time.Duration, bool) {
	if len(v) < 2 {
		return 0, false
	}
	digits := v[:len(v)-1]
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	var unit time.Duration
	switch v[len(v)-1] {
	case 'd':
		unit = 24 * time.Hour
	case 'h':
		unit = time.Hour
	case 'm':
		unit = time.Minute
	case 's':
		unit = time.Second
	default:
		return 0, false
	}
	const maxDuration = time.Duration(1<<63 - 1)
	if time.Duration(n) > maxDuration/unit {
		return 0, false
	}
	return time.Duration(n) * unit, true
}

// searchResultJSON 是 /v1/search 的一条命中。
type searchResultJSON struct {
	ID      int64  `json:"id"`
	Seq     int    `json:"seq"`
	Ref     string `json:"ref"`
	TS      string `json:"ts"`
	Machine string `json:"machine"`
	Harness string `json:"harness"`
	Role    string `json:"role"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Text    string `json:"text"`
	SrcPath string `json:"src_path"`
	Line    int    `json:"line"`
}

func (s *Server) handleSearch(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "q is required")
		return
	}
	limit, err := limitOf(r, 20)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	offset, err := offsetOf(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	since, err := ParseSince(r.URL.Query().Get("since"), s.now())
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	opts := SearchOpts{
		Query:   q,
		Limit:   limit,
		Offset:  offset,
		Machine: r.URL.Query().Get("machine"),
		Harness: r.URL.Query().Get("harness"),
		Since:   since,
	}
	total, err := SearchTotal(ctx, s.DB, opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	hits, err := SearchContext(ctx, s.DB, opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := make([]searchResultJSON, 0, len(hits))
	for _, h := range hits {
		out = append(out, searchResultJSON{
			ID: h.SID, Seq: h.Seq, Ref: strconv.FormatInt(h.SID, 10) + ":" + strconv.Itoa(h.Seq),
			TS: h.TS, Machine: h.Machine, Harness: h.Harness, Role: h.Role, Kind: h.Kind,
			Title: h.Title, Text: cutRunes(Snippet(h.Text, q, 140), summaryRunes),
			SrcPath: h.Path, Line: h.Line,
		})
	}
	writeJSON(w, struct {
		Query   string             `json:"query"`
		Total   int                `json:"total"`
		Results []searchResultJSON `json:"results"`
	}{q, total, out})
}

func (s *Server) handleSessions(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	limit, err := limitOf(r, 30)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	offset, err := offsetOf(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	since, err := ParseSince(r.URL.Query().Get("since"), s.now())
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	f := SessionFilter{
		Machine: r.URL.Query().Get("machine"),
		Harness: r.URL.Query().Get("harness"),
		Since:   since,
		Limit:   limit,
		Offset:  offset,
	}
	total, err := SessionsTotal(ctx, s.DB, f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	list, err := Sessions(ctx, s.DB, f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := make([]SessionSummary, 0, len(list))
	for _, it := range list {
		out = append(out, it.Summary())
	}
	writeJSON(w, struct {
		Total    int              `json:"total"`
		Sessions []SessionSummary `json:"sessions"`
	}{total, out})
}

// eventJSON 是会话详情里的一条事件；tool 无值时显式输出 null。
type eventJSON struct {
	Seq  int     `json:"seq"`
	TS   string  `json:"ts"`
	Role string  `json:"role"`
	Kind string  `json:"kind"`
	Text string  `json:"text"`
	Tool *string `json:"tool"`
	Line int     `json:"line"`
}

func (s *Server) handleSession(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	limit, err := limitOf(r, 100)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	offset, err := offsetOf(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	sess, err := SessionByID(ctx, s.DB, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "session "+strconv.FormatInt(id, 10)+" not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	evs, err := SessionEvents(ctx, s.DB, id, limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := make([]eventJSON, 0, len(evs))
	for _, e := range evs {
		item := eventJSON{Seq: e.Seq, TS: e.TS, Role: e.Role, Kind: e.Kind, Text: e.Text, Line: e.Line}
		if e.Tool != "" {
			tool := e.Tool
			item.Tool = &tool
		}
		out = append(out, item)
	}
	writeJSON(w, struct {
		Session SessionSummary `json:"session"`
		Events  []eventJSON    `json:"events"`
	}{sess.Summary(), out})
}

// timelineItemJSON 是活动流的一条。
type timelineItemJSON struct {
	Type    string `json:"type"`
	ID      int64  `json:"id"`
	TS      string `json:"ts"`
	Machine string `json:"machine"`
	Harness string `json:"harness"`
	Title   string `json:"title"`
	NMsg    int    `json:"n_msg"`
	Cwd     string `json:"cwd"`
}

func (s *Server) handleTimeline(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	limit, err := limitOf(r, 200)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	day := s.now()
	if v := r.URL.Query().Get("date"); v != "" {
		d, err := time.ParseInLocation("2006-01-02", v, time.Local)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "date must be YYYY-MM-DD")
			return
		}
		day = d
	}
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
	to := from.AddDate(0, 0, 1)
	items, err := Timeline(ctx, s.DB, from.UTC().Format(tsLayout), to.UTC().Format(tsLayout), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := make([]timelineItemJSON, 0, len(items))
	for _, it := range items {
		out = append(out, timelineItemJSON{Type: "session", ID: it.ID, TS: it.TS, Machine: it.Machine,
			Harness: it.Harness, Title: it.Title, NMsg: it.NMsg, Cwd: it.Cwd})
	}
	writeJSON(w, struct {
		Date  string             `json:"date"`
		Items []timelineItemJSON `json:"items"`
	}{from.Format("2006-01-02"), out})
}

// machineJSON 是 /v1/machines 的一行。online 表示本进程上有 edge 连接且 40s 内有过 pong。
type machineJSON struct {
	Machine  string `json:"machine"`
	Sessions int    `json:"sessions"`
	Events   int    `json:"events"`
	LastSeen string `json:"last_seen"`
	Online   bool   `json:"online"`
}

func (s *Server) handleMachines(ctx context.Context, w http.ResponseWriter) {
	stats, err := Machines(ctx, s.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	now := s.now()
	out := make([]machineJSON, 0, len(stats))
	seen := map[string]bool{}
	for _, m := range stats {
		seen[m.Machine] = true
		out = append(out, machineJSON{Machine: m.Machine, Sessions: m.Sessions,
			Events: m.Events, LastSeen: m.LastSeen, Online: s.edges.online(m.Machine, now)})
	}
	// 刚上线、尚未传过数据的机器也要出现在列表里，否则看不到"连上但空"的状态。
	for _, m := range s.edges.machines() {
		if !seen[m] {
			out = append(out, machineJSON{Machine: m, Online: s.edges.online(m, now)})
		}
	}
	writeJSON(w, struct {
		Machines []machineJSON `json:"machines"`
	}{out})
}
