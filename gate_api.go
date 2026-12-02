package weave

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// gateAPIPath 从 /v1/gates/{id}[/{action}] 里取出 id 与动作。
func gateAPIPath(p string) (id int64, action string, ok bool) {
	rest, found := strings.CutPrefix(p, "/v1/gates/")
	if !found || rest == "" {
		return 0, "", false
	}
	head, act, _ := strings.Cut(rest, "/")
	n, err := strconv.ParseInt(head, 10, 64)
	if err != nil || n <= 0 {
		return 0, "", false
	}
	return n, act, true
}

// isGateAPIWrite 报告这个路径是否会对闸门产生写入。
func isGateAPIWrite(p string) bool {
	if p == "/v1/gates" {
		// 集合上的 POST 是开一条新闸门。
		return true
	}
	_, act, ok := gateAPIPath(p)
	if !ok {
		return false
	}
	return act == "decide" || act == "comment"
}

// handleGateAPI 分发 /v1/gates 下的读写。
func (s *Server) handleGateAPI(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case p == "/v1/gates" || p == "/v1/gates/":
		if r.Method == http.MethodPost {
			s.gateAPIOpen(ctx, w, r)
			return
		}
		s.gateAPIList(ctx, w, r)
	case strings.HasPrefix(p, "/v1/gates/"):
		id, action, ok := gateAPIPath(p)
		if !ok {
			writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+p)
			return
		}
		s.gateAPIRoute(ctx, w, r, id, action)
	default:
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+p)
	}
}

// gateAPIList 输出 /v1/gates?status=pending&limit=50：闸门清单。
// 列表不返回正文（一份计划可能很长），要看正文取单条。
func (s *Server) gateAPIList(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if status != "" && !validGateStatus(status) {
		writeError(w, http.StatusBadRequest, "bad_request",
			"status 应是 pending|approved|annotated|dismissed|expired")
		return
	}
	limit, err := limitOf(r, 50)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	list, err := s.gates().List(GateFilter{Status: status, Limit: limit})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []Gate{}
	}
	writeJSON(w, struct {
		Total int    `json:"total"`
		Gates []Gate `json:"gates"`
	}{len(list), list})
}

// gateOpenBody 是开闸门的请求体。
// title 为空时从正文的首个标题取；kind 缺省 plan。
type gateOpenBody struct {
	Body       string `json:"body"`
	Title      string `json:"title"`
	Kind       string `json:"kind"`
	TTLSeconds int64  `json:"ttl_seconds"`
	SessionID  int64  `json:"session_id"`
}

// gateAPIOpen 提交一份等人决定的计划或文档：POST /v1/gates。
func (s *Server) gateAPIOpen(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var b gateOpenBody
	if !decodeJSON(w, r, &b) {
		return
	}
	st := s.gates()
	st.Author = AuthorOf(r)
	g, err := st.Open(Gate{
		Body: b.Body, Title: b.Title, Kind: b.Kind, TTLSeconds: b.TTLSeconds, SessionID: b.SessionID,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeJSON(w, g)
}

// gateAPIRoute 按动作分发单条闸门。
func (s *Server) gateAPIRoute(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64, action string) {
	switch action {
	case "":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "bad_request", "GET /v1/gates/{id}")
			return
		}
		g, err := s.gates().Show(id)
		if err != nil {
			writeGateError(w, id, err)
			return
		}
		writeJSON(w, g)
	case "decide":
		s.gateAPIDecide(ctx, w, r, id)
	case "comment":
		s.gateAPIComment(ctx, w, r, id)
	case "wait":
		s.gateAPIWait(ctx, w, r, id)
	default:
		writeError(w, http.StatusNotFound, "not_found", "unknown action "+action)
	}
}

