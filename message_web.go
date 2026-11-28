package weave

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// inboxURLPrefix 是收件箱在 Web 上的前缀。
const inboxURLPrefix = "/inbox"

// inboxPath 解析 /inbox 与 /inbox/{id}/{read|reply}。
func inboxPath(p string) (id int64, action string, ok bool) {
	if p != inboxURLPrefix && !strings.HasPrefix(p, inboxURLPrefix+"/") {
		return 0, "", false
	}
	rest := strings.Trim(strings.TrimPrefix(p, inboxURLPrefix), "/")
	if rest == "" {
		return 0, "", false
	}
	ids, act, found := strings.Cut(rest, "/")
	if !found {
		return 0, "", false
	}
	n, err := strconv.ParseInt(ids, 10, 64)
	if err != nil || n <= 0 {
		return 0, "", false
	}
	switch act {
	case "read", "reply":
		return n, act, true
	}
	return 0, "", false
}

// isInboxAction 判断 POST 是否打在这两个写入口上。
func isInboxAction(p string) bool {
	_, _, ok := inboxPath(p)
	return ok
}

// messages 返回绑定当前库的 MessageStore。
func (s *Server) messages() *MessageStore {
	return &MessageStore{DB: s.DB, Author: SenderHuman, Now: s.Now}
}

// inboxCard 是收件箱里的一张卡片。
type inboxCard struct {
	ID         int64
	Sender     string
	Body       string
	Kind       string
	RefPage    string
	RefSession int64
	Reply      string
	When       string
	Read       bool
}

// inboxCardOf 把一条消息转成卡片；now 用于算相对时间。
func inboxCardOf(m Message, now time.Time) inboxCard {
	return inboxCard{ID: m.ID, Sender: m.Sender, Body: m.Body, Kind: m.Kind,
		RefPage: m.RefPage, RefSession: m.RefSession, Reply: m.Reply,
		When: fmtAgo(m.CreatedAt, now), Read: !m.Unread()}
}

// fmtAgo 把库里时间渲染成「刚刚 / N 分钟前 / N 小时前 / N 天前」，过久就退回绝对时间。
func fmtAgo(ts string, now time.Time) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		if t, err = time.Parse("2006-01-02T15:04:05.999999999", ts); err != nil {
			return fmtTS(ts)
		}
	}
	d := now.Sub(t)
	switch {
	case d < 0:
		return fmtTS(ts)
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " 分钟前"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + " 小时前"
	case d < 30*24*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + " 天前"
	}
	return fmtTS(ts)
}

// inboxCardRead 是已读区的一行：不展示正文，只留元信息与回复。
type inboxCardRead struct {
	ID         int64
	Sender     string
	Kind       string
	When       string
	Reply      string
	RefPage    string
	RefSession int64
}

// inboxPage 是 /inbox 页面。
type inboxPage struct {
	pageCommon
	Action []inboxCard
	Note   []inboxCard
	Read   []inboxCardRead
	Error  string
}

// handleWebInbox 渲染 `/inbox`：需要你（未读 action）+ 通知（未读 note）+ 已读折叠区。
func (s *Server) handleWebInbox(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	action, note, read, err := s.messages().Inbox()
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	s.renderInbox(ctx, w, r, action, note, read, http.StatusOK, "")
}

// renderInbox 把两个分组渲染出来。
func (s *Server) renderInbox(ctx context.Context, w http.ResponseWriter, r *http.Request,
	action, note, read []Message, code int, msg string) {
	now := s.now()
	p := inboxPage{pageCommon: s.common(ctx, r, "inbox"), Error: msg}
	for _, m := range action {
		p.Action = append(p.Action, inboxCardOf(m, now))
	}
	for _, m := range note {
		p.Note = append(p.Note, inboxCardOf(m, now))
	}
	for _, m := range read {
		p.Read = append(p.Read, inboxCardRead{ID: m.ID, Sender: m.Sender, Kind: m.Kind,
			When: fmtAgo(m.CreatedAt, now), Reply: m.Reply, RefPage: m.RefPage,
			RefSession: m.RefSession})
	}
	s.render(w, code, webTmplInbox, p)
}

// handleInboxRead 标记已读后回到 /inbox。
func (s *Server) handleInboxRead(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	if err := s.messages().Read(id); err != nil {
		s.renderInboxError(ctx, w, r, err)
		return
	}
	http.Redirect(w, r, inboxURLPrefix, http.StatusFound)
}

// handleInboxReply 写入人的回复并标记已读。
func (s *Server) handleInboxReply(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	if err := r.ParseForm(); err != nil {
		s.renderInboxError(ctx, w, r, errors.New("表单格式不正确"))
		return
	}
	if err := s.messages().Reply(id, r.PostFormValue("reply")); err != nil {
		s.renderInboxError(ctx, w, r, err)
		return
	}
	http.Redirect(w, r, inboxURLPrefix, http.StatusFound)
}

// renderInboxError 在校验失败时重渲染整页并显示原因，状态码 400。
func (s *Server) renderInboxError(ctx context.Context, w http.ResponseWriter, r *http.Request, err error) {
	code := http.StatusBadRequest
	if errors.Is(err, ErrMessageNotFound) {
		code = http.StatusNotFound
	}
	action, note, read, lerr := s.messages().Inbox()
	if lerr != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, lerr.Error())
		return
	}
	s.renderInbox(ctx, w, r, action, note, read, code, err.Error())
}

// handleWebInboxAny 分发 /inbox 与 /inbox/{id}/{read|reply}。
func (s *Server) handleWebInboxAny(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == inboxURLPrefix {
		if r.Method == http.MethodPost {
			s.renderError(ctx, w, http.StatusMethodNotAllowed, "这个地址只接受 GET")
			return
		}
		s.handleWebInbox(ctx, w, r)
		return
	}
	id, action, ok := inboxPath(r.URL.Path)
	if !ok {
		s.renderError(ctx, w, http.StatusNotFound, "没有这个页面")
		return
	}
	if r.Method != http.MethodPost {
		s.renderError(ctx, w, http.StatusMethodNotAllowed, "这个地址只接受 POST")
		return
	}
	switch action {
	case "read":
		s.handleInboxRead(ctx, w, r, id)
	case "reply":
		s.handleInboxReply(ctx, w, r, id)
	}
}
