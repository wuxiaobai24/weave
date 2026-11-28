package weave

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// reviewURLPrefix 是评审视图的前缀。
const reviewURLPrefix = "/review"

// TODO(t-08): 表单没有 CSRF token；本机工具先不做，接入跨机写入前必须补。

// reviewPath 解析 /review/{id}、/review/{id}/comment、/review/{id}/submit。
func reviewPath(p string) (id, action string, ok bool) {
	if p != reviewURLPrefix && !strings.HasPrefix(p, reviewURLPrefix+"/") {
		return "", "", false
	}
	rest := strings.Trim(strings.TrimPrefix(p, reviewURLPrefix), "/")
	if rest == "" {
		return "", "", false
	}
	id, action, _ = strings.Cut(rest, "/")
	if id == "" {
		return "", "", false
	}
	switch action {
	case "", "comment", "submit":
		return id, action, true
	}
	return "", "", false
}

// isReviewAction 判断 POST 是否打在本票的两个写入口上。
func isReviewAction(p string) bool {
	_, action, ok := reviewPath(p)
	return ok && action != ""
}

// reviews 返回绑定当前库的 ReviewStore。
func (s *Server) reviews() *ReviewStore {
	return &ReviewStore{DB: s.DB, Author: "human", Now: s.Now}
}

// commentView 是批注在页面上的形状。
type commentView struct {
	ID          string
	Path        string
	Side        string
	Line        int
	Disposition string
	Status      string
	Body        string
	Note        string
}

func commentViewOf(c Comment) commentView {
	return commentView{ID: c.ID, Path: c.Path, Side: c.Side, Line: c.Line,
		Disposition: c.Disposition, Status: c.Status, Body: c.Body, Note: c.ResolveNote}
}

// diffLineView 是 patch 里的一行：两侧行号、符号、文本与挂在这一行的批注。
type diffLineView struct {
	Old, New int
	Sign     string
	Class    string
	Text     string
	Path     string
	Side     string
	Line     int
	Comments []commentView
}

// hunkView 是一个 @@ 块。
type hunkView struct {
	Header string
	Lines  []diffLineView
}

// diffFileView 是一个文件的分段。
type diffFileView struct {
	Path  string
	Add   int
	Del   int
	Note  string
	Hunks []hunkView
}

// anchorKey 是批注锚点的键。
func anchorKey(path, side string, line int) string {
	return path + "\x00" + side + "\x00" + strconv.Itoa(line)
}

