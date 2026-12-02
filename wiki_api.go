package weave

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// wikiAPIQueryMax 是写入接口允许的最大请求体。与网页编辑的 512KB 上限同源，
// 但 API 走 JSON，所以还要额外容下字段名与转义的开销。
const wikiAPIQueryMax = 1 << 20

// 页面路径在 JSON 里是 path 字段，所以不需要像 Web 那样靠后缀区分动作。
// 统一走 /v1/wiki/pages/{path}[/动作]，path 可以带斜杠（topics/retry.md）。

// wikiPagePath 从 /v1/wiki/pages/{path}[/{action}] 里取出页面路径与动作。
// 返回值 action 为空表示这是页面本身。
func wikiPagePath(p string) (page, action string, ok bool) {
	rest, found := strings.CutPrefix(p, "/v1/wiki/pages/")
	if !found || rest == "" {
		return "", "", false
	}
	// 动作是最后一段，且必须是已知的几个；否则整段都算路径的一部分。
	for _, act := range []string{"write", "patch", "rename", "publish", "confirm", "delete", "comments", "links"} {
		if suf := "/" + act; strings.HasSuffix(rest, suf) {
			return strings.TrimSuffix(rest, suf), act, true
		}
	}
	return rest, "", true
}

// isWikiAPIWrite 报告这次请求是否会对 wiki 产生写入，用于在 serve 里放行非 GET。
// 路径本身不带方法，但 DELETE 打在页面路径上就是删页，所以必须结合 method 判断。
func isWikiAPIWrite(method, p string) bool {
	switch p {
	case "/v1/wiki/pages", "/v1/wiki/publish", "/v1/wiki/rebuild":
		return true
	}
	_, act, ok := wikiPagePath(p)
	if !ok {
		return false
	}
	if act == "" {
		// 页面本身：只有 DELETE 是写。
		return method == http.MethodDelete
	}
	return act == "write" || act == "patch" || act == "rename" || act == "publish" ||
		act == "confirm" || act == "delete"
}

// isWikiCommentAPIWrite 报告这批路径里的写操作。
// 回复是写；resolve 也是写。加批注走 /v1/wiki/comments，单独判断。
func isWikiCommentAPIWrite(p string) bool {
	if p == "/v1/wiki/comments" || p == "/v1/wiki/comments/resolve" {
		return true
	}
	if _, act, ok := wikiCommentAPIPath(p); ok && act == "reply" {
		return true
	}
	return false
}

// handleWikiAPI 分发 /v1/wiki 下的全部读写。
func (s *Server) handleWikiAPI(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case p == "/v1/wiki" || p == "/v1/wiki/":
		s.wikiAPIList(ctx, w, r)
	case p == "/v1/wiki/lint":
		s.wikiAPILint(ctx, w, r)
	case p == "/v1/wiki/publish":
		s.wikiAPIPublishAll(ctx, w, r)
	case p == "/v1/wiki/rebuild":
		s.wikiAPIRebuild(ctx, w, r)
	case p == "/v1/wiki/comments" && r.Method == http.MethodPost:
		s.wikiAPICommentAdd(ctx, w, r)
	case p == "/v1/wiki/comments/resolve" && r.Method == http.MethodPost:
		s.wikiAPICommentResolve(ctx, w, r)
	case strings.HasPrefix(p, "/v1/wiki/comments/"):
		id, act, ok := wikiCommentAPIPath(p)
		if !ok || act != "reply" {
			writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+p)
			return
		}
		s.wikiAPICommentReply(ctx, w, r, id)
	case strings.HasPrefix(p, "/v1/wiki/pages"):
		s.wikiAPIPage(ctx, w, r)
	default:
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+p)
	}
}

// wikiCommentAPIPath 从 /v1/wiki/comments/{id}/{action} 里取出 id 与动作。
func wikiCommentAPIPath(p string) (int64, string, bool) {
	rest, ok := strings.CutPrefix(p, "/v1/wiki/comments/")
	if !ok || rest == "" {
		return 0, "", false
	}
	head, act, _ := strings.Cut(rest, "/")
	n, err := strconv.ParseInt(head, 10, 64)
	if err != nil || n <= 0 {
		return 0, "", false
	}
	return n, act, true
}

