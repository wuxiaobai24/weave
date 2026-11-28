package weave

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 一条 review 是「一轮 diff + 若干条 comment」的评审线：
// draft 是草稿，submit 是唯一送达动作，全部 comment 非 open 后转 addressed。

// Review 状态机。
const (
	ReviewDraft     = "draft"
	ReviewSubmitted = "submitted"
	ReviewAddressed = "addressed"
)

// Comment 状态机。
const (
	CommentOpen     = "open"
	CommentResolved = "resolved"
	CommentWontfix  = "wontfix"
	CommentOutdated = "outdated"
)

// comment 的四个分级。
const (
	DispositionBlocking  = "blocking"
	DispositionSuggested = "suggested"
	DispositionNit       = "nit"
	DispositionQuestion  = "question"
)

// verdict 的三个取值。
const (
	VerdictApprove        = "approve"
	VerdictRequestChanges = "request_changes"
	VerdictComment        = "comment"
)

// patchMaxBytes 是入库 patch 的上限：超出只存前 2MB，bytes 记原始大小。
const patchMaxBytes = 2 << 20

// HeadWorktree 是 HEAD..WORKTREE 里表示「工作区」的伪 sha。
const HeadWorktree = "WORKTREE"

// 引用不存在。
var (
	ErrReviewNotFound  = errors.New("review not found")
	ErrCommentNotFound = errors.New("comment not found")
)

// OpenCommentsError 是 done 时还有未结清批注的错误。
type OpenCommentsError struct {
	ReviewID string
	Count    int
}

func (e *OpenCommentsError) Error() string {
	return fmt.Sprintf("%s 还有 %d 条 comment 未结清", e.ReviewID, e.Count)
}

// DiffFile 是 numstat 的一行。
type DiffFile struct {
	Path string `json:"path"`
	Add  int    `json:"add"`
	Del  int    `json:"del"`
}

// Diff 是一次采集到的改动。patch 超限时只存前 patchMaxBytes，Bytes 记原始大小。
type Diff struct {
	ID        string     `json:"id"`
	Repo      string     `json:"repo"`
	Machine   string     `json:"machine"`
	Range     string     `json:"range"`
	BaseSHA   string     `json:"base_sha"`
	HeadSHA   string     `json:"head_sha"`
	Files     []DiffFile `json:"files"`
	Patch     string     `json:"patch"`
	Bytes     int64      `json:"bytes"`
	Truncated bool       `json:"truncated"`
	CreatedAt string     `json:"created_at"`
}

// Comment 是一条批注。diff 批注用 path/side/line/base_sha，页面批注用 anchor_json。
type Comment struct {
	ID          string `json:"id"`
	ReviewID    string `json:"review_id"`
	AnchorJSON  string `json:"anchor_json"`
	Path        string `json:"path"`
	Side        string `json:"side"`
	Line        int    `json:"line"`
	BaseSHA     string `json:"base_sha"`
	Body        string `json:"body"`
	Disposition string `json:"disposition"`
	Status      string `json:"status"`
	ResolvedAt  string `json:"resolved_at"`
	ResolveNote string `json:"resolve_note"`
}

// Review 是一条评审线的完整视图；Comments 与 Diff 由 Show 填充。
type Review struct {
	ID          string    `json:"id"`
	TargetType  string    `json:"target_type"`
	TargetID    string    `json:"target_id"`
	Round       int       `json:"round"`
	Verdict     string    `json:"verdict"`
	Summary     string    `json:"summary"`
	Author      string    `json:"author"`
	Status      string    `json:"status"`
	CreatedAt   string    `json:"created_at"`
	SubmittedAt string    `json:"submitted_at"`
	BaseSHA     string    `json:"base_sha"`
	HeadSHA     string    `json:"head_sha"`
	Comments    []Comment `json:"comments"`
	Diff        *Diff     `json:"diff,omitempty"`

	// Relocated / Outdated 只在 Open 升轮时填：本轮搬了几条、几条因定位不到转 outdated。
	Relocated int `json:"relocated,omitempty"`
	Outdated  int `json:"outdated,omitempty"`
}

