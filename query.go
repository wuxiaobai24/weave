package weave

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// HarnessStat 是 stats 命令按 harness 的汇总行。
type HarnessStat struct {
	Harness  string
	Sessions int
	Events   int
	Chars    int64
	First    string
	Last     string
}

// Hit 是一条检索命中。
type Hit struct {
	SID     int64  `json:"id"`
	Seq     int    `json:"seq"`
	TS      string `json:"ts"`
	Machine string `json:"machine"`
	Harness string `json:"harness"`
	Title   string `json:"title"`
	Role    string `json:"role"`
	Kind    string `json:"kind"`
	Tool    string `json:"tool,omitempty"`
	Line    int    `json:"line"`
	Text    string `json:"text"`
	Path    string `json:"src"`
}

// Stats 汇总每个 harness 的会话数、事件数、字符数与时间跨度。
func Stats(db *sql.DB) ([]HarnessStat, Totals, error) {
	var out []HarnessStat
	rows, err := db.Query(`SELECT s.harness, COUNT(DISTINCT s.id), COUNT(e.rowid),
			COALESCE(SUM(LENGTH(e.text)),0), COALESCE(MIN(s.started_at),''), COALESCE(MAX(s.ended_at),'')
		FROM sessions s LEFT JOIN events e ON e.sid=s.id
		GROUP BY s.harness ORDER BY 3 DESC`)
	if err != nil {
		return nil, Totals{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var h HarnessStat
		if err := rows.Scan(&h.Harness, &h.Sessions, &h.Events, &h.Chars, &h.First, &h.Last); err != nil {
			return nil, Totals{}, err
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, Totals{}, err
	}
	var t Totals
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(n_msg),0) FROM sessions`).Scan(&t.Sessions, &t.Events); err != nil {
		return nil, Totals{}, err
	}
	return out, t, nil
}

// Totals 是全局合计。
type Totals struct {
	Sessions int
	Events   int
}

// SearchOpts 是检索条件。
type SearchOpts struct {
	Query   string
	Limit   int
	Offset  int
	Machine string
	Harness string
	Kind    string
	Since   string // 已归一成 tsLayout 的 UTC 下界，空表示不限
}

// buildSearch 拼出 Search / SearchTotal 共用的 FROM ... WHERE 与参数。
func buildSearch(o SearchOpts) (string, []any) {
	var (
		sb   strings.Builder
		args []any
	)
	if runeLen(o.Query) >= 3 {
		sb.WriteString(`FROM events_fts f JOIN events e ON e.rowid=f.rowid JOIN sessions s ON s.id=e.sid
			WHERE events_fts MATCH ?`)
		args = append(args, ftsQuery(o.Query))
	} else {
		sb.WriteString(`FROM events e JOIN sessions s ON s.id=e.sid
			WHERE e.text LIKE ?`)
		args = append(args, "%"+o.Query+"%")
	}
	if o.Machine != "" {
		sb.WriteString(" AND s.machine=?")
		args = append(args, o.Machine)
	}
	if o.Harness != "" {
		sb.WriteString(" AND s.harness=?")
		args = append(args, o.Harness)
	}
	if o.Kind != "" {
		sb.WriteString(" AND e.kind=?")
		args = append(args, o.Kind)
	}
	if o.Since != "" {
		sb.WriteString(" AND e.ts >= ?")
		args = append(args, o.Since)
	}
	return sb.String(), args
}

// Search 走 FTS5 trigram；query 短于 3 个字符时 trigram 无法切分，退化成 LIKE。
func Search(db *sql.DB, o SearchOpts) ([]Hit, error) {
	return SearchContext(context.Background(), db, o)
}

// SearchContext 是带取消语义的 Search，HTTP 层用它保证请求超时真正生效。
func SearchContext(ctx context.Context, db *sql.DB, o SearchOpts) ([]Hit, error) {
	from, args := buildSearch(o)
	sb := strings.Builder{}
	sb.WriteString(`SELECT s.id, e.seq, COALESCE(e.ts,''), s.machine, s.harness,
		COALESCE(s.title,''), e.role, e.kind, COALESCE(e.tool,''), COALESCE(e.line,0),
		e.text, COALESCE(s.src_path,'') `)
	sb.WriteString(from)
	sb.WriteString(" ORDER BY e.ts DESC, s.id, e.seq LIMIT ? OFFSET ?")
	args = append(args, o.Limit, o.Offset)

	rows, err := db.QueryContext(ctx, sb.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.SID, &h.Seq, &h.TS, &h.Machine, &h.Harness, &h.Title,
			&h.Role, &h.Kind, &h.Tool, &h.Line, &h.Text, &h.Path); err != nil {
			return nil, err
		}
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

// ftsQuery 把用户输入包成一个 trigram 短语，避免特殊字符被当成 FTS 语法。
func ftsQuery(q string) string {
	return `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
}

// Context 是 show 的输出：命中事件与前后各 radius 条。
type Context struct {
	Session Session
	Events  []Event
	HitSeq  int
}

// Session 是 sessions 表的一行。
type Session struct {
	ID        int64
	Machine   string
	Harness   string
	NativeID  string
	Title     string
	Cwd       string
	Model     string
	StartedAt string
	EndedAt   string
	NMsg      int
	SrcPath   string
}

// Show 取 <id>:<seq> 前后 radius 条事件。
func Show(db *sql.DB, id int64, seq, radius int) (Context, error) {
	var c Context
	err := db.QueryRow(`SELECT id, machine, harness, COALESCE(native_id,''), COALESCE(title,''),
			COALESCE(cwd,''), COALESCE(model,''), COALESCE(started_at,''), COALESCE(ended_at,''),
			COALESCE(n_msg,0), COALESCE(src_path,'')
		FROM sessions WHERE id=?`, id).Scan(&c.Session.ID, &c.Session.Machine, &c.Session.Harness,
		&c.Session.NativeID, &c.Session.Title, &c.Session.Cwd, &c.Session.Model,
		&c.Session.StartedAt, &c.Session.EndedAt, &c.Session.NMsg, &c.Session.SrcPath)
	if err == sql.ErrNoRows {
		return c, fmt.Errorf("会话 %d 不存在", id)
	}
	if err != nil {
		return c, err
	}
	rows, err := db.Query(`SELECT seq, COALESCE(ts,''), role, kind, text, COALESCE(tool,''), COALESCE(line,0)
		FROM events WHERE sid=? AND seq BETWEEN ? AND ? ORDER BY seq`, id, seq-radius, seq+radius)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Seq, &e.TS, &e.Role, &e.Kind, &e.Text, &e.Tool, &e.Line); err != nil {
			return c, err
		}
		c.Events = append(c.Events, e)
	}
	c.HitSeq = seq
	return c, rows.Err()
}

