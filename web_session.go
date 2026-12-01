package weave

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// 会话详情与列表的排版常量。
const (
	// webSessionPerPage 是会话详情一页渲染的事件条数。
	webSessionPerPage = 80
	// longBodyRunes 是正文超出多少字符开始收起。
	longBodyRunes = 600
	// longBodyLines 是正文收起前保留的行数。
	longBodyLines = 12
	// lineHardRunes 是单行保留的最大字数，防止一行几千字撑开页面。
	lineHardRunes = 400
	// codeFoldLines 是代码段超过多少行默认收起。
	codeFoldLines = 20
	// minCodeRun 是判定「检测到代码」所需的最少连续代码行数。
	minCodeRun = 3
	// toolNamesMax 是工具组标题里列出的工具名个数。
	toolNamesMax = 3
	// toolHeadRunes 是工具行首行预览的字数上限。
	toolHeadRunes = 72
	// listTitleRunes 是会话列表标题改不掉票号时的截断长度。
	listTitleRunes = 60
	// listBodyRunes 是会话列表第二行摘要的字数上限。
	listBodyRunes = 60
)

// codePrefixes 是判定单行像代码的开头；命中即算代码行。
var codePrefixes = []string{
	"$ ", "#!", "package ", "import ", "func ", "type ", "const ", "var ",
	"def ", "class ", "from ", "return ", "#include", "SELECT ", "INSERT ",
	"CREATE ", "UPDATE ", "git ", "go ", "npm ", "cargo ", "curl ", "rg ",
	"sed ", "awk ", "grep ", "ls ", "cat ", "make ", "docker ", "ssh ",
	"export ", "echo ", "sudo ", "mkdir ", "cp ", "mv ", "rm ", "chmod ",
	"kill ", "ps ", "df ", "du ", "find ", "tail ", "head ", "printf ",
}

// textSeg 是消息正文的一段：散文段或代码段，超长的那段折进 <details>。
// Sub 是折起来的内容再切出来的段，展开后按里面的段渲染。
type textSeg struct {
	Code  bool
	Text  string
	Fold  bool
	Label string
	Sub   []textSeg
}

// toolItem 是工具折叠组里的一行。
type toolItem struct {
	Seq   int
	Name  string
	Lines int
	Head  string
}

// tlBlock 是 transcript 的一块：一条消息，或一串相邻的工具事件。
type tlBlock struct {
	Group bool
	Seq   int
	// Jump 为真表示 ?seq=N 指到了这一条，模板给它加 class="hl"。
	Jump  bool
	Role  string
	Label string
	T     string
	Segs  []textSeg
	Items []toolItem
	Names string
	N     int
	Lines int
}

// sessionRow 是会话列表里的一行。
type sessionRow struct {
	ID      int64
	T       string
	Title   string
	Body    string
	Harness string
	NMsg    int
	Model   string
	Dur     string
	Bar     string
}

// sessionSpan 是一个会话的事件序号范围。
type sessionSpan struct {
	MinSeq int
	MaxSeq int
	Total  int
}

// sessionLinks 是详情页的分页跳转，空串表示该方向已到尽头。
type sessionLinks struct {
	Older string
	Newer string
	First string
	Last  string
}

// sessionJump 是 `?seq=N` 定位到的一条消息：窗口按它居中，页面上高亮它。
// 找不到该 seq 时 Found 为假，页面给一句提示而不是报错。
type sessionJump struct {
	Seq   int
	Found bool
}

// sessionDetailPage 是会话详情页面。
type sessionDetailPage struct {
	pageCommon
	S       Session
	Head    string
	Meta    []string
	SrcHref string
	// Resume 是页头右侧的续接入口：能续时是一个复制命令的按钮，
	// 不能续时只给一句原因。
	Resume  Resume
	Summary string
	Blocks  []tlBlock
	Span    string
	Per     int
	Links   sessionLinks
	// Jump 是 ?seq=N 的定位结果；Seq 非零时页面上给该条加 class="hl"。
	Jump sessionJump
	// Artifacts 是这个会话产出过的文件；为空时整个区块不渲染。
	Artifacts []artifactView
}

// listTitle 是会话列表的标题：走 t-15 的票号改写，结果仍超长再截到 60 字。
func listTitle(s string) string {
	t := cardTitle(s)
	if len([]rune(t)) <= listTitleRunes {
		return t
	}
	return strings.TrimRight(cutRunes(t, listTitleRunes), " \t") + "…"
}