// ReviewInfo 是 ls 的一行。
type ReviewInfo struct {
	ID          string `json:"id"`
	TargetType  string `json:"target_type"`
	TargetID    string `json:"target_id"`
	Round       int    `json:"round"`
	Verdict     string `json:"verdict"`
	Summary     string `json:"summary"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at"`
	SubmittedAt string `json:"submitted_at"`
	Open        int    `json:"open_comments"`
	Total       int    `json:"comments"`
}

// ReviewStore 是 review 子系统的入口。GitDir 是采集用的本地仓库路径。
type ReviewStore struct {
	DB     *sql.DB
	GitDir string
	Author string
	Now    func() time.Time
}

func (s *ReviewStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *ReviewStore) stamp() string { return s.now().UTC().Format(tsLayout) }

func (s *ReviewStore) author() string {
	if s.Author != "" {
		return s.Author
	}
	return "human"
}

// newReviewID 生成 rv-/df-/c- 加 8 位十六进制。
func newReviewID(prefix string) string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return prefix + "-" + strconv.FormatInt(time.Now().UnixNano()&0xffffffff, 16)
	}
	return prefix + "-" + hex.EncodeToString(b)
}

// execer 让同一段状态刷新逻辑既能跑在 *sql.DB 上也能跑在 *sql.Tx 上。
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// Open 采集 GitDir/range 的改动入库，返回这一轮的 draft review。
// 同一 (repo,range) 已有评审线时升一轮：旧批注按 (path,side,line,base_sha) 重定位。
func (s *ReviewStore) Open(rng string) (Review, error) {
	if strings.TrimSpace(s.GitDir) == "" {
		return Review{}, errors.New("缺少 --repo")
	}
	d, err := Collect(s.GitDir, rng)
	if err != nil {
		return Review{}, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return Review{}, err
	}
	defer tx.Rollback()

	var prevID, prevDiffID string
	var prevRound int
	err = tx.QueryRow(`SELECT r.id, r.target_id, r.round FROM reviews r
		JOIN diffs d ON d.id=r.target_id
		WHERE r.target_type='diff' AND d.repo=? AND d.range=?
		ORDER BY r.round DESC LIMIT 1`, d.Repo, d.Range).Scan(&prevID, &prevDiffID, &prevRound)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err := insertDiff(tx, d); err != nil {
			return Review{}, err
		}
		rv := Review{
			ID: newReviewID("rv"), TargetType: "diff", TargetID: d.ID, Round: 1,
			Status: ReviewDraft, Author: s.author(), CreatedAt: s.stamp(),
			BaseSHA: d.BaseSHA, HeadSHA: d.HeadSHA, Comments: []Comment{}, Diff: &d,
		}
		if _, err := tx.Exec(`INSERT INTO reviews(id,target_type,target_id,round,verdict,summary,
			author,status,created_at,submitted_at,base_sha,head_sha)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			rv.ID, rv.TargetType, rv.TargetID, rv.Round, "", "", rv.Author, rv.Status,
			rv.CreatedAt, "", rv.BaseSHA, rv.HeadSHA); err != nil {
			return Review{}, err
		}
		if err := tx.Commit(); err != nil {
			return Review{}, err
		}
		return rv, nil
	case err != nil:
		return Review{}, err
	}

	old, err := loadDiff(tx, prevDiffID)
	if err != nil {
		return Review{}, err
	}
	cs, err := loadComments(tx, prevID)
	if err != nil {
		return Review{}, err
	}
	moved := relocate(&old, &d, cs)
	nOutdated := 0
	for _, c := range moved {
		if c.Status == CommentOutdated {
			nOutdated++
		}
		if _, err := tx.Exec(`UPDATE comments SET path=?, side=?, line=?, base_sha=?,
			status=?, resolved_at=?, resolve_note=? WHERE id=?`,
			c.Path, c.Side, c.Line, c.BaseSHA, c.Status, c.ResolvedAt, c.ResolveNote, c.ID); err != nil {
			return Review{}, err
		}
	}
	if err := insertDiff(tx, d); err != nil {
		return Review{}, err
	}
	if _, err := tx.Exec(`UPDATE reviews SET target_id=?, round=?, verdict='', summary='',
		status=?, submitted_at='', base_sha=?, head_sha=? WHERE id=?`,
		d.ID, prevRound+1, ReviewDraft, d.BaseSHA, d.HeadSHA, prevID); err != nil {
		return Review{}, err
	}
	if err := tx.Commit(); err != nil {
		return Review{}, err
	}
	rv, err := s.Show(prevID)
	if err != nil {
		return Review{}, err
	}
	rv.Relocated, rv.Outdated = len(moved)-nOutdated, nOutdated
	return rv, nil
}

// Show 取一条 review 的全貌：批注按 path/side/line 排序，附带本轮 diff。
func (s *ReviewStore) Show(id string) (Review, error) {
	rv, err := s.get(id)
	if err != nil {
		return Review{}, err
	}
	rv.Comments, err = loadComments(s.DB, id)
	if err != nil {
		return Review{}, err
	}
	if rv.TargetType == "diff" {
		d, err := loadDiff(s.DB, rv.TargetID)
		if err != nil {
			return Review{}, err
		}
		rv.Diff = &d
	}
	return rv, nil
}

func (s *ReviewStore) get(id string) (Review, error) {
	var rv Review
	err := s.DB.QueryRow(`SELECT id,target_type,target_id,round,verdict,summary,author,status,
		created_at,submitted_at,base_sha,head_sha FROM reviews WHERE id=?`, id).
		Scan(&rv.ID, &rv.TargetType, &rv.TargetID, &rv.Round, &rv.Verdict, &rv.Summary,
			&rv.Author, &rv.Status, &rv.CreatedAt, &rv.SubmittedAt, &rv.BaseSHA, &rv.HeadSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return Review{}, fmt.Errorf("%s: %w", id, ErrReviewNotFound)
	}
	if err != nil {
		return Review{}, err
	}
	return rv, nil
}

// List 按状态列评审线，空状态表示全部。
func (s *ReviewStore) List(status string) ([]ReviewInfo, error) {
	q := `SELECT r.id,r.target_type,r.target_id,r.round,r.verdict,r.summary,r.status,
		r.created_at,r.submitted_at,
		(SELECT COUNT(*) FROM comments c WHERE c.review_id=r.id AND c.status='` + CommentOpen + `'),
		(SELECT COUNT(*) FROM comments c WHERE c.review_id=r.id)
		FROM reviews r`
	args := []any{}
	if status != "" {
		q += ` WHERE r.status=?`
		args = append(args, status)
	}
	q += ` ORDER BY r.created_at DESC, r.id`
	rows, err := s.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReviewInfo{}
	for rows.Next() {
		var it ReviewInfo
		if err := rows.Scan(&it.ID, &it.TargetType, &it.TargetID, &it.Round, &it.Verdict,
			&it.Summary, &it.Status, &it.CreatedAt, &it.SubmittedAt, &it.Open, &it.Total); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// AddComment 给 draft 或 submitted 的 review 加一条 diff 批注。
// 锚点必须落在本轮 patch 的上下文范围内，否则报错并给出可用行号区间。
func (s *ReviewStore) AddComment(reviewID string, c Comment) (Comment, error) {
	rv, err := s.Show(reviewID)
	if err != nil {
		return Comment{}, err
	}
	if rv.Status == ReviewAddressed {
		return Comment{}, fmt.Errorf("%s 已是 addressed，不能再加批注", reviewID)
	}
	if !validDisposition(c.Disposition) {
		return Comment{}, fmt.Errorf("disposition 应是 %s，收到 %q",
			strings.Join([]string{DispositionBlocking, DispositionSuggested, DispositionNit, DispositionQuestion}, "|"),
			c.Disposition)
	}
	if strings.TrimSpace(c.Body) == "" {
		return Comment{}, errors.New("--body 不能为空")
	}
	if c.Side != "old" && c.Side != "new" {
		return Comment{}, fmt.Errorf("--side 应是 old|new，收到 %q", c.Side)
	}
	if rv.Diff == nil {
		return Comment{}, fmt.Errorf("%s 的 target 不是 diff，本票只做 diff 批注", reviewID)
	}
	lines, ok := sideLines(rv.Diff.Patch)[c.Path]
	if !ok {
		return Comment{}, fmt.Errorf("本轮 patch 里没有 %s，批注只能落在有改动的文件上", c.Path)
	}
	nums, ok := lines[c.Side]
	if !ok || len(nums) == 0 {
		return Comment{}, fmt.Errorf("%s 在本轮 patch 里只出现在另一侧，"+
			"%s 侧不可批注（新增文件没有 old 侧，删除文件没有 new 侧）", c.Path, c.Side)
	}
	max := nums[len(nums)-1].Num
	if c.Line < 1 || c.Line > max {
		return Comment{}, fmt.Errorf("line 超出范围：%s 的 %s 侧 patch 覆盖 1..%d 行，收到 %d",
			c.Path, c.Side, max, c.Line)
	}
	c.ID = newReviewID("c")
	c.ReviewID = reviewID
	c.BaseSHA = rv.Diff.BaseSHA
	c.Status = CommentOpen
	c.ResolvedAt, c.ResolveNote = "", ""
	if _, err := s.DB.Exec(`INSERT INTO comments(id,review_id,anchor_json,path,side,line,base_sha,
		body,disposition,status,resolved_at,resolve_note) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.ReviewID, "", c.Path, c.Side, c.Line, c.BaseSHA, c.Body, c.Disposition,
		c.Status, "", ""); err != nil {
		return Comment{}, err
	}
	return c, nil
}

