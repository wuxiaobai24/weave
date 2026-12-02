package weave

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// gateDDL 是闸门的表与索引，随 Init 一起建。
// 被审正文与段落批注分成两张表：正文是这一版不可变的证据，批注复用 wiki_comments。
const gateDDL = `
CREATE TABLE IF NOT EXISTS gates(
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  title TEXT NOT NULL,
  body TEXT NOT NULL,
  hash TEXT NOT NULL,
  status TEXT NOT NULL,
  author TEXT,
  created_at TEXT NOT NULL,
  decided_at TEXT,
  decided_by TEXT,
  note TEXT,
  session_id INTEGER,
  machine TEXT,
  ttl_seconds INTEGER DEFAULT 0);

CREATE INDEX IF NOT EXISTS idx_gates_status ON gates(status, created_at);
CREATE INDEX IF NOT EXISTS idx_gates_hash ON gates(hash);
`

// 闸门状态机：pending 只能走向这四种终态，且只能走一次。
const (
	GatePending   = "pending"
	GateApproved  = "approved"
	GateAnnotated = "annotated"
	GateDismissed = "dismissed"
	GateExpired   = "expired"
)

// 闸门种类：被审的是计划、文档还是改动。
const (
	GateKindPlan = "plan"
	GateKindDoc  = "doc"
	GateKindDiff = "diff"
)

// gateKindMax 与 gateTitleMax 是提交时的长度上限，防止把整份日志塞进标题。
const (
	gateKindMax  = 16
	gateTitleMax = 200
)

var (
	// ErrGateNotFound 表示 id 不存在。
	ErrGateNotFound = errors.New("闸门不存在")
	// ErrGateDecided 表示这条闸门已经被人决定过，状态不可回退。
	ErrGateDecided = errors.New("闸门已经决定了")
)

// Gate 是一条等待人审批的闸门。Hash 是 Body 的 sha256，记下「人批的是哪一版」。
type Gate struct {
	ID         int64  `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Body       string `json:"body,omitempty"`
	Hash       string `json:"hash"`
	Status     string `json:"status"`
	Author     string `json:"author,omitempty"`
	CreatedAt  string `json:"created_at"`
	DecidedAt  string `json:"decided_at,omitempty"`
	DecidedBy  string `json:"decided_by,omitempty"`
	Note       string `json:"note,omitempty"`
	SessionID  int64  `json:"session_id,omitempty"`
	Machine    string `json:"machine,omitempty"`
	TTLSeconds int64  `json:"ttl_seconds"`
	// Comments 只在 Show 与 wait 里填：一次把反馈交全。
	Comments []WikiComment `json:"comments,omitempty"`
}

// Decided 报告这条闸门是否已经离开 pending。
func (g Gate) Decided() bool { return g.Status != GatePending }

// ShortHash 是 hash 在界面上与 CLI 里的短形态，调用方靠它对上内容版本。
func (g Gate) ShortHash() string {
	if len(g.Hash) <= 8 {
		return g.Hash
	}
	return g.Hash[:8]
}

// GateCommentPath 是闸门批注在 wiki_comments.path 上的键。
// 批注表复用 wiki 那张，path 只是一个键，靠前缀与页面路径区分开。
func GateCommentPath(id int64) string { return "gate:" + fmt.Sprint(id) }

// GateStore 是闸门的入口，字段与其它 store 保持一致。
type GateStore struct {
	DB     *sql.DB
	Author string
	Now    func() time.Time
}

func (s *GateStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *GateStore) stamp() string { return s.now().UTC().Format(tsLayout) }

// author 取提交方：store 上绑定的优先，其次 $WEAVE_AUTHOR，最后按 agent:<machine>。
func (s *GateStore) author() string {
	if a := strings.TrimSpace(s.Author); a != "" {
		return a
	}
	if a := strings.TrimSpace(os.Getenv("WEAVE_AUTHOR")); a != "" {
		return a
	}
	return "agent:" + MachineID()
}

// Open 写入一条 pending 闸门。同一个 id 永不复用：人批的是哪一版由 hash 认定，
// agent 改了内容就再 open 一条，旧那条的决定仍然留档。
func (s *GateStore) Open(g Gate) (Gate, error) {
	if strings.TrimSpace(g.Body) == "" {
		return Gate{}, errors.New("闸门正文不能为空")
	}
	g.Kind = strings.TrimSpace(g.Kind)
	if g.Kind == "" {
		g.Kind = GateKindPlan
	}
	if len([]rune(g.Kind)) > gateKindMax {
		return Gate{}, fmt.Errorf("kind 过长，最多 %d 个字符", gateKindMax)
	}
	g.Title = strings.TrimSpace(g.Title)
	if g.Title == "" {
		g.Title = gateTitleOf(g.Body)
	}
	if len([]rune(g.Title)) > gateTitleMax {
		return Gate{}, fmt.Errorf("标题过长，最多 %d 个字符", gateTitleMax)
	}
	if g.TTLSeconds < 0 {
		return Gate{}, errors.New("ttl 不能是负数")
	}
	g.ID = 0
	g.Hash = GateHashOf(g.Body)
	g.Status = GatePending
	g.Author = s.author()
	g.CreatedAt = s.stamp()
	g.DecidedAt, g.DecidedBy, g.Note = "", "", ""
	if g.Machine == "" {
		g.Machine = MachineID()
	}
	res, err := s.DB.Exec(`INSERT INTO gates(kind,title,body,hash,status,author,created_at,
		session_id,machine,ttl_seconds) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		g.Kind, g.Title, g.Body, g.Hash, g.Status, g.Author, g.CreatedAt,
		nullableID(g.SessionID), g.Machine, g.TTLSeconds)
	if err != nil {
		return Gate{}, err
	}
	if g.ID, err = res.LastInsertId(); err != nil {
		return Gate{}, err
	}
	return g, nil
}