// gateWait 是 agent 侧阻塞等人的那个动作，语义与 CLI 的 `gate wait` 一致：
// 还在 pending 就 202（附 Retry-After），已决就 200 带上决定、附言与逐段批注。
//
// 这里刻意做成「查一次」而不是「挂起等」：HTTP 连接不该被一个可能几十分钟的
// 人工决定占着，长连接还会被中间代理掐断。客户端按 Retry-After 轮询即可。
func (s *Server) gateAPIWait(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "wait 只接受 GET")
		return
	}
	st := s.gates()
	g, err := st.Show(id)
	if err != nil {
		writeGateError(w, id, err)
		return
	}
	// 顺手把过期的 pending 翻成 expired，否则一条没人管的闸门会永远等下去。
	if g.Status == GatePending && GateExpiredAt(g.CreatedAt, g.TTLSeconds, s.now()) {
		if _, err := st.Expire(s.now()); err == nil {
			g, err = st.Show(id)
			if err != nil {
				writeGateError(w, id, err)
				return
			}
		}
	}
	if g.Status == GatePending {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, struct {
			Decision string `json:"decision"`
			Gate     Gate   `json:"gate"`
		}{string(GatePending), g})
		return
	}
	writeJSON(w, struct {
		Decision string `json:"decision"`
		Gate     Gate   `json:"gate"`
	}{g.Status, g})
}

// gateDecideBody 是做决定的请求体。status 取 approved|annotated|dismissed。
type gateDecideBody struct {
	Status string `json:"status"`
	Note   string `json:"note"`
}

// gateAPIDecide 在 API 上做决定：POST /v1/gates/{id}/decide。
// 只有 pending 能被决定；重复决定返回 409，不静默覆盖。
func (s *Server) gateAPIDecide(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "decide 只接受 POST")
		return
	}
	var b gateDecideBody
	if !decodeJSON(w, r, &b) {
		return
	}
	by := AuthorOf(r)
	if by == "" {
		by = SenderHuman
	}
	g, err := s.gates().Decide(id, b.Status, by, b.Note)
	if err != nil {
		if errors.Is(err, ErrGateDecided) {
			writeError(w, http.StatusConflict, "conflict", err.Error())
			return
		}
		writeGateError(w, id, err)
		return
	}
	// Decide 只回元信息；决定与批注是同一件事的两半，一次交全。
	if full, err := s.gates().Show(id); err == nil {
		g = full
	}
	writeJSON(w, g)
}

// gateCommentBody 是给闸门正文段落留批注的请求体。
type gateCommentBody struct {
	Anchor string `json:"anchor"`
	Quote  string `json:"quote"`
	Body   string `json:"body"`
	Parent int64  `json:"parent"`
}

// gateAPIComment 给闸门正文的一段挂批注：POST /v1/gates/{id}/comment。
func (s *Server) gateAPIComment(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "comment 只接受 POST")
		return
	}
	var b gateCommentBody
	if !decodeJSON(w, r, &b) {
		return
	}
	st := s.gates()
	st.Author = AuthorOf(r)
	block, err := s.gateResolveBlock(id, b.Anchor, b.Quote)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	c, err := st.AddComment(id, block, b.Body, b.Parent)
	if err != nil {
		if errors.Is(err, ErrGateDecided) {
			writeError(w, http.StatusConflict, "conflict", err.Error())
			return
		}
		writeGateError(w, id, err)
		return
	}
	writeJSON(w, c)
}

// gateResolveBlock 把 anchor 或 quote 解析成闸门正文里的一个块。
func (s *Server) gateResolveBlock(id int64, anchor, quote string) (WikiBlock, error) {
	g, err := s.gates().Get(id)
	if err != nil {
		return WikiBlock{}, err
	}
	if a := strings.TrimSpace(anchor); a != "" {
		if b, ok := gateBlockOf(g, a); ok {
			return b, nil
		}
		return WikiBlock{}, errors.New("正文里没有锚点 " + a)
	}
	q := strings.TrimSpace(quote)
	if q == "" {
		return WikiBlock{}, errors.New("必须给 quote（段落开头若干字）或 anchor")
	}
	hits := MatchQuote(wikiBlocks(wikiSourceOf(g.Body, g.Title)), q)
	switch len(hits) {
	case 0:
		return WikiBlock{}, errors.New("没有段落以 " + q + " 开头")
	case 1:
		return hits[0], nil
	}
	return WikiBlock{}, errors.New("quote 匹配到多个段落，改用 anchor 指定")
}

// writeGateError 把闸门操作的失败翻成 /v1 的错误信封。
func writeGateError(w http.ResponseWriter, id int64, err error) {
	if errors.Is(err, ErrGateNotFound) {
		writeError(w, http.StatusNotFound, "not_found",
			"gate "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	writeError(w, http.StatusBadRequest, "bad_request", err.Error())
}