// Submit 是唯一的送达动作：记 submitted_at，并刷新成败状态。
func (s *ReviewStore) Submit(reviewID, verdict, summary string) (Review, error) {
	if !validVerdict(verdict) {
		return Review{}, fmt.Errorf("verdict 应是 %s，收到 %q",
			strings.Join([]string{VerdictApprove, VerdictRequestChanges, VerdictComment}, "|"), verdict)
	}
	rv, err := s.get(reviewID)
	if err != nil {
		return Review{}, err
	}
	if rv.Status == ReviewAddressed {
		return Review{}, fmt.Errorf("%s 已是 addressed，不能重复 submit", reviewID)
	}
	if _, err := s.DB.Exec(`UPDATE reviews SET verdict=?, summary=?, status=?, submitted_at=? WHERE id=?`,
		verdict, summary, ReviewSubmitted, s.stamp(), reviewID); err != nil {
		return Review{}, err
	}
	if err := refreshStatus(s.DB, reviewID); err != nil {
		return Review{}, err
	}
	return s.Show(reviewID)
}

// Reply 结清一条批注。全部批注非 open 后 review 自动转 addressed。
func (s *ReviewStore) Reply(reviewID, commentID, status, note string) (Review, error) {
	if status != CommentResolved && status != CommentWontfix {
		return Review{}, fmt.Errorf("--status 应是 %s|%s，收到 %q",
			CommentResolved, CommentWontfix, status)
	}
	if _, err := s.get(reviewID); err != nil {
		return Review{}, err
	}
	c, err := loadComment(s.DB, commentID)
	if err != nil {
		return Review{}, err
	}
	if c.ReviewID != reviewID {
		return Review{}, fmt.Errorf("%s 不属于 %s（属于 %s）", commentID, reviewID, c.ReviewID)
	}
	if _, err := s.DB.Exec(`UPDATE comments SET status=?, resolved_at=?, resolve_note=? WHERE id=?`,
		status, s.stamp(), note, commentID); err != nil {
		return Review{}, err
	}
	if err := refreshStatus(s.DB, reviewID); err != nil {
		return Review{}, err
	}
	return s.Show(reviewID)
}

