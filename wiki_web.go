package weave

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// wikiURLPrefix 是 wiki 页面在 Web 上的前缀。
const wikiURLPrefix = "/wiki"

// 页面上两个批注写入口的后缀：新增批注与标记已解决。
const (
	wikiCommentSuffix = "/comment"
	wikiResolveSuffix = "/resolve"
	wikiRenameSuffix  = "/rename"
)

// 收件箱的两个写入口后缀：发布与删除。
const (
	wikiPublishSuffix = "/publish"
	wikiDeleteSuffix  = "/delete"
)

// wikiConfirmSuffix 是「确认结论」的写入口后缀。
// 与 publish 相邻但不共用后缀：发布说的是「有出处」，确认说的是「人已核过」。
const wikiConfirmSuffix = "/confirm"

// isWikiAction 判断 POST 是否打在写入口上。
// 编辑入口的 GET 与 POST 同路径，后缀都算写入口，POST 由 wikiEditPath 单独认。
func isWikiAction(p string) bool {
	if !strings.HasPrefix(p, wikiURLPrefix+"/") {
		return false
	}
	for _, suf := range []string{wikiCommentSuffix, wikiResolveSuffix, wikiRenameSuffix, wikiPublishSuffix, wikiDeleteSuffix, wikiConfirmSuffix, wikiEditSuffix} {
		if strings.HasSuffix(p, suf) {
			return true
		}
	}
	return false
}

// wikiPageOf 剥掉写入口后缀，返回页面路径。
func wikiPageOf(p string) string {
	for _, suf := range []string{wikiCommentSuffix, wikiResolveSuffix, wikiRenameSuffix, wikiPublishSuffix, wikiDeleteSuffix, wikiConfirmSuffix, wikiEditSuffix} {
		if strings.HasSuffix(p, suf) {
			return strings.TrimSuffix(p, suf)
		}
	}
	return p
}

// wikiEditPath 从 /wiki/{path}/edit 里取出页面路径，编辑页的 GET 与 POST 共用它。
func wikiEditPath(p string) (string, bool) {
	if !strings.HasPrefix(p, wikiURLPrefix+"/") || !strings.HasSuffix(p, wikiEditSuffix) {
		return "", false
	}
	return wikiPath(strings.TrimSuffix(p, wikiEditSuffix))
}

// wikiInboxPath 从 /wiki/{path}/{publish|delete} 里取出页面路径。
func wikiInboxPath(p string) (string, string, bool) {
	for _, suf := range []string{wikiPublishSuffix, wikiDeleteSuffix} {
		if strings.HasPrefix(p, wikiURLPrefix+"/") && strings.HasSuffix(p, suf) {
			return wikiPageOf(p), strings.TrimPrefix(suf, "/"), true
		}
	}
	return "", "", false
}

// wikiPath 从 /wiki/{path} 里取出页面路径；不是 wiki 路径时返回 false。
// 批注入口的地址剥掉后缀后仍返回页面路径。
func wikiPath(p string) (string, bool) {
	if p != wikiURLPrefix && !strings.HasPrefix(p, wikiURLPrefix+"/") {
		return "", false
	}
	if isWikiAction(p) {
		p = wikiPageOf(p)
	}
	rest := strings.TrimPrefix(p, wikiURLPrefix)
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		return "", false
	}
	if unesc, err := url.PathUnescape(rest); err == nil {
		rest = unesc
	}
	return rest, true
}

// handleWikiIndex 渲染 `/wiki`：按目录分组 + 最近修改。
// `?status=draft` 只列待确认的页面，标题改成「待确认 · N」。
func (s *Server) handleWikiIndex(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	wk := s.wiki()
	items, err := wk.List(queryValue(r, "prefix"))
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	draftsOnly := queryValue(r, "status") == PageStatusDraft
	if draftsOnly {
		kept := items[:0]
		for _, it := range items {
			if it.Status == PageStatusDraft {
				kept = append(kept, it)
			}
		}
		items = kept
	}
	p := wikiIndexPage{pageCommon: s.common(ctx, r, "wiki"), Total: len(items),
		DraftsOnly: draftsOnly, Drafts: countDraftsOf(items), Warn: queryValue(r, "warn")}
	byDir := map[string][]wikiPageView{}
	for _, it := range items {
		v := wikiPageView{Path: it.Path, Title: it.Title, Status: it.Status, Draft: it.Status == PageStatusDraft,
			Updated: fmtTS(it.UpdatedAt)}
		dir := "."
		if i := strings.LastIndexByte(it.Path, '/'); i > 0 {
			dir = it.Path[:i]
		}
		byDir[dir] = append(byDir[dir], v)
	}
	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		p.Groups = append(p.Groups, wikiGroup{Dir: d, Pages: byDir[d]})
	}
	p.Recent = append(p.Recent, topRecent(items, 8)...)
	s.render(w, http.StatusOK, webTmplWikiIndex, p)
}

