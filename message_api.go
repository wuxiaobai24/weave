package weave

import (
	"net/http"
	"strconv"
	"strings"
)

// handleMessagesAPI 输出 /v1/messages：`?unread=1` 只看未读，`?kind=` 限定 note/action，
// `?limit=` 限条数。信封是 {"total":N,"messages":[...]}，total 是满足条件（不受 limit）的条数。
func (s *Server) handleMessagesAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var f MessageFilter
	if v := q.Get("unread"); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "unread 只能是 0/1 或 true/false")
			return
		}
		f.Unread = on
	}
	if kind := q.Get("kind"); kind != "" {
		if !ValidKind(kind) {
			writeError(w, http.StatusBadRequest, "bad_request", "kind 只能是 note 或 action")
			return
		}
		f.Kind = kind
	}
	limit, err := limitOf(r, 50)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	st := s.messages()
	total := st.Count(f)
	f.Limit = limit
	items, err := st.List(f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if items == nil {
		items = []Message{}
	}
	writeJSON(w, messagesEnvelope{Total: total, Messages: items})
}

// messagesEnvelope 是 /v1/messages 的响应形状。
type messagesEnvelope struct {
	Total    int       `json:"total"`
	Messages []Message `json:"messages"`
}

// messageSendBody 是发消息的请求体。
// sender 不从请求体取：发送方由 token 决定，见 AuthorOf。
type messageSendBody struct {
	Body       string `json:"body"`
	Kind       string `json:"kind"`
	RefPage    string `json:"ref_page"`
	RefSession int64  `json:"ref_session"`
}

// handleMessageAPISend 收一条 agent → 人的消息：POST /v1/messages。
// 与 CLI 的 `weave send` 同义；Webhook 是 CLI 侧的本地配置，不在 hub 上触发。
func (s *Server) handleMessageAPISend(w http.ResponseWriter, r *http.Request) {
	var b messageSendBody
	if !decodeJSON(w, r, &b) {
		return
	}
	if strings.TrimSpace(b.Body) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "body 不能为空")
		return
	}
	kind := b.Kind
	if kind == "" {
		kind = KindNote
	}
	if !ValidKind(kind) {
		writeError(w, http.StatusBadRequest, "bad_request", "kind 只能是 note 或 action")
		return
	}
	st := s.messages()
	if a := AuthorOf(r); a != "" {
		st.Author = a
	}
	m, err := st.Send(Message{Body: b.Body, Kind: kind, RefPage: b.RefPage, RefSession: b.RefSession})
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, m)
}

// isMessageAPIWrite 报告这个路径是否会对消息产生写入。
func isMessageAPIWrite(p string) bool {
	return p == "/v1/messages/read" || p == "/v1/messages/reply"
}

// handleMessageAPIWrite 分发两条写端点：标记已读与回复。
// 两者都只改一条消息，不产生新行，所以不需要 accept 之类的语义。
func (s *Server) handleMessageAPIWrite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", r.URL.Path+" 只接受 POST")
		return
	}
	var b struct {
		ID    int64  `json:"id"`
		Reply string `json:"reply"`
	}
	if !decodeJSON(w, r, &b) {
		return
	}
	if b.ID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "id 必须是正整数")
		return
	}
	st := s.messages()
	var err error
	if r.URL.Path == "/v1/messages/reply" {
		err = st.Reply(b.ID, b.Reply)
	} else {
		err = st.Read(b.ID)
	}
	if err != nil {
		// 没命中行时 store 返回带 id 的「不存在」；统一按 404 回。
		if strings.Contains(err.Error(), "不存在") || strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeJSON(w, struct {
		OK bool  `json:"ok"`
		ID int64 `json:"id"`
	}{true, b.ID})
}