// parsePatchView 把 patch 拆成按文件、按 hunk 的有序行，并把批注挂到对应行。
// 挂不上任何行的批注（outdated 或落在截断之后的）原样返回，由调用方另区展示。
func parsePatchView(d *Diff, comments []Comment) ([]diffFileView, []commentView) {
	attach := map[string][]commentView{}
	for _, c := range comments {
		attach[anchorKey(c.Path, c.Side, c.Line)] = append(attach[anchorKey(c.Path, c.Side, c.Line)],
			commentViewOf(c))
	}
	used := map[string]bool{}
	files := []diffFileView{}
	var (
		cur     *diffFileView
		hunk    *hunkView
		oldPath string
		oldN    int
		newN    int
		oldRem  int
		newRem  int
		inHunk  bool
	)

	newFile := func() *diffFileView {
		files = append(files, diffFileView{})
		return &files[len(files)-1]
	}
	// appendLine 记一行并把锚在它上面的批注挂进来；extra 是额外的锚点键（上下文行的 old 侧）。
	appendLine := func(v diffLineView, extra ...string) {
		v.Path = cur.Path
		seen := map[string]bool{}
		for _, k := range append([]string{anchorKey(v.Path, v.Side, v.Line)}, extra...) {
			for _, c := range attach[k] {
				if seen[c.ID] {
					continue
				}
				seen[c.ID] = true
				v.Comments = append(v.Comments, c)
				used[c.ID] = true
			}
		}
		hunk.Lines = append(hunk.Lines, v)
	}

	for _, line := range strings.Split(d.Patch, "\n") {
		if inHunk {
			switch {
			case strings.HasPrefix(line, `\`):
				// \ No newline at end of file
			case strings.HasPrefix(line, "+"):
				appendLine(diffLineView{New: newN, Sign: "+", Class: "l-add", Text: line[1:],
					Side: "new", Line: newN})
				newN++
				newRem--
			case strings.HasPrefix(line, "-"):
				appendLine(diffLineView{Old: oldN, Sign: "-", Class: "l-del", Text: line[1:],
					Side: "old", Line: oldN})
				oldN++
				oldRem--
			default:
				if oldRem > 0 && newRem > 0 {
					text := strings.TrimPrefix(line, " ")
					appendLine(diffLineView{Old: oldN, New: newN, Sign: " ", Class: "l-ctx", Text: text,
						Side: "new", Line: newN}, anchorKey(cur.Path, "old", oldN))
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
			cur = newFile()
			hunk = nil
			oldPath = ""
			// 二进制与纯重命名的 patch 没有 ---/+++ 行，路径只能从这一行取。
			if _, b, ok := splitGitHeader(strings.TrimPrefix(line, "diff --git ")); ok && b != "/dev/null" {
				cur.Path = b
			}
		case strings.HasPrefix(line, "Binary files "):
			if cur != nil {
				cur.Note = "二进制文件，没有可渲染的行"
			}
		case strings.HasPrefix(line, "--- "):
			oldPath = patchPath(line[4:])
			if cur == nil {
				cur = newFile()
			}
			if cur.Path == "" && oldPath != "/dev/null" {
				cur.Path = oldPath
			}
		case strings.HasPrefix(line, "+++ "):
			p := patchPath(line[4:])
			if cur == nil {
				cur = newFile()
			}
			if p == "" || p == "/dev/null" {
				cur.Path = oldPath
			} else {
				cur.Path = p
			}
		case strings.HasPrefix(line, "@@ "):
			os, oc, ns, nc, ok := parseHunk(line)
			if !ok {
				continue
			}
			if cur == nil {
				cur = newFile()
			}
			cur.Hunks = append(cur.Hunks, hunkView{Header: strings.TrimSpace(line)})
			hunk = &cur.Hunks[len(cur.Hunks)-1]
			oldN, newN, oldRem, newRem = os, ns, oc, nc
			inHunk = oldRem > 0 || newRem > 0
		}
	}

	out := make([]diffFileView, 0, len(files))
	for _, f := range files {
		if f.Path == "" {
			continue
		}
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				switch l.Sign {
				case "+":
					f.Add++
				case "-":
					f.Del++
				}
			}
		}
		if f.Note == "" && len(f.Hunks) == 0 {
			f.Note = "没有内容行（重命名或权限变更）"
		}
		out = append(out, f)
	}
	orphans := []commentView{}
	for _, c := range comments {
		if !used[c.ID] {
			orphans = append(orphans, commentViewOf(c))
		}
	}
	return out, orphans
}

// splitGitHeader 把 "a/x b/y" 拆成两侧路径；重命名且带空格时按最右的 " b/" 切。
func splitGitHeader(rest string) (oldPath, newPath string, ok bool) {
	i := strings.LastIndex(rest, " b/")
	if i < 0 {
		f := strings.Fields(rest)
		if len(f) != 2 {
			return "", "", false
		}
		return patchPath(f[0]), patchPath(f[1]), true
	}
	return patchPath(rest[:i]), patchPath(rest[i+1:]), true
}

// reviewRow 是 /reviews 列表的一行。
type reviewRow struct {
	ID       string
	Round    int
	Status   string
	Verdict  string
	Repo     string
	Range    string
	Files    int
	Open     int
	Total    int
	Created  string
	When     string
	Summary  string
	TargetID string
}

// reviewsPage 是 /reviews 页面。
type reviewsPage struct {
	pageCommon
	Rows  []reviewRow
	Total int
}

// reviewPage 是 /review/{id} 页面。
type reviewPage struct {
	pageCommon
	ID         string
	CommentURL string
	SubmitURL  string
	Round      int
	Status     string
	Verdict    string
	Summary    string
	Author     string
	Repo       string
	Range      string
	Base       string
	Head       string
	Created    string
	Submitted  string
	NFiles     int
	Add        int
	Del        int
	Open       int
	Total      int
	Truncated  bool
	ReadOnly   bool
	Verdicts   []verdictOption
	Diff       []diffFileView
	Orphans    []commentView
	Error      string
}

// verdictOption 是 verdict 单选的一项。
type verdictOption struct {
	Value string
	Label string
}

// handleWebReviews 渲染 `/reviews`：状态 / verdict / 文件数 / 批注数 / 时间。
func (s *Server) handleWebReviews(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	items, err := s.reviews().List("")
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	counts, repos, ranges := reviewMeta(s.DB)
	p := reviewsPage{pageCommon: s.common(ctx, r, "review"), Total: len(items)}
	for _, it := range items {
		p.Rows = append(p.Rows, reviewRow{
			ID: it.ID, Round: it.Round, Status: it.Status, Verdict: orDashText(it.Verdict),
			Repo: repos[it.ID], Range: ranges[it.ID], Files: counts[it.ID],
			Open: it.Open, Total: it.Total, Created: fmtTS(it.CreatedAt),
			When: fmtTS(it.SubmittedAt), Summary: it.Summary, TargetID: it.TargetID,
		})
	}
	s.render(w, http.StatusOK, webTmplReviews, p)
}

// reviewMeta 取每条 review 本轮 diff 的文件数、仓库与区间，供列表页展示。
func reviewMeta(db *sql.DB) (files map[string]int, repos, ranges map[string]string) {
	files, repos, ranges = map[string]int{}, map[string]string{}, map[string]string{}
	rows, err := db.Query(`SELECT r.id, d.repo, d.range, d.files_json FROM reviews r
		JOIN diffs d ON d.id=r.target_id`)
	if err != nil {
		return files, repos, ranges
	}
	defer rows.Close()
	for rows.Next() {
		var id, repo, rng, fj string
		if err := rows.Scan(&id, &repo, &rng, &fj); err != nil {
			return files, repos, ranges
		}
		var fs []DiffFile
		if json.Unmarshal([]byte(fj), &fs) == nil {
			files[id] = len(fs)
		}
		repos[id], ranges[id] = repo, rng
	}
	return files, repos, ranges
}

// handleWebReview 分发 /review/{id} 的读写：页面、加批注、提交。
func (s *Server) handleWebReview(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	id, action, ok := reviewPath(r.URL.Path)
	if !ok {
		s.renderError(ctx, w, http.StatusNotFound, "没有这个页面")
		return
	}
	if r.Method == http.MethodPost {
		switch action {
		case "comment":
			s.handleReviewComment(ctx, w, r, id)
		case "submit":
			s.handleReviewSubmit(ctx, w, r, id)
		default:
			s.renderError(ctx, w, http.StatusMethodNotAllowed, "这个地址只接受 GET")
		}
		return
	}
	if action != "" {
		s.renderError(ctx, w, http.StatusNotFound, "没有这个页面")
		return
	}
	s.renderReview(ctx, w, r, id, http.StatusOK, "")
}

// handleReviewComment 处理行内批注表单：成功 302 回原页，校验失败 400 并把原因显示出来。
func (s *Server) handleReviewComment(ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	if err := r.ParseForm(); err != nil {
		s.renderReview(ctx, w, r, id, http.StatusBadRequest, "表单格式不正确")
		return
	}
	line, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("line")))
	if err != nil {
		s.renderReview(ctx, w, r, id, http.StatusBadRequest, "line 必须是整数")
		return
	}
	_, err = s.reviews().AddComment(id, Comment{
		Path:        strings.TrimSpace(r.PostFormValue("path")),
		Side:        strings.TrimSpace(r.PostFormValue("side")),
		Line:        line,
		Disposition: strings.TrimSpace(r.PostFormValue("disposition")),
		Body:        strings.TrimSpace(r.PostFormValue("body")),
	})
	if err != nil {
		s.renderReview(ctx, w, r, id, http.StatusBadRequest, err.Error())
		return
	}
	http.Redirect(w, r, reviewURLPrefix+"/"+id, http.StatusFound)
}

// handleReviewSubmit 处理底部提交表单。
func (s *Server) handleReviewSubmit(ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	if err := r.ParseForm(); err != nil {
		s.renderReview(ctx, w, r, id, http.StatusBadRequest, "表单格式不正确")
		return
	}
	_, err := s.reviews().Submit(id, strings.TrimSpace(r.PostFormValue("verdict")),
		strings.TrimSpace(r.PostFormValue("summary")))
	if err != nil {
		s.renderReview(ctx, w, r, id, http.StatusBadRequest, err.Error())
		return
	}
	http.Redirect(w, r, reviewURLPrefix+"/"+id, http.StatusFound)
}

// renderReview 渲染一条 review：元信息 + 分文件 diff + 行内批注 + 提交区。
func (s *Server) renderReview(ctx context.Context, w http.ResponseWriter, r *http.Request, id string, code int, msg string) {
	rv, err := s.reviews().Show(id)
	if err != nil {
		if errors.Is(err, ErrReviewNotFound) {
			s.renderError(ctx, w, http.StatusNotFound, "review "+id+" 不存在")
			return
		}
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	p := reviewPage{
		pageCommon: s.common(ctx, r, "review "+rv.ID),
		ID:         rv.ID,
		CommentURL: reviewURLPrefix + "/" + rv.ID + "/comment",
		SubmitURL:  reviewURLPrefix + "/" + rv.ID + "/submit",
		Round:      rv.Round,
		Status:     rv.Status,
		Verdict:    orDashText(rv.Verdict),
		Summary:    rv.Summary,
		Author:     rv.Author,
		Created:    fmtTS(rv.CreatedAt),
		Submitted:  fmtTS(rv.SubmittedAt),
		Total:      len(rv.Comments),
		ReadOnly:   rv.Status != ReviewDraft,
		Error:      msg,
		Verdicts: []verdictOption{
			{VerdictApprove, "approve"},
			{VerdictRequestChanges, "request changes"},
			{VerdictComment, "comment"},
		},
	}
	for _, c := range rv.Comments {
		if c.Status == CommentOpen {
			p.Open++
		}
	}
	if d := rv.Diff; d != nil {
		p.Repo, p.Range = d.Repo, d.Range
		p.Base, p.Head = shortSHA(d.BaseSHA), shortSHA(d.HeadSHA)
		p.NFiles = len(d.Files)
		p.Truncated = d.Truncated
		for _, f := range d.Files {
			p.Add += f.Add
			p.Del += f.Del
		}
		p.Diff, p.Orphans = parsePatchView(d, rv.Comments)
	}
	s.render(w, code, webTmplReview, p)
}

// orDashText 给空值一个占位符。
func orDashText(v string) string {
	if v == "" {
		return "—"
	}
	return v
}

// shortSHA 把 sha 截到 12 位，短于 12 位原样返回。
func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