// GateHashOf 是被审内容的指纹：改一个字 hash 就变，对不上就说明人批的不是这一版。
func GateHashOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// gateTitleOf 从正文里挑一个标题：首个一级/二级标题，没有就取第一行非空文本。
func gateTitleOf(body string) string {
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		t = strings.TrimLeft(t, "#")
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		return QuoteOf(t)
	}
	return "未命名闸门"
}

// Get 按 id 取一条，不带批注。
func (s *GateStore) Get(id int64) (Gate, error) {
	g, err := scanGate(s.DB.QueryRow(selGate+` WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Gate{}, fmt.Errorf("%d: %w", id, ErrGateNotFound)
	}
	return g, err
}

// Show 取一条闸门与它的全部批注，供 CLI 与页面一次拿到完整反馈。
func (s *GateStore) Show(id int64) (Gate, error) {
	g, err := s.Get(id)
	if err != nil {
		return Gate{}, err
	}
	if g.Comments, err = s.Comments(id); err != nil {
		return Gate{}, err
	}
	return g, nil
}

// Comments 取闸门下的批注：已决的闸门要能追溯当时留下的每一条，所以连已解决的一起返回。
// 这里不复用 WikiCommentStore.List：那条路会把 path 归一成 <path>.md，而闸门的键
// 就是 gate:<id> 本身，归一后就与写入时的键对不上了。
func (s *GateStore) Comments(id int64) ([]WikiComment, error) {
	rows, err := s.DB.Query(selWikiComment+` WHERE path=? ORDER BY id`, GateCommentPath(id))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WikiComment{}
	for rows.Next() {
		c, err := scanWikiComment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddComment 给一段正文挂批注，走的就是 wiki 那张批注表。
// 只有 pending 的闸门能加：已决之后再补意见就与「人当时批的是哪一版」对不上了。
func (s *GateStore) AddComment(id int64, b WikiBlock, body string, parent int64) (WikiComment, error) {
	g, err := s.Get(id)
	if err != nil {
		return WikiComment{}, err
	}
	if g.Decided() {
		return WikiComment{}, fmt.Errorf("%d 已是 %s: %w", id, g.Status, ErrGateDecided)
	}
	if _, ok := gateBlockOf(g, b.Anchor); !ok {
		return WikiComment{}, fmt.Errorf("正文里没有锚点 %s", b.Anchor)
	}
	return (&WikiCommentStore{DB: s.DB, Author: s.Author, Now: s.Now}).Add(WikiComment{
		Path: GateCommentPath(id), Anchor: b.Anchor, Quote: b.Quote, Body: body, ParentID: parent,
	})
}

// gateBlockOf 按锚点在正文里查一段。
func gateBlockOf(g Gate, anchor string) (WikiBlock, bool) {
	for _, b := range wikiBlocks(wikiSourceOf(g.Body, g.Title)) {
		if b.Anchor == anchor {
			return b, true
		}
	}
	return WikiBlock{}, false
}

// Body 取正文与 hash，供渲染与版本比对。
func (s *GateStore) Body(id int64) (string, string, error) {
	var body, hash string
	err := s.DB.QueryRow(`SELECT body, hash FROM gates WHERE id=?`, id).Scan(&body, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("%d: %w", id, ErrGateNotFound)
	}
	return body, hash, err
}

// GateFilter 是 List 的过滤条件。Limit 为 0 时取 50，上限 500。
type GateFilter struct {
	Status string
	Limit  int
}

// List 按状态列闸门，时间倒序。正文不随列表返回：一份计划可能很长，列表只要元信息。
func (s *GateStore) List(f GateFilter) ([]Gate, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	f.Limit = min(f.Limit, 500)
	q := selGateList
	args := []any{}
	if f.Status != "" {
		q += ` WHERE status=?`
		args = append(args, f.Status)
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, f.Limit)
	rows, err := s.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Gate{}
	for rows.Next() {
		g, err := scanGate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// Decide 是人做决定的唯一入口：只有 pending 能被决定，重复决定返回 ErrGateDecided。
// 静默覆盖会把「人先批了、agent 又改口」这段历史抹掉，所以这里宁可报冲突。
func (s *GateStore) Decide(id int64, status, by, note string) (Gate, error) {
	switch status {
	case GateApproved, GateAnnotated, GateDismissed:
	case GatePending, GateExpired:
		return Gate{}, fmt.Errorf("不能把闸门置为 %q，这是系统自己写的状态", status)
	default:
		return Gate{}, fmt.Errorf("状态应是 %s|%s|%s，收到 %q",
			GateApproved, GateAnnotated, GateDismissed, status)
	}
	res, err := s.DB.Exec(`UPDATE gates SET status=?, decided_at=?, decided_by=?, note=?
		WHERE id=? AND status=?`,
		status, s.stamp(), strings.TrimSpace(by), strings.TrimSpace(note), id, GatePending)
	if err != nil {
		return Gate{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Gate{}, err
	}
	if n == 0 {
		g, err := s.Get(id)
		if err != nil {
			return Gate{}, err
		}
		if g.DecidedBy != "" {
			return g, fmt.Errorf("%d 已是 %s（%s 决定）: %w", id, g.Status, g.DecidedBy, ErrGateDecided)
		}
		return g, fmt.Errorf("%d 已是 %s: %w", id, g.Status, ErrGateDecided)
	}
	return s.Get(id)
}

// Expire 把超过 ttl 的 pending 转 expired，返回本次转了几条。
// ttl 在 open 时定死，之后改 ttl 不影响已开出的闸门，过期判定与 agent 的等待互不干扰。
// 时刻由调用方给：等待方按自己那一次的时钟判过期，不必把 store 的时钟换掉再查一次。
func (s *GateStore) Expire(now time.Time) (int, error) {
	rows, err := s.DB.Query(`SELECT id, created_at, ttl_seconds FROM gates WHERE status=?`, GatePending)
	if err != nil {
		return 0, err
	}
	var due []int64
	for rows.Next() {
		var (
			id      int64
			created string
			ttl     int64
		)
		if err := rows.Scan(&id, &created, &ttl); err != nil {
			rows.Close()
			return 0, err
		}
		if GateExpiredAt(created, ttl, now) {
			due = append(due, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	stamp := now.UTC().Format(tsLayout)
	n := 0
	for _, id := range due {
		res, err := s.DB.Exec(`UPDATE gates SET status=?, decided_at=? WHERE id=? AND status=?`,
			GateExpired, stamp, id, GatePending)
		if err != nil {
			return n, err
		}
		if rows, err := res.RowsAffected(); err == nil {
			n += int(rows)
		}
	}
	return n, nil
}

// GateExpiredAt 判断一条闸门在 now 时是否已过 ttl；ttl 为 0 表示不过期。
func GateExpiredAt(created string, ttl int64, now time.Time) bool {
	if ttl <= 0 {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return false
	}
	return !now.Before(t.Add(time.Duration(ttl) * time.Second))
}

// gateCols 是三个读取入口共用的列清单，顺序与 scanGate 对应。
const gateCols = `id, kind, title, body, hash, status,
	COALESCE(author,''), created_at, COALESCE(decided_at,''), COALESCE(decided_by,''),
	COALESCE(note,''), COALESCE(session_id,0), COALESCE(machine,''), COALESCE(ttl_seconds,0)`

// selGate 取全部列；selGateList 把正文换成空串，列表页不必搬运整份计划。
const selGate = `SELECT ` + gateCols + ` FROM gates`

const selGateList = `SELECT id, kind, title, '', hash, status,
	COALESCE(author,''), created_at, COALESCE(decided_at,''), COALESCE(decided_by,''),
	COALESCE(note,''), COALESCE(session_id,0), COALESCE(machine,''), COALESCE(ttl_seconds,0) FROM gates`

func scanGate(sc rowScanner) (Gate, error) {
	var g Gate
	err := sc.Scan(&g.ID, &g.Kind, &g.Title, &g.Body, &g.Hash, &g.Status, &g.Author,
		&g.CreatedAt, &g.DecidedAt, &g.DecidedBy, &g.Note, &g.SessionID, &g.Machine, &g.TTLSeconds)
	return g, err
}