// newListRow 把一条会话摆成列表行：标题按票号改写，摘要截 60 字。
func newListRow(s Session) sessionRow {
	t := ""
	if d, ok := parseTSLocal(s.StartedAt); ok {
		t = d.Format("01-02 15:04")
	}
	return sessionRow{
		ID: s.ID, T: t, Title: listTitle(s.Title), Body: cutRunes(squeeze(s.Title), listBodyRunes),
		Harness: s.Harness, NMsg: s.NMsg, Model: modelShort(s.Model),
		Dur: durOf(s.StartedAt, s.EndedAt), Bar: barClass(s.Harness),
	}
}

// sessionHead 是详情页的 h1：票号改写后拼上 harness。
func sessionHead(s Session) string {
	t := cardTitle(s.Title)
	if t == "" {
		return "会话"
	}
	if s.Harness == "" {
		return t + " · 会话"
	}
	return t + " · " + s.Harness + " 会话"
}

// sessionMeta 是详情页 h1 下面那一行的元信息片段。
func sessionMeta(s Session) []string {
	out := make([]string, 0, 6)
	for _, v := range []string{s.Machine, s.Harness, modelShort(s.Model)} {
		if v != "" {
			out = append(out, v)
		}
	}
	if s.NMsg > 0 {
		out = append(out, strconv.Itoa(s.NMsg)+" 条")
	}
	if d := durOf(s.StartedAt, s.EndedAt); d != "" {
		out = append(out, d)
	}
	if s.Cwd != "" {
		out = append(out, s.Cwd)
	}
	return out
}

// sessionLead 只在标题与首条用户消息不同时给出一段摘要；相同则整块省掉。
func sessionLead(title, first string) string {
	a, b := squeeze(title), squeeze(first)
	if b == "" || a == b {
		return ""
	}
	return cutRunes(b, longBodyRunes)
}

// spanText 是「显示 #140–#273 · 共 274 条」这行提示。
func spanText(evs []Event, sp sessionSpan) string {
	total := strconv.Itoa(sp.Total)
	if len(evs) == 0 {
		return "共 " + total + " 条"
	}
	return "显示 #" + strconv.Itoa(evs[0].Seq) + "–#" +
		strconv.Itoa(evs[len(evs)-1].Seq) + " · 共 " + total + " 条"
}

// sessionLink 拼一个带 before/limit 的详情页链接。
func sessionLink(id int64, before, limit int) string {
	base := "/s/" + strconv.FormatInt(id, 10)
	if before <= 0 {
		return base
	}
	return base + "?before=" + strconv.Itoa(before) + "&limit=" + strconv.Itoa(limit)
}

// sessionLinksOf 按当前窗口算出四个跳转：更早 / 更新 / 最早 / 最新。
func sessionLinksOf(id int64, limit int, sp sessionSpan, oldest, newest, firstBefore int) sessionLinks {
	l := sessionLinks{Last: sessionLink(id, 0, 0)}
	if oldest > sp.MinSeq {
		l.Older = sessionLink(id, oldest, limit)
	}
	if newest < sp.MaxSeq {
		l.Newer = sessionLink(id, newest+1, limit)
	}
	if firstBefore > 0 && oldest > sp.MinSeq {
		l.First = sessionLink(id, firstBefore, limit)
	}
	return l
}

// seqWindowBefore 给出「让 seq 落在窗口内」的 before 取值。
// 现有分页语义是 seq<before 的最后 limit 条，直接用 limit 会把 seq 挤到窗口外，
// 所以先以 seq 为中心取半窗，再夹到会话的首尾之间，窗口宽度仍是 limit。
func seqWindowBefore(seq, limit int, sp sessionSpan) int {
	if limit < 1 {
		limit = 1
	}
	half := limit / 2
	from := seq - half
	if from < sp.MinSeq {
		from = sp.MinSeq
	}
	to := from + limit
	if to > sp.MaxSeq+1 {
		to = sp.MaxSeq + 1
	}
	return to
}

// seqInWindow 判断 seq 是否落在 [before-limit, before) 这段里。
func seqInWindow(seq, before, limit int) bool {
	return seq < before && seq >= before-limit
}

// querySessionSpan 取一个会话事件的序号范围与总数。
func querySessionSpan(ctx context.Context, db *sql.DB, sid int64) (sessionSpan, error) {
	var sp sessionSpan
	err := db.QueryRowContext(ctx, `SELECT COALESCE(MIN(seq),0), COALESCE(MAX(seq),-1), COUNT(*)
		FROM events WHERE sid=?`, sid).Scan(&sp.MinSeq, &sp.MaxSeq, &sp.Total)
	return sp, err
}