// Done 收尾一条已送达的 review；还有 open 批注时拒绝并报出剩余条数。
func (s *ReviewStore) Done(reviewID string) (Review, error) {
	rv, err := s.get(reviewID)
	if err != nil {
		return Review{}, err
	}
	if rv.Status == ReviewAddressed {
		return s.Show(reviewID)
	}
	if rv.Status != ReviewSubmitted {
		return Review{}, fmt.Errorf("%s 还在 %s，先 weave review submit 再 done", reviewID, rv.Status)
	}
	var open int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM comments WHERE review_id=? AND status=?`,
		reviewID, CommentOpen).Scan(&open); err != nil {
		return Review{}, err
	}
	if open > 0 {
		return Review{}, &OpenCommentsError{ReviewID: reviewID, Count: open}
	}
	if _, err := s.DB.Exec(`UPDATE reviews SET status=? WHERE id=?`, ReviewAddressed, reviewID); err != nil {
		return Review{}, err
	}
	return s.Show(reviewID)
}

// refreshStatus 把「已送达且没有 open 批注」的 review 推到 addressed。
func refreshStatus(q execer, reviewID string) error {
	var status string
	if err := q.QueryRow(`SELECT status FROM reviews WHERE id=?`, reviewID).Scan(&status); err != nil {
		return err
	}
	if status != ReviewSubmitted {
		return nil
	}
	var open int
	if err := q.QueryRow(`SELECT COUNT(*) FROM comments WHERE review_id=? AND status=?`,
		reviewID, CommentOpen).Scan(&open); err != nil {
		return err
	}
	if open > 0 {
		return nil
	}
	_, err := q.Exec(`UPDATE reviews SET status=? WHERE id=?`, ReviewAddressed, reviewID)
	return err
}

func validDisposition(d string) bool {
	switch d {
	case DispositionBlocking, DispositionSuggested, DispositionNit, DispositionQuestion:
		return true
	}
	return false
}

func validVerdict(v string) bool {
	switch v {
	case VerdictApprove, VerdictRequestChanges, VerdictComment:
		return true
	}
	return false
}

// Collect 跑一次 git diff 并整理成待入库的 Diff。本地跑 git，不依赖 hub 网络。
func Collect(repo, rng string) (Diff, error) {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return Diff{}, err
	}
	baseRef, headRef, ok := strings.Cut(strings.TrimSpace(rng), "..")
	baseRef, headRef = strings.TrimSpace(baseRef), strings.TrimSpace(headRef)
	if !ok || baseRef == "" || headRef == "" {
		return Diff{}, fmt.Errorf("--range 应形如 A..B，收到 %q", rng)
	}
	d := Diff{
		ID: newReviewID("df"), Repo: abs, Machine: MachineID(), Range: baseRef + ".." + headRef,
		CreatedAt: time.Now().UTC().Format(tsLayout),
	}
	var diffArgs []string
	if headRef == HeadWorktree {
		sha, err := gitOut(abs, "rev-parse", baseRef)
		if err != nil {
			return Diff{}, err
		}
		d.BaseSHA, d.HeadSHA = strings.TrimSpace(sha), HeadWorktree
		diffArgs = []string{baseRef}
	} else {
		base, err := gitOut(abs, "rev-parse", baseRef)
		if err != nil {
			return Diff{}, err
		}
		head, err := gitOut(abs, "rev-parse", headRef)
		if err != nil {
			return Diff{}, err
		}
		d.BaseSHA, d.HeadSHA = strings.TrimSpace(base), strings.TrimSpace(head)
		diffArgs = []string{baseRef, headRef}
	}
	// 本机可能开着 diff.mnemonicPrefix，前缀必须显式钉成 a/ 与 b/，批注锚点解析才稳定。
	common := []string{"--no-color", "--no-ext-diff", "-M", "--src-prefix=a/", "--dst-prefix=b/"}
	numstat, err := gitOut(abs, append(append([]string{"diff", "--numstat", "-z", "--no-renames"}, common...), diffArgs...)...)
	if err != nil {
		return Diff{}, err
	}
	patch, err := gitOut(abs, append(append([]string{"diff", "--patch", "-M"}, common...), diffArgs...)...)
	if err != nil {
		return Diff{}, err
	}
	d.Files = parseNumstat(numstat)
	d.Patch, d.Bytes = truncatePatch(patch, patchMaxBytes)
	d.Truncated = d.Bytes > int64(len(d.Patch))
	return d, nil
}

// gitOut 在 repo 里跑 git 并返回原始 stdout；stderr 只用于错误信息。
func gitOut(repo string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err,
			strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// parseNumstat 解析 git diff --numstat -z；-z 下重命名是两个连续字段，二进制文件的 "-" 记 0。
func parseNumstat(s string) []DiffFile {
	out := []DiffFile{}
	fields := strings.Split(s, "\x00")
	for i := 0; i < len(fields); i++ {
		f := strings.SplitN(fields[i], "\t", 3)
		if len(f) != 3 {
			continue
		}
		add, _ := strconv.Atoi(f[0])
		del, _ := strconv.Atoi(f[1])
		path := f[2]
		// 重命名时 f[2] 为空，源路径与目标路径分别占本项与下一项。
		if path == "" && i+2 < len(fields) {
			i++
			path = fields[i] + " => " + fields[i+1]
			i++
		}
		out = append(out, DiffFile{Path: path, Add: add, Del: del})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// truncatePatch 把 patch 截到 max 字节，切点退到 rune 边界；bytes 返回原始大小。
func truncatePatch(p string, max int) (out string, bytes int64) {
	bytes = int64(len(p))
	if int(bytes) <= max {
		return p, bytes
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(p[cut]) {
		cut--
	}
	return p[:cut], bytes
}

// sideLine 是 patch 里某一侧的一行：行号与该行文本（不含前缀）。
type sideLine struct {
	Num  int
	Text string
}

// sideLines 解出 patch 里每个文件在 old/new 两侧出现的行及其内容（升序）。
// 行数按下标由 hunk 头的计数推进，避免把 hunk 内以 "---" 开头的删除行当成文件头。
func sideLines(patch string) map[string]map[string][]sideLine {
	out := map[string]map[string][]sideLine{}
	var oldPath, newPath string
	var oldN, newN, oldRem, newRem int
	inHunk := false
	for _, line := range strings.Split(patch, "\n") {
		if inHunk {
			switch {
			case strings.HasPrefix(line, "\\"):
				// \ No newline at end of file
			case strings.HasPrefix(line, "+"):
				addLine(out, newPath, "new", newN, line[1:])
				newN++
				newRem--
			case strings.HasPrefix(line, "-"):
				addLine(out, oldPath, "old", oldN, line[1:])
				oldN++
				oldRem--
			default:
				// 上下文行（含只有前缀空格的空行）。
				if oldRem > 0 && newRem > 0 {
					text := strings.TrimPrefix(line, " ")
					addLine(out, oldPath, "old", oldN, text)
					addLine(out, newPath, "new", newN, text)
					oldN++
					newN++
					oldRem--
					newRem--
				}
			}
			if oldRem <= 0 && newRem <= 0 {
				inHunk = false
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			oldPath, newPath = "", ""
		case strings.HasPrefix(line, "--- "):
			oldPath = patchPath(line[4:])
		case strings.HasPrefix(line, "+++ "):
			newPath = patchPath(line[4:])
		case strings.HasPrefix(line, "@@ "):
			os, oc, ns, nc, ok := parseHunk(line)
			if !ok {
				continue
			}
			for _, p := range []string{oldPath, newPath} {
				if p == "" || p == "/dev/null" {
					continue
				}
				if out[p] == nil {
					out[p] = map[string][]sideLine{}
				}
			}
			oldN, newN, oldRem, newRem = os, ns, oc, nc
			inHunk = oldRem > 0 || newRem > 0
		}
	}
	return out
}

// addLine 记一行；/dev/null 与空路径（新增文件的 old 侧等）直接跳过。
func addLine(m map[string]map[string][]sideLine, path, side string, num int, text string) {
	if path == "" || path == "/dev/null" {
		return
	}
	if m[path] == nil {
		m[path] = map[string][]sideLine{}
	}
	m[path][side] = append(m[path][side], sideLine{Num: num, Text: text})
}

// patchPath 去掉 a/ b/ 前缀、引号与行尾时间戳。
func patchPath(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\t'); i >= 0 {
		s = s[:i]
	}
	if strings.HasPrefix(s, `"`) {
		if u, err := strconv.Unquote(s); err == nil {
			s = u
		}
	}
	if s == "/dev/null" {
		return s
	}
	if len(s) > 2 && (s[:2] == "a/" || s[:2] == "b/") {
		s = s[2:]
	}
	return s
}

