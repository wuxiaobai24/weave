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

// SortRecent 是「按时间倒序」的排序值；SearchOpts.Sort 留空表示按相关性排。
const SortRecent = "recent"

// SearchOpts 是检索条件。
type SearchOpts struct {
	Query   string
	Limit   int
	Offset  int
	Machine string
	Harness string
	Kind    string
	Since   string // 已归一成 tsLayout 的 UTC 下界，空表示不限
	Sort    string // 空按相关性（走 FTS 时即 bm25），SortRecent 按时间倒序
}

// buildSearch 拼出 Search / SearchTotal 共用的 FROM ... WHERE 与参数。
func buildSearch(o SearchOpts) (string, []any) {
	var (
		sb   strings.Builder
		args []any
	)
	long, short := ftsTerms(o.Query)
	if len(long) == 0 && len(short) == 0 {
		// 空白查询不匹配任何行，不能退化成全表。
		return `FROM events e JOIN sessions s ON s.id=e.sid WHERE 0`, nil
	}
	if len(long) > 0 {
		sb.WriteString(`FROM events_fts f JOIN events e ON e.rowid=f.rowid JOIN sessions s ON s.id=e.sid
			WHERE events_fts MATCH ?`)
		args = append(args, ftsQuery(o.Query))
		// 短词切不出 trigram，不能进 MATCH，改用 LIKE 作为附加约束，否则会被默默丢掉。
		for _, w := range short {
			sb.WriteString(` AND e.text LIKE ? ESCAPE '\'`)
			args = append(args, likePattern(w))
		}
	} else {
		// 一个词都切不出 trigram（如两字中文），只能全表 LIKE；多个词仍按 AND 收敛。
		sb.WriteString(`FROM events e JOIN sessions s ON s.id=e.sid WHERE 1=1`)
		for _, w := range short {
			sb.WriteString(` AND e.text LIKE ? ESCAPE '\'`)
			args = append(args, likePattern(w))
		}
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

// useFTS 判断该走 FTS 还是 LIKE：trigram 少于 3 个字符切不出词，只能全表 LIKE。
func useFTS(q string) bool {
	long, _ := ftsTerms(q)
	return len(long) > 0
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
	// bm25 越小越相关，正序即最相关在前；同分时再按时间倒序，保证翻页次序稳定。
	// LIKE 分支没有 bm25 可用，只能按时间倒序。
	if useFTS(o.Query) && o.Sort != SortRecent {
		sb.WriteString(" ORDER BY bm25(events_fts), e.ts DESC, s.id, e.seq LIMIT ? OFFSET ?")
	} else {
		sb.WriteString(" ORDER BY e.ts DESC, s.id, e.seq LIMIT ? OFFSET ?")
	}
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

// ftsTerms 把查询按空白拆成两类：trigram 能切的词（至少 3 个字符）与切不出的短词。
// 中文整句一般不空格，拆出来的就是一个长词，仍是完整的子串语义。
func ftsTerms(q string) (long, short []string) {
	for _, f := range strings.Fields(q) {
		if runeLen(f) >= 3 {
			long = append(long, f)
		} else {
			short = append(short, f)
		}
	}
	return long, short
}

// ftsQuery 把每个词各包成一个 trigram 短语并用 AND 连接。整串包一个短语要求各词
// 严格相邻，多词查询召回会被砍掉大半；逐词包引号同样能挡住 AND/OR/NOT/NEAR/* 被当成语法。
// 返回空串表示没有能走 MATCH 的词。
func ftsQuery(q string) string {
	long, _ := ftsTerms(q)
	if len(long) == 0 {
		return ""
	}
	terms := make([]string, 0, len(long))
	for _, f := range long {
		// 短语内双引号写成两个双引号。
		terms = append(terms, `"`+strings.ReplaceAll(f, `"`, `""`)+`"`)
	}
	return strings.Join(terms, " AND ")
}

// likePattern 造 LIKE 模式，转义通配符，避免用户输入的 % 与 _ 扩大匹配范围。
func likePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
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
	i, n := indexRunes(lowRunes, qr), len(qr)
	if i < 0 {
		// 多词查询命中各词而非整串，退到最早出现的那个词，别把摘要截到开头。
		i, n = earliestTermRunes(lowRunes, q)
	}
	if i < 0 {
		i, n = 0, 0
	}
	a := i - width
	if a < 0 {
		a = 0
	}
	b := i + n + width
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

// earliestTermRunes 返回 q 按空白切开的各词中，最早出现在 hay 的位置与该词字符数。
func earliestTermRunes(hay []rune, q string) (int, int) {
	best, bestLen := -1, 0
	for _, f := range strings.Fields(strings.ToLower(q)) {
		r := []rune(f)
		if i := indexRunes(hay, r); i >= 0 && (best < 0 || i < best) {
			best, bestLen = i, len(r)
		}
	}
	return best, bestLen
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