// wikiAPIList 输出 /v1/wiki?prefix=topics/：页面清单。
func (s *Server) wikiAPIList(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	prefix := r.URL.Query().Get("prefix")
	items, err := s.wiki().List(prefix)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if items == nil {
		items = []PageInfo{}
	}
	writeJSON(w, struct {
		Total int        `json:"total"`
		Pages []PageInfo `json:"pages"`
	}{len(items), items})
}

// wikiAPILint 输出 /v1/wiki/lint：四类问题清单。?fix=1 顺手降级。
func (s *Server) wikiAPILint(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	fix := r.URL.Query().Get("fix") == "1"
	rep, err := s.wiki().Lint(fix)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, rep)
}

// wikiAPIPage 按动作分发到单页的读或写。
func (s *Server) wikiAPIPage(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	page, action, ok := wikiPagePath(r.URL.Path)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+r.URL.Path)
		return
	}
	// 路径里的中文是 URL 编码过的；解不开就按原样当路径。
	if u, err := url.PathUnescape(page); err == nil {
		page = u
	}
	if action == "" && r.Method == http.MethodPost {
		action = "write"
	}
	// DELETE 打在页面路径上就是删页，与 POST .../delete 等价。
	if action == "" && r.Method == http.MethodDelete {
		s.wikiAPIPageDelete(ctx, w, r, page)
		return
	}
	switch action {
	case "":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "bad_request",
				"GET /v1/wiki/pages/{path}；写入用 POST /v1/wiki/pages/{path}/write")
			return
		}
		s.wikiAPIPageRead(ctx, w, r, page)
	case "write":
		s.wikiAPIPageWrite(ctx, w, r, page)
	case "patch":
		s.wikiAPIPagePatch(ctx, w, r, page)
	case "rename":
		s.wikiAPIPageRename(ctx, w, r, page)
	case "publish":
		s.wikiAPIPagePublish(ctx, w, r, page)
	case "confirm":
		s.wikiAPIPageConfirm(ctx, w, r, page)
	case "delete":
		s.wikiAPIPageDelete(ctx, w, r, page)
	case "comments":
		s.wikiAPIPageComments(ctx, w, r, page)
	case "links":
		s.wikiAPIPageLinks(ctx, w, r, page)
	default:
		writeError(w, http.StatusNotFound, "not_found", "unknown action "+action)
	}
}

// wikiPageJSON 是单页的 API 形状：在 Page 之外补两样东西——
//   - html：服务端渲染好的正文。独立前端不必在 JS 里复刻 markdown、
//     图表围栏与批注锚点，直接把这段 HTML 塞进容器即可。
//   - comments：这一页的段落批注（默认只给未解决的）。
type wikiPageJSON struct {
	Page
	HTML     template.HTML `json:"html"`
	Comments []WikiComment `json:"comments,omitempty"`
}

// wikiAPIPageRead 输出一页正文、链接、sources 与渲染后的 HTML。
func (s *Server) wikiAPIPageRead(ctx context.Context, w http.ResponseWriter, r *http.Request, page string) {
	pg, err := s.wiki().Read(page)
	if err != nil {
		writeWikiPageError(w, page, err)
		return
	}
	out := wikiPageJSON{Page: pg, HTML: renderWikiTitle(pg.Body, pg.Title)}
	// ?comments=all 连已解决的一起给；缺省只看未解决的。
	all := r.URL.Query().Get("comments") == "all"
	if cs, err := s.wikiComments().List(pg.Path, all); err == nil {
		out.Comments = cs
	}
	writeJSON(w, out)
}

// wikiAPIPageComments 输出一页的批注清单。
func (s *Server) wikiAPIPageComments(ctx context.Context, w http.ResponseWriter, r *http.Request, page string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "comments 只接受 GET")
		return
	}
	all := r.URL.Query().Get("all") == "1"
	cs, err := s.wikiComments().List(page, all)
	if err != nil {
		writeWikiPageError(w, page, err)
		return
	}
	if cs == nil {
		cs = []WikiComment{}
	}
	writeJSON(w, struct {
		Path     string        `json:"path"`
		Comments []WikiComment `json:"comments"`
	}{page, cs})
}