// parseHunk 解析 "@@ -1,3 +1,4 @@" 的两侧起始行与行数（缺省行数为 1）。
func parseHunk(line string) (oldStart, oldCount, newStart, newCount int, ok bool) {
	f := strings.Fields(strings.TrimPrefix(line, "@@ "))
	if len(f) < 2 {
		return 0, 0, 0, 0, false
	}
	if oldStart, oldCount, ok = parseHunkRange(f[0]); !ok {
		return 0, 0, 0, 0, false
	}
	if newStart, newCount, ok = parseHunkRange(f[1]); !ok {
		return 0, 0, 0, 0, false
	}
	return oldStart, oldCount, newStart, newCount, true
}

func parseHunkRange(s string) (start, count int, ok bool) {
	s = strings.TrimLeft(s, "-+")
	a, b, has := strings.Cut(s, ",")
	start, err := strconv.Atoi(a)
	if err != nil {
		return 0, 0, false
	}
	count = 1
	if has {
		if count, err = strconv.Atoi(b); err != nil {
			return 0, 0, false
		}
	}
	return start, count, true
}

// relocate 把上一轮的批注搬到本轮：先按行号取上一轮那行的文本，
// 再在本轮同一侧的 patch 行里找同样文本；找到多行时取行号最近的，找不到就转 outdated。
func relocate(old, cur *Diff, cs []Comment) []Comment {
	oldMap, newMap := sideLines(old.Patch), sideLines(cur.Patch)
	out := make([]Comment, 0, len(cs))
	for _, c := range cs {
		c.BaseSHA = cur.BaseSHA
		text, ok := oldTextAt(oldMap, c.Path, c.Side, c.Line)
		if !ok {
			c.Status = CommentOutdated
			out = append(out, c)
			continue
		}
		num, ok := nearestLine(newMap[c.Path][c.Side], text, c.Line)
		if !ok {
			c.Status = CommentOutdated
			out = append(out, c)
			continue
		}
		c.Line = num
		out = append(out, c)
	}
	return out
}

