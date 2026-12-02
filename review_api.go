package weave

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// reviewAPIPath 从 /v1/reviews/{id}[/{action}] 里取出 id 与动作。
// id 是 rv-xxxx 这种形状，不含斜杠。
func reviewAPIPath(p string) (id, action string, ok bool) {
	rest, found := strings.CutPrefix(p, "/v1/reviews/")
	if !found || rest == "" {
		return "", "", false
	}
	id, action, _ = strings.Cut(rest, "/")
	if id == "" {
		return "", "", false
	}
	return id, action, true
}

// isReviewAPIWrite 报告这个路径是否会对评审产生写入。
func isReviewAPIWrite(p string) bool {
	if p == "/v1/reviews" {
		// 集合上的 POST 是开一条新评审。
		return true
	}
	_, act, ok := reviewAPIPath(p)
	if !ok {
		return false
	}
	switch act {
	case "comment", "submit", "reply", "done":
		return true
	}
	return false
}

// handleReviewAPI 分发 /v1/reviews 下的读写。
func (s *Server) handleReviewAPI(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case p == "/v1/reviews" || p == "/v1/reviews/":
		if r.Method == http.MethodPost {
			s.reviewAPIOpen(ctx, w, r)
			return
		}
		s.reviewAPIList(ctx, w, r)
	case strings.HasPrefix(p, "/v1/reviews/"):
		id, action, ok := reviewAPIPath(p)
		if !ok {
			writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+p)
			return
		}
		s.reviewAPIRoute(ctx, w, r, id, action)
	default:
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+p)
	}
}

// reviewAPIList 输出 /v1/reviews?status=draft：评审清单。
func (s *Server) reviewAPIList(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	items, err := s.reviews().List(status)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if items == nil {
		items = []ReviewInfo{}
	}
	writeJSON(w, struct {
		Total   int          `json:"total"`
		Reviews []ReviewInfo `json:"reviews"`
	}{len(items), items})
}

// reviewOpenBody 是开评审的请求体。
type reviewOpenBody struct {
	Repo  string `json:"repo"`
	Range string `json:"range"`
}

// reviewAPIOpen 对一段 diff 开评审线：POST /v1/reviews。
// 采集必须在 hub 所在的机器上做，所以 repo 必须是该机器上的绝对路径。
func (s *Server) reviewAPIOpen(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var b reviewOpenBody
	if !decodeJSON(w, r, &b) {
		return
	}
	st := s.reviews()
	st.GitDir = b.Repo
	rv, err := st.Open(b.Range)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeJSON(w, rv)
}

// reviewAPIRoute 按动作分发单条评审。
func (s *Server) reviewAPIRoute(ctx context.Context, w http.ResponseWriter, r *http.Request, id, action string) {
	switch action {
	case "":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "bad_request", "GET /v1/reviews/{id}")
			return
		}
		rv, err := s.reviews().Show(id)
		if err != nil {
			writeReviewError(w, id, err)
			return
		}
		writeJSON(w, rv)
	case "comment":
		s.reviewAPIComment(ctx, w, r, id)
	case "submit":
		s.reviewAPISubmit(ctx, w, r, id)
	case "reply":
		s.reviewAPIReply(ctx, w, r, id)
	case "done":
		s.reviewAPIDone(ctx, w, r, id)
	default:
		writeError(w, http.StatusNotFound, "not_found", "unknown action "+action)
	}
}

// reviewCommentBody 是加批注的请求体。
// disposition 取 blocking|suggested|nit|question，side 取 old|new。
type reviewCommentBody struct {
	Path        string `json:"path"`
	Side        string `json:"side"`
	Line        int    `json:"line"`
	Disposition string `json:"disposition"`
	Body        string `json:"body"`
}

// reviewAPIComment 在 diff 的某一行挂批注：POST /v1/reviews/{id}/comment。
func (s *Server) reviewAPIComment(ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "comment 只接受 POST")
		return
	}
	var b reviewCommentBody
	if !decodeJSON(w, r, &b) {
		return
	}
	c, err := s.reviews().AddComment(id, Comment{
		Path: b.Path, Side: b.Side, Line: b.Line, Disposition: b.Disposition, Body: b.Body,
	})
	if err != nil {
		writeReviewError(w, id, err)
		return
	}
	writeJSON(w, c)
}

// reviewSubmitBody 是提交结论的请求体。
type reviewSubmitBody struct {
	Verdict string `json:"verdict"`
	Summary string `json:"summary"`
}

// reviewAPISubmit 提交结论：POST /v1/reviews/{id}/submit。
func (s *Server) reviewAPISubmit(ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "submit 只接受 POST")
		return
	}
	var b reviewSubmitBody
	if !decodeJSON(w, r, &b) {
		return
	}
	rv, err := s.reviews().Submit(id, b.Verdict, b.Summary)
	if err != nil {
		writeReviewError(w, id, err)
		return
	}
	writeJSON(w, rv)
}

// reviewReplyBody 是回复某条批注的请求体。
type reviewReplyBody struct {
	Comment string `json:"comment"`
	Status  string `json:"status"`
	Note    string `json:"note"`
}

// reviewAPIReply 回复批注并改状态：POST /v1/reviews/{id}/reply。
func (s *Server) reviewAPIReply(ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "reply 只接受 POST")
		return
	}
	var b reviewReplyBody
	if !decodeJSON(w, r, &b) {
		return
	}
	rv, err := s.reviews().Reply(id, b.Comment, b.Status, b.Note)
	if err != nil {
		writeReviewError(w, id, err)
		return
	}
	writeJSON(w, rv)
}

// reviewAPIDone 收尾一条评审：POST /v1/reviews/{id}/done。
func (s *Server) reviewAPIDone(ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "done 只接受 POST")
		return
	}
	rv, err := s.reviews().Done(id)
	if err != nil {
		var open *OpenCommentsError
		if errors.As(err, &open) {
			writeJSON(w, struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
				OpenComments int `json:"open_comments"`
			}{OpenComments: open.Count})
			return
		}
		writeReviewError(w, id, err)
		return
	}
	writeJSON(w, rv)
}

// writeReviewError 把评审操作的失败翻成 /v1 的错误信封。
func writeReviewError(w http.ResponseWriter, id string, err error) {
	msg := err.Error()
	// Show 对不存在的 id 返回带 404 语义的包装；文案里带 id 的前缀就是这种。
	if strings.Contains(msg, "not found") || strings.Contains(msg, "不存在") {
		writeError(w, http.StatusNotFound, "not_found", msg)
		return
	}
	writeError(w, http.StatusBadRequest, "bad_request", msg)
}