// wikiWriteBody 是写入接口共用的请求体。
// 署名不从请求体取：写操作的 author 只来自 token 映射（见 AuthorOf）。
type wikiWriteBody struct {
	Body         string   `json:"body"`
	BaseHash     string   `json:"base_hash"`
	Sources      []string `json:"sources"`
	Force        bool     `json:"force"`
	ForcePublish bool     `json:"force_publish"`
	// Agent 为真时把这次写入记成 agent 的手笔；缺省按人。
	Agent bool `json:"agent"`
}

// decodeJSON 读请求体并解成 v。限制大小，避免一个请求把内存打满。
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, wikiAPIQueryMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求体不是合法 JSON: "+err.Error())
		return false
	}
	return true
}

// wikiAPIPageWrite 整页写入：POST /v1/wiki/pages/{path}/write。
func (s *Server) wikiAPIPageWrite(ctx context.Context, w http.ResponseWriter, r *http.Request, page string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "write 只接受 POST")
		return
	}
	var b wikiWriteBody
	if !decodeJSON(w, r, &b) {
		return
	}
	if strings.TrimSpace(b.Body) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "正文不能为空")
		return
	}
	res, err := s.wiki().Write(WriteOpts{
		Path: page, Body: SourcesWithFlag(b.Body, b.Sources), BaseHash: b.BaseHash,
		Agent: b.Agent, Force: b.Force, ForcePublish: b.ForcePublish,
		Author: AuthorOf(r),
	})
	if err != nil {
		writeWikiWriteError(w, page, err)
		return
	}
	writeJSON(w, res)
}

// wikiPatchBody 是局部替换的请求体。
type wikiPatchBody struct {
	Replace  string `json:"replace"`
	With     string `json:"with"`
	BaseHash string `json:"base_hash"`
	Agent    bool   `json:"agent"`
}

// wikiAPIPagePatch 按字面替换局部内容：POST /v1/wiki/pages/{path}/patch。
func (s *Server) wikiAPIPagePatch(ctx context.Context, w http.ResponseWriter, r *http.Request, page string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "patch 只接受 POST")
		return
	}
	var b wikiPatchBody
	if !decodeJSON(w, r, &b) {
		return
	}
	if b.Replace == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "replace 不能为空")
		return
	}
	wk := s.wiki()
	res, err := wk.Patch(page, b.Replace, b.With, b.BaseHash, b.Agent)
	if err != nil {
		writeWikiWriteError(w, page, err)
		return
	}
	writeJSON(w, res)
}

// wikiRenameBody 是改名的请求体。new_path 是必填的目标路径。
type wikiRenameBody struct {
	NewPath    string `json:"new_path"`
	NoRedirect bool   `json:"no_redirect"`
}

// wikiAPIPageRename 改名并改写双链：POST /v1/wiki/pages/{path}/rename。
func (s *Server) wikiAPIPageRename(ctx context.Context, w http.ResponseWriter, r *http.Request, page string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "rename 只接受 POST")
		return
	}
	var b wikiRenameBody
	if !decodeJSON(w, r, &b) {
		return
	}
	if strings.TrimSpace(b.NewPath) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "new_path 不能为空")
		return
	}
	res, err := s.wiki().Rename(page, b.NewPath, RenameOpts{NoRedirect: b.NoRedirect})
	if err != nil {
		if errors.Is(err, ErrTargetExists) {
			writeError(w, http.StatusConflict, "conflict", err.Error())
			return
		}
		writeWikiWriteError(w, page, err)
		return
	}
	writeJSON(w, res)
}

// wikiAPIPagePublish 把 draft 改回 published：POST /v1/wiki/pages/{path}/publish。
func (s *Server) wikiAPIPagePublish(ctx context.Context, w http.ResponseWriter, r *http.Request, page string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "publish 只接受 POST")
		return
	}
	res, err := s.wiki().Publish(page)
	if err != nil {
		writeWikiWriteError(w, page, err)
		return
	}
	writeJSON(w, res)
}

