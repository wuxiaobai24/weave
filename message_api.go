package weave

import (
	"net/http"
	"strconv"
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
