package weave

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// wikiURLPrefix 是 wiki 页面在 Web 上的前缀。
const wikiURLPrefix = "/wiki"

// wikiPath 从 /wiki/{path} 里取出页面路径；不是 wiki 路径时返回 false。
func wikiPath(p string) (string, bool) {
	if p != wikiURLPrefix && !strings.HasPrefix(p, wikiURLPrefix+"/") {
		return "", false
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
func (s *Server) handleWikiIndex(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	wk := s.wiki()
	items, err := wk.List(queryValue(r, "prefix"))
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	p := wikiIndexPage{pageCommon: s.common(ctx, r, "wiki"), Total: len(items)}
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
	}
	for _, l := range pg.Back {
		v.Backlinks = append(v.Backlinks, wikiLinkView{Path: l.From, Anchor: l.Anchor, Kind: l.Kind,
			Draft: wk.pageIsDraft(l.From)})
	}
	v.BackTitle = fmt.Sprintf("被引用 · %d", len(pg.Back))
	for _, l := range pg.Links {
		v.Links = append(v.Links, wikiLinkView{Path: l.To, Anchor: l.Anchor, Kind: l.Kind, Broken: l.Broken})
	}
	broken := map[string]bool{}
	for _, b := range pg.Broken {
		broken[b] = true
	}
	for _, src := range pg.Sources {
		sv := wikiSourceView{Ref: src, Broken: broken[src]}
		if sid, from, _, ok := parseSourceRef(src); ok {
			sv.SID, sv.Seq = sid, from
		}
		v.Sources = append(v.Sources, sv)
	}
	s.render(w, http.StatusOK, webTmplWikiPage, v)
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
	srcs, broken := w.classifySources(body)
	return !verifiable(srcs, broken)
}