// wikiAPIPageConfirm 记下「人已核对」：POST /v1/wiki/pages/{path}/confirm。
// 引用的内容漂了会拒绝，并把漂移的引用逐条返回，调用方据此去修 sources。
func (s *Server) wikiAPIPageConfirm(ctx context.Context, w http.ResponseWriter, r *http.Request, page string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "confirm 只接受 POST")
		return
	}
	by := AuthorOf(r)
	res, err := s.wiki().Confirm(page, by)
	if err != nil {
		// 漂移是「状态对不上」，用 409 让调用方知道要修引用而不是重试。
		status := http.StatusBadRequest
		if len(res.Drifted) > 0 {
			status = http.StatusConflict
		}
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			Drifted []string `json:"drifted_sources"`
		}
		body.Error.Code = "confirm_refused"
		body.Error.Message = err.Error()
		body.Drifted = res.Drifted
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		writeJSON(w, body)
		return
	}
	writeJSON(w, res)
}

// wikiAPIPageDelete 删掉一页：DELETE /v1/wiki/pages/{path} 或 POST .../delete。
func (s *Server) wikiAPIPageDelete(ctx context.Context, w http.ResponseWriter, r *http.Request, page string) {
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "delete 只接受 DELETE 或 POST")
		return
	}
	if err := s.wiki().Delete(page); err != nil {
		writeWikiPageError(w, page, err)
		return
	}
	writeJSON(w, struct {
		Deleted bool   `json:"deleted"`
		Path    string `json:"path"`
	}{true, page})
}

// wikiApproveBody 是批量发布的请求体。
type wikiApproveBody struct {
	Prefix string `json:"prefix"`
}

// wikiAPIPublishAll 批量把 draft 改回 published：POST /v1/wiki/publish。
// prefix 收窄范围，与 CLI 的 --all --prefix 同义。
func (s *Server) wikiAPIPublishAll(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "publish 只接受 POST")
		return
	}
	var b wikiApproveBody
	if r.ContentLength > 0 && !decodeJSON(w, r, &b) {
		return
	}
	list, err := s.wiki().PublishPrefix(b.Prefix)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if list == nil {
		list = []PublishResult{}
	}
	writeJSON(w, struct {
		Total     int             `json:"total"`
		Published []PublishResult `json:"published"`
	}{len(list), list})
}

// wikiAPIRebuild 从磁盘重建派生索引：POST /v1/wiki/rebuild。
// 这是运维动作，危险点在它按磁盘内容重算状态，所以显式要一次 POST。
func (s *Server) wikiAPIRebuild(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "rebuild 只接受 POST")
		return
	}
	n, err := s.wiki().Rebuild()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, struct {
		Rebuilt int `json:"rebuilt"`
	}{n})
}

// wikiAPIPageLinks 输出一页的出链与反链：GET /v1/wiki/pages/{path}/links。
func (s *Server) wikiAPIPageLinks(ctx context.Context, w http.ResponseWriter, r *http.Request, page string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "links 只接受 GET")
		return
	}
	pg, err := s.wiki().Read(page)
	if err != nil {
		writeWikiPageError(w, page, err)
		return
	}
	links, back := pg.Links, pg.Back
	if links == nil {
		links = []WikiLink{}
	}
	if back == nil {
		back = []WikiLink{}
	}
	writeJSON(w, struct {
		Path      string     `json:"path"`
		Links     []WikiLink `json:"links"`
		Backlinks []WikiLink `json:"backlinks"`
	}{pg.Path, links, back})
}

// wikiCommentReplyBody 是回复批注的请求体。parent 是被回复的批注 id。
type wikiCommentReplyBody struct {
	Parent int64  `json:"parent"`
	Body   string `json:"body"`
}

