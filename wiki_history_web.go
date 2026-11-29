package weave

import (
	"context"
	"net/http"
	"strings"
)

// wikiHistorySuffix 是页面历史页的地址后缀。
const wikiHistorySuffix = "/history"

// wikiHistoryIsPage 判断 /wiki/{path}/history 是否落在历史页上。
func wikiHistoryIsPage(p string) bool {
	return strings.HasPrefix(p, wikiURLPrefix+"/") && strings.HasSuffix(p, wikiHistorySuffix)
}

// wikiHistoryPath 从 /wiki/{path}/history 里取出页面路径。
func wikiHistoryPath(p string) (string, bool) {
	if !wikiHistoryIsPage(p) {
		return "", false
	}
	p = strings.TrimSuffix(p, wikiHistorySuffix)
	return wikiPath(p)
}

// wikiHistoryPage 是历史页的视图。
type wikiHistoryPage struct {
	pageCommon
	Path    string
	Title   string
	Commits []wikiCommitView
	Total   int
	// HasHistory 决定页面上是否露出「历史」入口：只有一个 commit 时不显示。
	HasHistory bool
}

// wikiCommitView 是历史列表里的一条 commit。
type wikiCommitView struct {
	Hash    string
	Short   string
	Author  string
	When    string
	Subject string
	Add     int
	Del     int
	// Diff 是把这个 commit 对该文件的 patch 交给 review 已有的解析函数得到的行。
	Diff []diffFileView
	// Empty 为真表示这个 commit 对该文件没有内容行（重命名或权限变更）。
	Empty bool
}

// handleWikiHistory 渲染 `/wiki/{path}/history`：commit 列表，点开看该 commit 的 diff。
func (s *Server) handleWikiHistory(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	wk := s.wiki()
	pg, err := wk.Read(p)
	if err != nil {
		s.renderError(ctx, w, http.StatusNotFound, "页面 "+p+" 不存在")
		return
	}
	commits, err := wikiFileHistory(wk.Dir, pg.Path)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, "取页面历史失败: "+err.Error())
		return
	}
	v := wikiHistoryPage{
		pageCommon: s.common(ctx, r, pg.Title+" 的历史"),
		Path:       pg.Path,
		Title:      pg.Title,
		Total:      len(commits),
		HasHistory: len(commits) > 1,
	}
	for _, c := range commits {
		cv := wikiCommitView{Hash: c.Hash, Short: shortHash(c.Short), Author: c.Author,
			When: fmtTS(c.When.UTC().Format(tsLayout)), Subject: c.Subject, Add: c.Add, Del: c.Del}
		if strings.TrimSpace(c.Patch) != "" {
			cv.Diff, _ = parsePatchView(&Diff{Patch: c.Patch}, nil)
		}
		cv.Empty = len(cv.Diff) == 0
		v.Commits = append(v.Commits, cv)
	}
	s.render(w, http.StatusOK, webTmplWikiHistory, v)
}

// wikiHistoryURL 给出页面的历史页地址；该文件只有一个 commit 时返回空串，
// 页面右上角的「历史」入口据此决定是否露出。
func (s *Server) wikiHistoryURL(p string) string {
	commits, err := wikiFileHistory(s.wiki().Dir, p)
	if err != nil || len(commits) < 2 {
		return ""
	}
	return wikiURLPrefix + "/" + p + wikiHistorySuffix
}