// querySessionEventsBefore 取 seq<before 的最后 limit 条事件，按 seq 升序返回。
func querySessionEventsBefore(ctx context.Context, db *sql.DB, sid int64, before, limit int) ([]Event, error) {
	rows, err := db.QueryContext(ctx, `SELECT seq, COALESCE(ts,''), role, kind, text,
		COALESCE(tool,''), COALESCE(line,0) FROM events WHERE sid=? AND seq<?
		ORDER BY seq DESC LIMIT ?`, sid, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Seq, &e.TS, &e.Role, &e.Kind, &e.Text, &e.Tool, &e.Line); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// querySessionFirstText 取首条用户消息，供详情页摘要使用；没取到返回空串。
func querySessionFirstText(ctx context.Context, db *sql.DB, sid int64) (string, error) {
	var t string
	err := db.QueryRowContext(ctx, `SELECT text FROM events
		WHERE sid=? AND role='user' AND kind='message' ORDER BY seq LIMIT 1`, sid).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return t, err
}

// querySessionSrcPath 取会话原始文件路径；SessionByID 不带这一列，单独查一次。
func querySessionSrcPath(ctx context.Context, db *sql.DB, sid int64) (string, error) {
	var p string
	err := db.QueryRowContext(ctx, `SELECT COALESCE(src_path,'') FROM sessions WHERE id=?`, sid).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return p, err
}

// querySessionFirstBefore 返回第一页（最早 limit 条）的 before 取值。
func querySessionFirstBefore(ctx context.Context, db *sql.DB, sid int64, limit int, sp sessionSpan) (int, error) {
	var seq int
	err := db.QueryRowContext(ctx, `SELECT seq FROM events WHERE sid=? ORDER BY seq LIMIT 1 OFFSET ?`,
		sid, limit-1).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return sp.MinSeq, nil
	}
	if err != nil {
		return 0, err
	}
	return seq + 1, nil
}

// isToolEvent 判定一条事件是否算工具事件，相邻的这类事件合进一个折叠组。
func isToolEvent(e Event) bool {
	return e.Role == "tool" || e.Kind == "tool_call" || e.Kind == "tool_result"
}

// toolName 是工具组里显示的名字；库里没记名字时按事件种类兜底。
func toolName(e Event) string {
	if e.Tool != "" {
		return e.Tool
	}
	if e.Kind == "tool_call" {
		return "调用"
	}
	return "输出"
}

// clockOf 把事件时间化成 HH:MM。
func clockOf(ts string) string {
	if d, ok := parseTSLocal(ts); ok {
		return d.Format("15:04")
	}
	return ""
}

// onceClock 只在分钟变化时返回时间，同分钟返回空串并沿用上一行。
func onceClock(cur, prev string) (string, string) {
	if cur == "" || cur == prev {
		return "", prev
	}
	return cur, cur
}

// roleClass 给消息块一个左沿色类。
func roleClass(e Event) string {
	switch {
	case e.Role == "user":
		return "tl-user"
	case e.Role == "assistant" && e.Kind == "reasoning":
		return "tl-reasoning"
	case e.Role == "assistant":
		return "tl-assistant"
	case e.Role == "system":
		return "tl-system"
	}
	return "tl-other"
}

// roleLabel 是消息块头部的角色名，非 message 类带上 kind。
func roleLabel(e Event) string {
	if e.Kind == "" || e.Kind == "message" {
		return e.Role
	}
	return e.Role + " · " + e.Kind
}

// blkLines 数一段正文的行数，末尾换行不影响结果。
func blkLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(s, "\n"), "\n") + 1
}

// headLine 取正文第一个非空行做预览。
func headLine(s string) string {
	for _, ln := range strings.Split(s, "\n") {
		if t := squeeze(ln); t != "" {
			return cutRunes(t, toolHeadRunes)
		}
	}
	return "（空）"
}