// wikiAPICommentReply 回复一条批注：POST /v1/wiki/comments/{id}/reply。
// 回复就是一条 ParentID 指向原批注的批注，落点沿用原批注的段落。
func (s *Server) wikiAPICommentReply(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "reply 只接受 POST")
		return
	}
	var b wikiCommentReplyBody
	if !decodeJSON(w, r, &b) {
		return
	}
	st := s.wikiComments()
	parent, err := st.ByID(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	c, err := s.wikiCommentsWith(r).Add(WikiComment{
		Path: parent.Path, Anchor: parent.Anchor, Quote: parent.Quote,
		Body: b.Body, ParentID: id,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeJSON(w, c)
}

// wikiCommentBody 是加批注的请求体。quote 是段落开头若干字，anchor 是精确锚点，二选一。
type wikiCommentBody struct {
	Path   string `json:"path"`
	Quote  string `json:"quote"`
	Anchor string `json:"anchor"`
	Body   string `json:"body"`
	Parent int64  `json:"parent"`
}

// wikiAPICommentAdd 给一段正文挂批注：POST /v1/wiki/comments。
func (s *Server) wikiAPICommentAdd(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var b wikiCommentBody
	if !decodeJSON(w, r, &b) {
		return
	}
	if strings.TrimSpace(b.Path) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "path 不能为空")
		return
	}
	pg, err := s.wiki().Read(b.Path)
	if err != nil {
		writeWikiPageError(w, b.Path, err)
		return
	}
	block, err := wikiResolveBlock(pg, b.Anchor, b.Quote)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	c, err := s.wikiCommentsWith(r).Add(WikiComment{
		Path: pg.Path, Anchor: block.Anchor, Quote: block.Quote, Body: b.Body, ParentID: b.Parent,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeJSON(w, c)
}

// wikiCommentResolveBody 是解决批注的请求体。
type wikiCommentResolveBody struct {
	ID int64 `json:"id"`
}

// wikiAPICommentResolve 把一条批注连同它的回复标为已解决：POST /v1/wiki/comments/resolve。
func (s *Server) wikiAPICommentResolve(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var b wikiCommentResolveBody
	if !decodeJSON(w, r, &b) {
		return
	}
	if b.ID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "id 必须是正整数")
		return
	}
	if err := s.wikiComments().Resolve(b.ID); err != nil {
		if errors.Is(err, ErrWikiCommentNotFound) {
			writeError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	c, err := s.wikiComments().ByID(b.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, c)
}

// wikiResolveBlock 把 anchor 或 quote 解析成页面上的一个块。
// 两种都给时以 anchor 为准；quote 有歧义时报错让人改用 anchor，与 CLI 的行为一致。
func wikiResolveBlock(pg Page, anchor, quote string) (WikiBlock, error) {
	blocks := WikiBlocks(WikiSource(pg.Body, pg.Title))
	if a := strings.TrimSpace(anchor); a != "" {
		for _, b := range blocks {
			if b.Anchor == a {
				return b, nil
			}
		}
		return WikiBlock{}, fmt.Errorf("页面上没有锚点 %s", a)
	}
	q := strings.TrimSpace(quote)
	if q == "" {
		return WikiBlock{}, errors.New("必须给 quote（段落开头若干字）或 anchor")
	}
	hits := MatchQuote(blocks, q)
	switch len(hits) {
	case 0:
		return WikiBlock{}, fmt.Errorf("没有段落以 %q 开头", q)
	case 1:
		return hits[0], nil
	}
	return WikiBlock{}, fmt.Errorf("%q 匹配到 %d 个段落，改用 anchor 指定", q, len(hits))
}

// writeWikiPageError 把读页面的失败翻成 /v1 的错误信封。
func writeWikiPageError(w http.ResponseWriter, page string, err error) {
	if errors.Is(err, ErrPageNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "page "+page+" not found")
		return
	}
	writeError(w, http.StatusBadRequest, "bad_request", err.Error())
}

// writeWikiWriteError 把写入失败分成冲突与普通错误。
// base_hash 不匹配是最常见的一种，用 409 让调用方拿去重读再合并。
func writeWikiWriteError(w http.ResponseWriter, page string, err error) {
	var ce *ConflictError
	if errors.As(err, &ce) {
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			Path        string `json:"path"`
			CurrentHash string `json:"current_hash"`
			ChangedBy   string `json:"changed_by"`
		}
		body.Error.Code = "conflict"
		body.Error.Message = ce.Error()
		body.Path, body.CurrentHash, body.ChangedBy = ce.Path, ce.CurrentHash, ce.ChangedBy
		w.WriteHeader(http.StatusConflict)
		writeJSON(w, body)
		return
	}
	if errors.Is(err, ErrPageNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "page "+page+" not found")
		return
	}
	writeError(w, http.StatusBadRequest, "bad_request", err.Error())
}