// countDraftsOf 数一遍给定页面里 draft 的条数。
func countDraftsOf(items []PageInfo) int {
	n := 0
	for _, it := range items {
		if it.Status == PageStatusDraft {
			n++
		}
	}
	return n
}

// topRecent 取最近修改的若干页。
func topRecent(items []PageInfo, n int) []wikiPageView {
	sorted := append([]PageInfo(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].UpdatedAt > sorted[j].UpdatedAt })
	out := make([]wikiPageView, 0, n)
	for _, it := range sorted {
		if it.UpdatedAt == "" {
			continue
		}
		if len(out) >= n {
			break
		}
		out = append(out, wikiPageView{Path: it.Path, Title: it.Title, Status: it.Status,
			Draft: it.Status == PageStatusDraft, Updated: fmtTS(it.UpdatedAt)})
	}
	return out
}

// handleWikiPublish 把一页从 draft 发布出去，302 回待确认列表。
// 正文与 git 都不动，页面仍无 sources 时把提示写进 URL 上的 ?warn=，由列表页展示。
func (s *Server) handleWikiPublish(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	res, err := s.wiki().Publish(p)
	if err != nil {
		s.renderError(ctx, w, http.StatusNotFound, "发布 "+p+" 失败: "+err.Error())
		return
	}
	target := wikiURLPrefix + "?status=" + PageStatusDraft
	if res.NoSources {
		target += "&warn=" + url.QueryEscape("已发布 "+res.Path+"，但该页仍无 sources")
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// handleWikiDelete 删掉一页：文件、git commit 与索引一起清，302 回 wiki 列表。
func (s *Server) handleWikiDelete(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	if err := s.wiki().Delete(p); err != nil {
		s.renderError(ctx, w, http.StatusNotFound, "删除 "+p+" 失败: "+err.Error())
		return
	}
	http.Redirect(w, r, wikiURLPrefix, http.StatusFound)
}

// handleWikiConfirm 记下「人已确认这条结论」，302 回原页面。
// 拒绝确认的条件在 Wiki.Confirm 里：draft 页、或有已漂移的强引用。
func (s *Server) handleWikiConfirm(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	res, err := s.wiki().Confirm(p, AuthorOf(r))
	if err != nil {
		s.renderError(ctx, w, http.StatusConflict, "确认 "+p+" 失败: "+err.Error())
		return
	}
	http.Redirect(w, r, wikiURLPrefix+"/"+res.Path, http.StatusFound)
}

// handleWikiPage 渲染 `/wiki/{path}`：正文 + 右侧反链 + sources 列表。
func (s *Server) handleWikiPage(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	wk := s.wiki()
	pg, err := wk.Read(p)
	if err != nil {
		s.renderError(ctx, w, http.StatusNotFound, "页面 "+p+" 不存在")
		return
	}
	v := wikiDetailPage{
		pageCommon: s.common(ctx, r, pg.Title),
		Path:       pg.Path,
		Title:      pg.Title,
		Status:     pg.Status,
		Draft:      pg.Status == PageStatusDraft,
		Body:       renderWikiTitle(pg.Body, pg.Title),
		Updated:    fmtTS(pg.UpdatedAt),
		UpdatedBy:  pg.UpdatedBy,
		Hash:       pg.Hash,
		HistoryURL: s.wikiHistoryURL(pg.Path),
	}
	for _, l := range pg.Back {
		v.Backlinks = append(v.Backlinks, wikiLinkView{Path: l.From, Anchor: l.Anchor, Kind: l.Kind,
			Draft: wk.pageIsDraft(l.From)})
	}
	v.BackTitle = fmt.Sprintf("被引用 · %d", len(pg.Back))
	for _, l := range pg.Links {
		v.Links = append(v.Links, wikiLinkView{Path: l.To, Anchor: l.Anchor, Kind: l.Kind, Broken: l.Broken})
	}
	for _, src := range pg.Refs {
		sv := wikiSourceView{Ref: src.Ref, Broken: src.State == RefBroken, Drifted: src.State == RefDrifted,
			Weak: src.State == RefWeak}
		if sid, from, _, _, ok := parseSourceRef(src.Ref); ok {
			sv.SID, sv.Seq = sid, from
			sv.HasTarget = true
			sv.Href = sourceHref(sid, from)
		}
		v.Sources = append(v.Sources, sv)
		// 顶部只摆第一条漂移的具体说明：多条时 sources 区块里逐条都标了。
		if sv.Drifted && v.DriftWarn == "" {
			v.DriftWarn = driftNote(src.Ref)
		}
	}
	// 确认戳只在 published 页面上有意义：draft 页还没到「人可以认可」这一步。
	v.ConfirmedAt, v.ConfirmedBy = fmtTS(pg.ConfirmedAt), pg.ConfirmedBy
	v.Unconfirmed = pg.Status == PageStatusPublished && pg.ConfirmedAt == ""
	s.WikiCommentsInto(&v, pg)
	s.render(w, http.StatusOK, webTmplWikiPage, v)
}

// WikiCommentsInto 把页面批注填进视图：页尾线程区与块右侧的角标共用同一份数据。
func (s *Server) WikiCommentsInto(v *wikiDetailPage, pg Page) {
	v.PageURL = wikiURLPrefix + "/" + pg.Path
	v.CommentURL = v.PageURL + wikiCommentSuffix
	v.LoggedIn = s.webAuthed()
	list, err := s.wikiComments().List(pg.Path, false)
	if err != nil {
		s.logf("wiki: 取批注失败: %v", err)
		return
	}
	// 页面当前这批锚点：不在其中的批注说明段落被改过，页尾照常展示 quote 兜底。
	live := map[string]bool{}
	for _, b := range wikiBlocks(wikiSourceOf(pg.Body, pg.Title)) {
		live[b.Anchor] = true
	}
	v.Comments = buildCommentViews(list, pg.Path)
	for i := range v.Comments {
		v.Comments[i].Orphan = !live[v.Comments[i].Anchor]
	}
	v.CommentOpen = len(list)
	marks := map[string]int{}
	for _, th := range v.Comments {
		if th.Open > 0 && live[th.Anchor] {
			marks[th.Anchor] = th.Open
		}
	}
	v.Marks = marks
	if b, err := json.Marshal(marks); err == nil {
		v.MarksJSON = template.JS(b)
	}
}

// buildCommentViews 把线程转成模板视图：角标数字、锚点短形态与格式化时间。
func buildCommentViews(list []WikiComment, path string) []wikiThreadView {
	threads := ThreadsOf(list)
	out := make([]wikiThreadView, 0, len(threads))
	for _, th := range threads {
		tv := wikiThreadView{Anchor: th.Anchor, Short: shortAnchor(th.Anchor),
			Quote: th.Quote, Open: th.Open, Path: path}
		for _, c := range th.Comments {
			cv := commentViewOfWiki(c)
			for _, r := range th.Replies[c.ID] {
				cv.Replies = append(cv.Replies, commentViewOfWiki(r))
			}
			tv.Items = append(tv.Items, cv)
		}
		out = append(out, tv)
	}
	return out
}

// commentViewOfWiki 把一条批注转成模板用的形状。
func commentViewOfWiki(c WikiComment) wikiCommentView {
	return wikiCommentView{ID: c.ID, Body: c.Body, Author: c.Author,
		When: formatCommentTime(c.CreatedAt), Resolved: c.Resolved(), ParentID: c.ParentID,
		Quote: c.Quote}
}

// handleWikiCommentPost 收页面上或 CLI 提交的批注，写库后 302 回原页面并锚到 #c<id>。
func (s *Server) handleWikiCommentPost(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	wk := s.wiki()
	pg, err := wk.Read(p)
	if err != nil {
		s.renderError(ctx, w, http.StatusNotFound, "页面 "+p+" 不存在")
		return
	}
	// serveWeb 里的 checkCSRF 已经 ParseForm 过，这里直接读 PostForm。
	form := r.PostForm
	anchor := strings.TrimSpace(form.Get("anchor"))
	if anchor == "" {
		s.renderError(ctx, w, http.StatusBadRequest, "缺少 anchor")
		return
	}
	block, ok := findBlock(pg, anchor)
	if !ok {
		s.renderError(ctx, w, http.StatusBadRequest, "这个锚点在页面上不存在，请刷新页面重试")
		return
	}
	c, err := s.wikiCommentsWith(r).Add(WikiComment{
		Path: pg.Path, Anchor: block.Anchor, Quote: block.Quote,
		Body: form.Get("body"), ParentID: parseID(form.Get("parent")),
	})
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	http.Redirect(w, r, wikiURLPrefix+"/"+pg.Path+"#c"+strconv.FormatInt(c.ID, 10), http.StatusFound)
}

// handleWikiCommentResolve 标记批注已解决，302 回原页面。
func (s *Server) handleWikiCommentResolve(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	wk := s.wiki()
	pg, err := wk.Read(p)
	if err != nil {
		s.renderError(ctx, w, http.StatusNotFound, "页面 "+p+" 不存在")
		return
	}
	id := parseID(r.PostFormValue("id"))
	if err := s.wikiComments().Resolve(id); err != nil {
		s.renderError(ctx, w, http.StatusNotFound, err.Error())
		return
	}
	goTo := wikiURLPrefix + "/" + pg.Path
	if anchor := strings.TrimSpace(r.PostFormValue("anchor")); anchor != "" {
		goTo += "#a-" + anchor
	}
	http.Redirect(w, r, goTo, http.StatusFound)
}

// findBlock 按锚点在页面块里查一段，找不到返回 false。
func findBlock(pg Page, anchor string) (WikiBlock, bool) {
	for _, b := range wikiBlocks(wikiSourceOf(pg.Body, pg.Title)) {
		if b.Anchor == anchor {
			return b, true
		}
	}
	return WikiBlock{}, false
}

// sourceHref 把「会话:起始序号」拼成可回跳的地址：
// 会话页按 seq 居中开窗，再用 #e<seq> 落在该条消息上。seq 可以为 0，那是会话首条。
func sourceHref(sid int64, seq int) string {
	return "/s/" + strconv.FormatInt(sid, 10) +
		"?seq=" + strconv.Itoa(seq) + "#e" + strconv.Itoa(seq)
}

// wikiComments 返回绑定当前库的批注 store。Author 留空，由调用方按请求身份补上。
func (s *Server) wikiComments() *WikiCommentStore {
	return &WikiCommentStore{DB: s.DB, Now: s.Now}
}

// wikiCommentsWith 按本次请求的身份构造批注 store：写入的 author 只来自 token 映射。
func (s *Server) wikiCommentsWith(r *http.Request) *WikiCommentStore {
	st := s.wikiComments()
	st.Author = AuthorOf(r)
	return st
}

// parseID 把表单里的 id 解成 int64，空串与非法值都当 0。
func parseID(v string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// wiki 返回绑定当前数据目录的 wiki 句柄。
func (s *Server) wiki() *Wiki {
	return &Wiki{Dir: WikiDir(s.Data), DB: s.DB, Now: s.Now}
}

// pageIsDraft 判断反链源页是不是 draft，用于把它渲染成灰字。
func (w *Wiki) pageIsDraft(p string) bool {
	body, err := w.readFile(p)
	if err != nil {
		return false
	}
	if w.storedStatus(p) == PageStatusDraft {
		return true
	}
	_, refs := w.classifySources(body)
	return !verifiable(refs)
}

// handleWikiRename 收 POST /wiki/{path}/rename，CSRF 已由 serveWeb 校过。
// 成功 302 到新页；参数不合法或目标已存在时按 400 回原页并给出原因。
func (s *Server) handleWikiRename(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	res, err := s.wiki().Rename(p, r.PostFormValue("new_path"),
		RenameOpts{NoRedirect: r.PostFormValue("no_redirect") == "1"})
	if err == nil {
		http.Redirect(w, r, wikiURLPrefix+"/"+res.New, http.StatusFound)
		return
	}
	pg, rerr := s.wiki().Read(p)
	if rerr != nil {
		s.renderError(ctx, w, http.StatusBadRequest, "改名 "+p+" 失败: "+err.Error())
		return
	}
	s.renderWikiEditPage(ctx, w, r, pg, http.StatusBadRequest, wikiEditPage{
		Path: pg.Path, NewPath: r.PostFormValue("new_path"), Notice: "改名没有生效：" + renameReason(err),
	})
}

// renderWikiEditPage 是编辑页的三个视图字段之外的统一渲染入口：
// 正文、hash 与地址一直由这里填，调用方只给这次特有的字段。
func (s *Server) renderWikiEditPage(ctx context.Context, w http.ResponseWriter, r *http.Request, pg Page, status int, v wikiEditPage) {
	pageURL := wikiURLPrefix + "/" + pg.Path
	v.pageCommon = s.common(ctx, r, "编辑 "+pg.Title)
	v.Path, v.Title, v.Status = pg.Path, pg.Title, pg.Status
	v.Draft, v.Body, v.Hash = pg.Status == PageStatusDraft, pg.Body, pg.Hash
	v.PageURL, v.EditURL = pageURL, pageURL+wikiEditSuffix
	s.render(w, status, webTmplWikiEdit, v)
}

// renameReason 把改名失败的原因翻成一句给人看的话。
func renameReason(err error) string {
	switch {
	case errors.Is(err, ErrTargetExists):
		return "目标路径上已经有页面，改名不会覆盖它。"
	case errors.Is(err, ErrPageNotFound):
		return "这一页已经不在了。"
	}
	return err.Error()
}