// buildTranscript 把一页事件摆成 transcript：相邻工具事件合成一个折叠组，
// 时间戳只在分钟变化时保留。
func buildTranscript(evs []Event) []tlBlock {
	var (
		out  []tlBlock
		last string
	)
	for i := 0; i < len(evs); {
		if isToolEvent(evs[i]) {
			j := i
			for j < len(evs) && isToolEvent(evs[j]) {
				j++
			}
			g := tlBlock{Group: true, Seq: evs[i].Seq, N: j - i}
			g.T, last = onceClock(clockOf(evs[i].TS), last)
			seen := make(map[string]bool, toolNamesMax)
			var names []string
			for _, e := range evs[i:j] {
				name := toolName(e)
				if !seen[name] && len(names) < toolNamesMax {
					seen[name] = true
					names = append(names, name)
				}
				n := blkLines(e.Text)
				g.Lines += n
				g.Items = append(g.Items, toolItem{Seq: e.Seq, Name: name, Lines: n, Head: headLine(e.Text)})
			}
			g.Names = strings.Join(names, "/")
			out = append(out, g)
			i = j
			continue
		}
		e := evs[i]
		b := tlBlock{Seq: e.Seq, Role: roleClass(e), Label: roleLabel(e)}
		b.T, last = onceClock(clockOf(e.TS), last)
		b.Segs = messageSegs(e.Text)
		out = append(out, b)
		i++
	}
	return out
}

// markJump 把 `?seq=N` 指到的那条消息标记出来：消息块看 Seq，
// 工具折叠组看它覆盖的区间，落点必有一条命中。
func markJump(blocks []tlBlock, seq int) bool {
	if seq <= 0 {
		return false
	}
	for i := range blocks {
		b := &blocks[i]
		if b.Group {
			if seq >= b.Seq && seq < b.Seq+b.N {
				b.Jump = true
				return true
			}
			continue
		}
		if b.Seq == seq {
			b.Jump = true
			return true
		}
	}
	return false
}

// messageSegs 把一条消息的正文切成要渲染的段。可见部分受一份预算约束：
// 不超过 longBodyLines 行、longBodyRunes 个字符，超出的内容一律折进最后一个
// 「展开全文」的 <details>，展开后仍是切好的段。代码块单独判断：自己就超过
// codeFoldLines 行、或放不进剩余预算时，整块折起来只占一行摘要。
func messageSegs(text string) []textSeg {
	segs := splitFences(text)
	var out []textSeg
	lines, runes := longBodyLines, longBodyRunes
	for i, s := range segs {
		if lines <= 0 || runes <= 0 {
			return foldRest(out, segs[i:])
		}
		if s.Code {
			if n := blkLines(s.Text); n > codeFoldLines || n > lines {
				out = append(out, foldCodeSeg(s))
				lines--
				continue
			}
			runes -= len([]rune(s.Text))
			lines -= blkLines(s.Text)
			out = append(out, s)
			continue
		}
		head, rest := proseSplit(s.Text, lines, runes)
		if strings.TrimSpace(head) != "" {
			out = append(out, bodySegs(shortenLines(head))...)
			lines -= blkLines(head)
			runes -= len([]rune(head))
		}
		if rest != "" {
			return foldRest(out, append([]textSeg{{Text: rest}}, segs[i+1:]...))
		}
	}
	return out
}

// foldRest 把剩下的内容折进一个 <details>，展开后按段渲染。
func foldRest(out []textSeg, rest []textSeg) []textSeg {
	var (
		sub   []textSeg
		n     int
		runes int
	)
	for _, s := range rest {
		if s.Code {
			sub = append(sub, foldCodeSeg(s))
		} else {
			for _, p := range promoteCode([]textSeg{s}) {
				if p.Code {
					p = foldCodeSeg(p)
				}
				sub = append(sub, p)
			}
		}
		n += blkLines(s.Text)
		runes += len([]rune(s.Text))
	}
	if len(sub) == 0 {
		return out
	}
	label := "展开全文 · " + strconv.Itoa(n) + " 行"
	if n <= 1 {
		label = "展开全文 · " + strconv.Itoa(runes) + " 字"
	}
	return append(out, textSeg{Fold: true, Sub: sub, Label: label})
}

// shortenLines 把每行超长的部分截到 lineHardRunes，避免一行几千字把块撑成几百像素。
func shortenLines(s string) string {
	if len([]rune(s)) <= lineHardRunes && !strings.Contains(s, "\n") {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		if len([]rune(ln)) > lineHardRunes {
			lines[i] = cutRunes(ln, lineHardRunes) + " …（本行已截断）"
		}
	}
	return strings.Join(lines, "\n")
}

