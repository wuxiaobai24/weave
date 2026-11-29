package weave

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
)

// wikiEditSuffix 是编辑页与提交入口的后缀：GET 渲染表单，POST 写回正文。
const wikiEditSuffix = "/edit"

// wikiEditMaxBody 是网页提交的正文上限，超过就 413。
const wikiEditMaxBody = 512 << 10

// wikiEditPage 是编辑页视图：textarea 里放磁盘上的原始正文，隐藏字段带它的 hash。
type wikiEditPage struct {
	pageCommon
	Path    string
	Title   string
	Status  string
	Draft   bool
	Body    string
	Hash    string
	PageURL string
	EditURL string
}

// wikiConflictPage 是 409 页视图：并排两栏给出两个版本，不做逐行 diff。
type wikiConflictPage struct {
	pageCommon
	Path        string
	Mine        string
	Theirs      string
	BaseHash    string
	CurrentHash string
	ChangedBy   string
	PageURL     string
	EditURL     string
}

// webHumanAuthor 是网页编辑的署名：优先取 token 映射出的身份，
// 退回 $WEAVE_AUTHOR，再退回 weave:human。
func webHumanAuthor(r *http.Request) string {
	if a := AuthorOf(r); a != "" {
		return a
	}
	if a := strings.TrimSpace(os.Getenv("WEAVE_AUTHOR")); a != "" {
		return a
	}
	return wikiAuthorHuman
}

// handleWikiEditForm 渲染 GET /wiki/{path}/edit。
func (s *Server) handleWikiEditForm(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	pg, err := s.wiki().Read(p)
	if err != nil {
		s.renderError(ctx, w, http.StatusNotFound, "页面 "+p+" 不存在")
		return
	}
	s.renderEditForm(ctx, w, r, pg, http.StatusOK)
}

// renderEditForm 输出编辑页。
func (s *Server) renderEditForm(ctx context.Context, w http.ResponseWriter, r *http.Request, pg Page, status int) {
	pageURL := wikiURLPrefix + "/" + pg.Path
	s.render(w, status, webTmplWikiEdit, wikiEditPage{
		pageCommon: s.common(ctx, r, "编辑 "+pg.Title),
		Path:       pg.Path, Title: pg.Title, Status: pg.Status,
		Draft: pg.Status == PageStatusDraft, Body: pg.Body, Hash: pg.Hash,
		PageURL: pageURL, EditURL: pageURL + wikiEditSuffix,
	})
}

// handleWikiEditPost 收 POST /wiki/{path}/edit。
//
// base_hash 是乐观锁：与磁盘不符就 409 并渲染冲突页；force=1 是不带 base_hash 的显式覆盖。
// 两者都不带时拒绝写入，避免一次没人声明的无条件覆盖。
// 人写的页面不因缺 sources 被降级成 draft，原状态照旧往下传。
func (s *Server) handleWikiEditPost(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	wk := s.wiki()
	pg, err := wk.Read(p)
	if err != nil {
		s.renderError(ctx, w, http.StatusNotFound, "页面 "+p+" 不存在")
		return
	}
	form := r.PostForm
	body := form.Get("body")
	if strings.TrimSpace(body) == "" {
		s.renderError(ctx, w, http.StatusBadRequest, "正文不能为空。想删页面请用删除。")
		return
	}
	if len(body) > wikiEditMaxBody {
		s.renderError(ctx, w, http.StatusRequestEntityTooLarge, "正文超过 512KB，请把内容拆到多页。")
		return
	}
	baseHash := strings.TrimSpace(form.Get("base_hash"))
	if baseHash == "" && form.Get("force") != "1" {
		s.renderError(ctx, w, http.StatusBadRequest, "缺少 base_hash；确实要覆盖就带上 force=1")
		return
	}
	next, err := wk.Write(WriteOpts{
		Path: pg.Path, BaseHash: baseHash,
		// auto 区块内的文字取磁盘版本，区块外取提交的版本；HTTP 上的人写就是整页落盘。
		Body: keepAutoRegion(pg.Body, body), Author: webHumanAuthor(r),
		Status: pg.Status, ForcePublish: pg.Status != PageStatusDraft, Force: true,
	})
	if err != nil {
		var ce *ConflictError
		if errors.As(err, &ce) {
			s.renderConflict(ctx, w, r, pg, body, ce)
			return
		}
		s.renderError(ctx, w, http.StatusBadRequest, "保存 "+pg.Path+" 失败: "+err.Error())
		return
	}
	http.Redirect(w, r, wikiURLPrefix+"/"+next.Path, http.StatusFound)
}

// renderConflict 输出 409 冲突页：左是提交上来的正文，右是磁盘上的现版本。
func (s *Server) renderConflict(ctx context.Context, w http.ResponseWriter, r *http.Request, pg Page, mine string, ce *ConflictError) {
	theirs := pg.Body
	if cur, err := s.wiki().Read(pg.Path); err == nil {
		theirs = cur.Body
	}
	pageURL := wikiURLPrefix + "/" + pg.Path
	s.render(w, http.StatusConflict, webTmplWikiConflict, wikiConflictPage{
		pageCommon: s.common(ctx, r, "冲突 "+pg.Title),
		Path:       pg.Path, Mine: mine, Theirs: theirs,
		BaseHash: strings.TrimSpace(r.PostFormValue("base_hash")), CurrentHash: ce.CurrentHash,
		ChangedBy: ce.ChangedBy, PageURL: pageURL, EditURL: pageURL + wikiEditSuffix,
	})
}

// keepAutoRegion 把磁盘版本里 auto 区块之间的内容搬进 submitted。
// 两边都有区块时区块内取磁盘版本；submitted 里没有区块说明人把它删了，按删除处理。
func keepAutoRegion(old, submitted string) string {
	os_, oe, ok := autoSpan(old)
	if !ok {
		return submitted
	}
	ss, se, ok := autoSpan(submitted)
	if !ok {
		return submitted
	}
	return submitted[:ss] + old[os_:oe] + submitted[se:]
}