// runeLen 数 UTF-8 字符个数。
func runeLen(s string) int {
	n := 0
	for range s {
		n++
	}
	return n
}

// Snippet 围绕命中位置截取一段摘要。
func Snippet(text, q string, width int) string {
	if width <= 0 {
		width = 110
	}
	runes := []rune(text)
	lowRunes := []rune(strings.ToLower(text))
	qr := []rune(strings.ToLower(q))
	i := indexRunes(lowRunes, qr)
	if i < 0 {
		i = 0
	}
	a := i - width
	if a < 0 {
		a = 0
	}
	b := i + len(qr) + width
	if b > len(runes) {
		b = len(runes)
	}
	s := squeeze(string(runes[a:b]))
	if a > 0 {
		s = "…" + s
	}
	if b < len(runes) {
		s += "…"
	}
	return s
}

// indexRunes 在 hay 里找 needle 的字符下标。
func indexRunes(hay, needle []rune) int {
	if len(needle) == 0 {
		return -1
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		ok := true
		for j := range needle {
			if hay[i+j] != needle[j] {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return -1
}

// Count 返回库内事件总数与会话总数。
func Count(db *sql.DB) (int, int, error) {
	ev, ss, err := CountContext(context.Background(), db)
	return ev, ss, err
}

// CountContext 是带取消语义的 Count。
func CountContext(ctx context.Context, db *sql.DB) (int, int, error) {
	var ev, ss int
	err := db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM events), (SELECT COUNT(*) FROM sessions)`).Scan(&ev, &ss)
	return ev, ss, err
}

// SourceNames 按固定顺序返回 5 种 harness 名。
func SourceNames() []string {
	out := make([]string, 0, len(Sources))
	for _, s := range Sources {
		out = append(out, s.Harness)
	}
	return out
}

// FormatTS 供 CLI 渲染时间。
func FormatTS(v string) string { return fmtTS(v) }