// foldCodeSeg 在代码段超过 codeFoldLines 行时把它标成折叠。
func foldCodeSeg(s textSeg) textSeg {
	if n := blkLines(s.Text); n > codeFoldLines {
		s.Fold, s.Label = true, "展开 "+strconv.Itoa(n)+" 行代码"
	}
	return s
}

// bodySegs 把散文拆成普通段与代码段，过长的代码段标成折叠。
func bodySegs(text string) []textSeg {
	var out []textSeg
	for _, s := range promoteCode([]textSeg{{Text: text}}) {
		if s.Code {
			s = foldCodeSeg(s)
		}
		if strings.TrimSpace(s.Text) == "" {
			continue
		}
		out = append(out, s)
	}
	return out
}

// splitFences 按 ``` 围栏把正文切成散文段与代码段；围栏行本身不显示。
func splitFences(s string) []textSeg {
	var (
		segs []textSeg
		buf  []string
		in   bool
	)
	flush := func() {
		if len(buf) == 0 {
			return
		}
		segs = append(segs, textSeg{Code: in, Text: strings.Join(buf, "\n")})
		buf = nil
	}
	for _, ln := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "```") {
			flush()
			in = !in
			continue
		}
		buf = append(buf, ln)
	}
	flush()
	return segs
}

// promoteCode 把散文段里连续 minCodeRun 行以上像代码的行切出来变成代码段。
func promoteCode(segs []textSeg) []textSeg {
	var out []textSeg
	for _, s := range segs {
		if s.Code {
			out = append(out, s)
			continue
		}
		lines := strings.Split(s.Text, "\n")
		var prose []string
		flush := func() {
			if len(prose) > 0 {
				out = append(out, textSeg{Text: strings.Join(prose, "\n")})
				prose = nil
			}
		}
		for i := 0; i < len(lines); {
			if !codeish(lines[i]) {
				prose = append(prose, lines[i])
				i++
				continue
			}
			j := i
			for j < len(lines) && codeish(lines[j]) {
				j++
			}
			if j-i < minCodeRun {
				prose = append(prose, lines[i:j]...)
				i = j
				continue
			}
			flush()
			out = append(out, textSeg{Code: true, Text: strings.Join(lines[i:j], "\n")})
			i = j
		}
		flush()
	}
	return out
}

// codeish 判定单行是否像代码：命令行开头，或缩进两格以上的等宽行，
// 或没有中文且以代码符号收尾的行。散文里的行内 `code` 不算。
func codeish(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	for _, p := range codePrefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	if len(t) < 8 {
		return false
	}
	if strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t") {
		return !hasCJK(t)
	}
	if hasCJK(t) {
		return false
	}
	if strings.ContainsAny(t, "{}[]()") && strings.ContainsAny(t[len(t)-1:], "{};(),:") {
		return true
	}
	return strings.HasSuffix(t, ";") || strings.HasSuffix(t, "}") || strings.HasSuffix(t, "{")
}

// hasCJK 判断一行里有没有中文字符。
func hasCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

// proseSplit 把一段散文切成先显示的 head 与折起来的 rest：
// head 最多 maxLines 行、maxRunes 个字符，切点落在整行上；
// 第一行就超预算时在这一行内按字符切开。预算为负按 0 处理。
func proseSplit(s string, maxLines, maxRunes int) (string, string) {
	if maxLines <= 0 || maxRunes <= 0 {
		return "", s
	}
	lines := strings.Split(s, "\n")
	n := 0
	for i, ln := range lines {
		if i >= maxLines || n+len([]rune(ln)) > maxRunes {
			if i > 0 {
				return strings.Join(lines[:i], "\n"), strings.Join(lines[i:], "\n")
			}
			head := cutRunes(ln, maxRunes)
			return head, strings.TrimPrefix(s, head)
		}
		n += len([]rune(ln)) + 1
	}
	return s, ""
}

// handleWebSessionRaw 把归档的原文件直接发给浏览器，供「打开原始文件」使用。
func (s *Server) handleWebSessionRaw(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	srcPath, err := querySessionSrcPath(ctx, s.DB, id)
	if err != nil || strings.TrimSpace(srcPath) == "" {
		s.renderError(ctx, w, http.StatusNotFound, "这个会话没有可打开的原始文件")
		return
	}
	f, err := os.Open(srcPath)
	if err != nil {
		s.renderError(ctx, w, http.StatusNotFound, "原始文件不存在")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		s.renderError(ctx, w, http.StatusNotFound, "原始文件不可读")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, filepath.Base(srcPath), st.ModTime(), f)
}
