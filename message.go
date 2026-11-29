package weave

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 消息的两类：note 是通知，action 是需要人动手。
const (
	KindNote   = "note"
	KindAction = "action"
)

// SenderHuman 是人回复时的发送方标识。
const SenderHuman = "human"

// ErrMessageNotFound 表示消息 id 不存在。
var ErrMessageNotFound = errors.New("message not found")

// Message 是 messages 表的一行。
type Message struct {
	ID         int64  `json:"id"`
	Sender     string `json:"sender"`
	Body       string `json:"body"`
	Kind       string `json:"kind"`
	RefPage    string `json:"ref_page,omitempty"`
	RefSession int64  `json:"ref_session,omitempty"`
	Reply      string `json:"reply,omitempty"`
	RepliedAt  string `json:"replied_at,omitempty"`
	CreatedAt  string `json:"created_at"`
	ReadAt     string `json:"read_at,omitempty"`
}

// Unread 报告这条消息是否还没被读过。
func (m Message) Unread() bool { return m.ReadAt == "" }

// MessageStore 是 message 通道的入口。Author 是发送方标识。
type MessageStore struct {
	DB     *sql.DB
	Author string
	Now    func() time.Time
}

func (s *MessageStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *MessageStore) author() string {
	if s.Author != "" {
		return s.Author
	}
	return SenderHuman
}

// ValidKind 报告 kind 是否取 note / action。
func ValidKind(k string) bool { return k == KindNote || k == KindAction }

// Send 写入一条消息。kind 为空时按 note 处理。
func (s *MessageStore) Send(m Message) (Message, error) {
	if strings.TrimSpace(m.Body) == "" {
		return Message{}, errors.New("消息正文不能为空")
	}
	if m.Kind == "" {
		m.Kind = KindNote
	}
	if !ValidKind(m.Kind) {
		return Message{}, fmt.Errorf("kind 只能是 note 或 action，收到 %q", m.Kind)
	}
	if m.RefSession < 0 {
		return Message{}, errors.New("ref_session 必须是非负整数")
	}
	m.Sender = s.author()
	m.CreatedAt = s.now().UTC().Format(tsLayout)
	res, err := s.DB.Exec(`INSERT INTO messages(sender, body, kind, ref_page, ref_session, created_at)
		VALUES(?, ?, ?, ?, ?, ?)`,
		m.Sender, m.Body, m.Kind, m.RefPage, m.RefSession, m.CreatedAt)
	if err != nil {
		return Message{}, err
	}
	if m.ID, err = res.LastInsertId(); err != nil {
		return Message{}, err
	}
	return m, nil
}

// MessageFilter 是 ls 的筛选条件；零值表示不限。
type MessageFilter struct {
	Kind   string
	Unread bool
	Limit  int
}

// List 按创建时间倒序返回消息。
func (s *MessageStore) List(f MessageFilter) ([]Message, error) {
	where := []string{}
	args := []any{}
	if f.Kind != "" {
		if !ValidKind(f.Kind) {
			return nil, fmt.Errorf("kind 只能是 note 或 action，收到 %q", f.Kind)
		}
		where = append(where, "kind=?")
		args = append(args, f.Kind)
	}
	if f.Unread {
		where = append(where, "read_at IS NULL")
	}
	q := `SELECT id, sender, body, kind, ref_page, ref_session, reply, replied_at, created_at, read_at
		FROM messages`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY created_at DESC, id DESC"
	if f.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}
	rows, err := s.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Inbox 是 /inbox 页面需要的分组：未读 action、未读 note，以及已读列表。
func (s *MessageStore) Inbox() (action, note, read []Message, err error) {
	items, err := s.List(MessageFilter{})
	if err != nil {
		return nil, nil, nil, err
	}
	for _, m := range items {
		if !m.Unread() {
			read = append(read, m)
			continue
		}
		if m.Kind == KindAction {
			action = append(action, m)
		} else {
			note = append(note, m)
		}
	}
	return action, note, read, nil
}

// Count 数一遍满足筛选条件的消息条数（不分页）。
func (s *MessageStore) Count(f MessageFilter) int {
	where := []string{}
	args := []any{}
	if f.Kind != "" {
		where = append(where, "kind=?")
		args = append(args, f.Kind)
	}
	if f.Unread {
		where = append(where, "read_at IS NULL")
	}
	q := `SELECT COUNT(*) FROM messages`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	var n int
	if err := s.DB.QueryRow(q, args...).Scan(&n); err != nil {
		return 0
	}
	return n
}

// CountUnread 数一遍未读消息，导航角标与 /v1/messages 的 total 都用它。
func (s *MessageStore) CountUnread() int { return s.Count(MessageFilter{Unread: true}) }

// Read 标记一条消息已读；已读过的保留首次时间。
func (s *MessageStore) Read(id int64) error {
	res, err := s.DB.Exec(`UPDATE messages SET read_at=COALESCE(read_at, ?) WHERE id=?`,
		s.now().UTC().Format(tsLayout), id)
	if err != nil {
		return err
	}
	return mustAffect(res, id)
}

// Reply 写入人的回复并同时标记已读。
func (s *MessageStore) Reply(id int64, reply string) error {
	reply = strings.TrimSpace(reply)
	if reply == "" {
		return errors.New("回复不能为空")
	}
	now := s.now().UTC().Format(tsLayout)
	res, err := s.DB.Exec(`UPDATE messages
		SET reply=?, replied_at=COALESCE(replied_at, ?), read_at=COALESCE(read_at, ?)
		WHERE id=?`, reply, now, now, id)
	if err != nil {
		return err
	}
	return mustAffect(res, id)
}

// mustAffect 在 UPDATE 没命中行时报 not found。
func mustAffect(res sql.Result, id int64) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: %d", ErrMessageNotFound, id)
	}
	return nil
}

// scanMessage 读一行 messages。
func scanMessage(r rowScanner) (Message, error) {
	var m Message
	var refPage, reply, repliedAt, readAt sql.NullString
	if err := r.Scan(&m.ID, &m.Sender, &m.Body, &m.Kind, &refPage, &m.RefSession,
		&reply, &repliedAt, &m.CreatedAt, &readAt); err != nil {
		return Message{}, err
	}
	m.RefPage, m.Reply, m.RepliedAt, m.ReadAt = refPage.String, reply.String,
		repliedAt.String, readAt.String
	return m, nil
}