func oldTextAt(m map[string]map[string][]sideLine, path, side string, line int) (string, bool) {
	for _, l := range m[path][side] {
		if l.Num == line {
			return l.Text, true
		}
	}
	return "", false
}

// nearestLine 在候选行里找文本相同且行号离 want 最近的一行。
func nearestLine(lines []sideLine, text string, want int) (int, bool) {
	best, bestGap := 0, 0
	for _, l := range lines {
		if l.Text != text {
			continue
		}
		gap := l.Num - want
		if gap < 0 {
			gap = -gap
		}
		if best == 0 || gap < bestGap {
			best, bestGap = l.Num, gap
		}
	}
	return best, best != 0
}

func insertDiff(q execer, d Diff) error {
	fj, err := json.Marshal(d.Files)
	if err != nil {
		return err
	}
	_, err = q.Exec(`INSERT INTO diffs(id,repo,machine,range,base_sha,head_sha,patch,files_json,bytes,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`,
		d.ID, d.Repo, d.Machine, d.Range, d.BaseSHA, d.HeadSHA, d.Patch, string(fj), d.Bytes, d.CreatedAt)
	return err
}

func loadDiff(q execer, id string) (Diff, error) {
	var d Diff
	var fj string
	err := q.QueryRow(`SELECT id,repo,machine,range,base_sha,head_sha,patch,files_json,bytes,created_at
		FROM diffs WHERE id=?`, id).
		Scan(&d.ID, &d.Repo, &d.Machine, &d.Range, &d.BaseSHA, &d.HeadSHA, &d.Patch, &fj,
			&d.Bytes, &d.CreatedAt)
	if err != nil {
		return Diff{}, err
	}
	if err := json.Unmarshal([]byte(fj), &d.Files); err != nil {
		return Diff{}, err
	}
	if d.Files == nil {
		d.Files = []DiffFile{}
	}
	d.Truncated = d.Bytes > int64(len(d.Patch))
	return d, nil
}

func loadComments(q execer, reviewID string) ([]Comment, error) {
	rows, err := q.Query(`SELECT id,review_id,anchor_json,path,side,line,base_sha,body,
		disposition,status,resolved_at,resolve_note FROM comments WHERE review_id=?
		ORDER BY path, side DESC, line, id`, reviewID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Comment{}
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func loadComment(q execer, id string) (Comment, error) {
	c, err := scanComment(q.QueryRow(`SELECT id,review_id,anchor_json,path,side,line,base_sha,body,
		disposition,status,resolved_at,resolve_note FROM comments WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Comment{}, fmt.Errorf("%s: %w", id, ErrCommentNotFound)
	}
	return c, err
}

// rowScanner 让单行与多行取值共用一份扫描代码。
type rowScanner interface {
	Scan(dest ...any) error
}

func scanComment(r rowScanner) (Comment, error) {
	var c Comment
	err := r.Scan(&c.ID, &c.ReviewID, &c.AnchorJSON, &c.Path, &c.Side, &c.Line, &c.BaseSHA,
		&c.Body, &c.Disposition, &c.Status, &c.ResolvedAt, &c.ResolveNote)
	return c, err
}
