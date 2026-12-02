package weave

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// wiki 目录是页面正文的唯一真相：<data>/wiki 是一份 git 仓库。
// pages / wiki_links / pages_fts 只是派生缓存，删掉后 Rebuild 能从磁盘完整重建。

const (
	// wikiAutoStart / wikiAutoEnd 标记 agent 可重写的区段。
	wikiAutoStart = "<!-- weave:auto:start -->"
	wikiAutoEnd   = "<!-- weave:auto:end -->"
	// wikiSourcesPrefix 标记正文里的 sources 声明。
	wikiSourcesPrefix = "weave:sources"
	// wikiAuthorHuman / wikiAuthorAgent 是 git commit 的 author 名。
	wikiAuthorHuman = "weave:human"
	wikiAuthorAgent = "weave:agent"
)

// ErrPageNotFound 表示页面不存在。
var ErrPageNotFound = errors.New("page not found")

// ErrHumanRegion 表示这次写入会覆盖 auto 区之外的人写内容。
var ErrHumanRegion = errors.New("human region protected")

// PageStatusDraft / PageStatusPublished 是 pages.status 的两个取值。
const (
	PageStatusDraft     = "draft"
	PageStatusPublished = "published"
)

// ConflictError 是 base_hash 不匹配时返回的冲突，对应 HTTP 409 语义。
type ConflictError struct {
	Path        string
	CurrentHash string
	ChangedBy   string
}

func (e *ConflictError) Error() string {
	who := e.ChangedBy
	if who == "" {
		who = "unknown"
	}
	return fmt.Sprintf("409 conflict: %s 已被改动（current_hash=%s changed_by=%s）", e.Path, e.CurrentHash, who)
}

// WikiLink 是 [[target]] 的一条有向边。
type WikiLink struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Anchor string `json:"anchor"`
	Kind   string `json:"kind"`
	Broken bool   `json:"broken"`
}

// Page 是一页的完整视图。正文来自磁盘，其余字段来自派生表。
type Page struct {
	Path    string      `json:"path"`
	Hash    string      `json:"hash"`
	Title   string      `json:"title"`
	Status  string      `json:"status"`
	Body    string      `json:"body"`
	Links   []WikiLink  `json:"links"`
	Back    []WikiLink  `json:"backlinks"`
	Sources []string    `json:"sources"`
	Refs    []SourceRef `json:"source_refs"`
	Broken  []string    `json:"broken_sources"`

	UpdatedAt string `json:"updated_at"`
	UpdatedBy string `json:"updated_by"`
	// ConfirmedAt 是人确认结论的时刻，空串表示还没人确认过。
	// 它跟 Status 是两件事：有出处不等于人看过。
	ConfirmedAt string `json:"confirmed_at"`
	ConfirmedBy string `json:"confirmed_by"`
}

// SourceRef 是一条 sources 引用的原文与校验结果。
type SourceRef struct {
	Ref   string         `json:"ref"`
	State SourceRefState `json:"state"`
}

// PageInfo 是 ls 的一行。
type PageInfo struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Hash      string `json:"hash"`
	UpdatedAt string `json:"updated_at"`
	UpdatedBy string `json:"updated_by"`
	// ConfirmedAt 空串表示这一页的结论还没人确认过。
	ConfirmedAt string `json:"confirmed_at"`
	ConfirmedBy string `json:"confirmed_by"`
}

// WriteOpts 是写入参数。
//
// 状态由 sources 决定：正文声明的 sources 全部通过校验才是 published，否则 draft；
// Status 只能显式再降级为 draft，ForcePublish 显式跳过这条纪律、只留一条告警。
type WriteOpts struct {
	Path     string
	Body     string
	BaseHash string
	Sources  []string
	Status   string
	Agent    bool
	Force    bool
	Message  string
	// Author 是 git commit 与 updated_by 的署名；空串按 Agent 取 weave:human / weave:agent。
	Author string
	// ForcePublish 允许无来源页面仍标 published。
	ForcePublish bool
	// Created 仅供内部 commit 生成 message，调用方不必填。
	Created bool
}

// WriteResult 是一次写入的结果。
type WriteResult struct {
	Path    string   `json:"path"`
	Hash    string   `json:"hash"`
	Title   string   `json:"title"`
	Status  string   `json:"status"`
	Commit  string   `json:"commit"`
	Created bool     `json:"created"`
	Links   int      `json:"links"`
	Sources []string `json:"sources"`
	Warn    []string `json:"warnings"`
	Hint    []string `json:"hints"`
}

// Wiki 是 wiki 子系统的入口：磁盘 + git + 派生缓存。
type Wiki struct {
	Dir string
	DB  *sql.DB
	Now func() time.Time
}

// WikiDir 返回 <data>/wiki；data 为空时用 $HOME/.weave。
func WikiDir(data string) string {
	if data == "" {
		data = filepath.Join(homeDirOf(), ".weave")
	}
	return filepath.Join(data, "wiki")
}

func homeDirOf() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

func (w *Wiki) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// HashBody 是页面乐观锁用的摘要。
func HashBody(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// NormalizePath 把用户给的路径收敛成相对 wiki/ 的 .md 路径。
func NormalizePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return "", errors.New("页面路径不能为空")
	}
	if !strings.HasSuffix(strings.ToLower(p), ".md") {
		p += ".md"
	}
	p = path.Clean(p)
	if p == "." || strings.HasPrefix(p, "../") || p == ".." || strings.Contains(p, "/../") {
		return "", fmt.Errorf("非法页面路径 %q", p)
	}
	return p, nil
}

func (w *Wiki) abs(p string) string { return filepath.Join(w.Dir, filepath.FromSlash(p)) }

// readFile 读页面正文；不存在时返回 ErrPageNotFound。
func (w *Wiki) readFile(p string) (string, error) {
	b, err := os.ReadFile(w.abs(p))
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("%s: %w", p, ErrPageNotFound)
		}
		return "", err
	}
	return string(b), nil
}

// Read 取一页：正文、出链、反链、sources。
func (w *Wiki) Read(p string) (Page, error) {
	np, err := NormalizePath(p)
	if err != nil {
		return Page{}, err
	}
	body, err := w.readFile(np)
	if err != nil {
		return Page{}, err
	}
	pg := Page{Path: np, Hash: HashBody(body), Body: body, Title: titleOf(body, np)}
	pg.Status = PageStatusPublished
	if w.DB != nil {
		var title, status, at, by, cAt, cBy sql.NullString
		err := w.DB.QueryRow(`SELECT title, status, updated_at, updated_by, confirmed_at, confirmed_by
			FROM pages WHERE path=?`, np).
			Scan(&title, &status, &at, &by, &cAt, &cBy)
		if err == nil {
			pg.Status = orDefault(status.String, PageStatusPublished)
			pg.UpdatedAt, pg.UpdatedBy = at.String, by.String
			pg.ConfirmedAt, pg.ConfirmedBy = cAt.String, cBy.String
			if title.String != "" {
				pg.Title = title.String
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return Page{}, err
		}
	}
	pg.Links = w.linksOf(np, body)
	for i := range pg.Links {
		if _, err := os.Stat(w.abs(pg.Links[i].To)); err != nil {
			pg.Links[i].Broken = true
		}
	}
	pg.Sources, pg.Refs = w.classifySources(body)
	pg.Broken = brokenOf(pg.Refs)
	pg.Back, err = w.Backlinks(np)
	if err != nil {
		return Page{}, err
	}
	return pg, nil
}

// Backlinks 返回所有指向 p 的边。
func (w *Wiki) Backlinks(p string) ([]WikiLink, error) {
	if w.DB == nil {
		return nil, nil
	}
	rows, err := w.DB.Query(`SELECT from_path, to_path, anchor_text, kind FROM wiki_links
		WHERE to_path=? ORDER BY from_path, anchor_text`, p)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WikiLink
	for rows.Next() {
		var l WikiLink
		if err := rows.Scan(&l.From, &l.To, &l.Anchor, &l.Kind); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PublishResult 是一次发布的输出。
//
// 发布只改状态、不动正文，所以 NOSources 为真时只提示、不拦：
// 页面仍然是 draft 时写下来的那一页，人确认过就让它进列表。
type PublishResult struct {
	Path      string   `json:"path"`
	Published bool     `json:"published"`
	From      string   `json:"from"`
	Commit    string   `json:"commit"`
	Sources   []string `json:"sources"`
	// NoSources 为真表示这一页仍没有 sources 声明，返回时要提示人。
	NoSources bool `json:"no_sources"`
	// Drifted 是内容已变的强引用：发布是人的手动决定，不拦，但必须让人知道。
	Drifted []string `json:"drifted_sources"`
}

// Publish 把一页从 draft 改回 published：只动 pages.status，正文与 git 都不动。
// 已经是 published 的页面直接返回，重复发布不是错误。
func (w *Wiki) Publish(p string) (PublishResult, error) {
	var res PublishResult
	np, err := NormalizePath(p)
	if err != nil {
		return res, err
	}
	body, err := w.readFile(np)
	if err != nil {
		return res, err
	}
	res.Path, res.From = np, w.storedStatus(np)
	var refs []SourceRef
	res.Sources, refs = w.classifySources(body)
	res.NoSources = len(res.Sources) == 0
	res.Drifted = driftedOf(refs)
	if err := w.reindex(np, body, refs, WriteOpts{Status: PageStatusPublished}); err != nil {
		return res, err
	}
	res.Published = true
	return res, nil
}

// PublishPrefix 批量发布；prefix 为空时发布全部 draft。
func (w *Wiki) PublishPrefix(prefix string) ([]PublishResult, error) {
	var out []PublishResult
	items, err := w.List(prefix)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if it.Status != PageStatusDraft {
			continue
		}
		res, err := w.Publish(it.Path)
		if err != nil {
			return out, err
		}
		out = append(out, res)
	}
	return out, nil
}

// Delete 删掉一页：落盘删除 + git commit，再从派生表里清掉。
func (w *Wiki) Delete(p string) error {
	np, err := NormalizePath(p)
	if err != nil {
		return err
	}
	if _, err := w.readFile(np); err != nil {
		return err
	}
	if err := os.Remove(w.abs(np)); err != nil {
		return err
	}
	if out, err := git(w.Dir, "add", "-A", "--", np); err != nil {
		return fmt.Errorf("git add: %v: %s", err, out)
	}
	if out, err := gitAuthor(w.Dir, authorOf(WriteOpts{}), "commit", "-q", "-m", "delete "+np, "--", np); err != nil {
		return fmt.Errorf("git commit: %v: %s", err, out)
	}
	return w.unindex(np)
}

// unindex 把一页从 pages / wiki_links / pages_fts 里删干净。
func (w *Wiki) unindex(p string) error {
	if w.DB == nil {
		return nil
	}
	tx, err := w.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM pages WHERE path=?`,
		`DELETE FROM wiki_links WHERE from_path=?`,
		`DELETE FROM pages_fts WHERE path=?`,
	} {
		if _, err := tx.Exec(q, p); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CountDrafts 数一遍 draft 页面的条数，顶栏角标与列表标题都用它。
// pages 表是磁盘的派生缓存，两者状态一致，直接查表比扫目录便宜。
func (w *Wiki) CountDrafts() int {
	if w.DB != nil {
		var n int
		if err := w.DB.QueryRow(`SELECT COUNT(*) FROM pages WHERE status=?`, PageStatusDraft).Scan(&n); err == nil {
			return n
		}
	}
	items, err := w.List("")
	if err != nil {
		return 0
	}
	n := 0
	for _, it := range items {
		if it.Status == PageStatusDraft {
			n++
		}
	}
	return n
}

// List 列出 wiki/ 下的全部页面，按路径排序。
func (w *Wiki) List(prefix string) ([]PageInfo, error) {
	prefix = strings.TrimPrefix(strings.TrimSpace(prefix), "/")
	var out []PageInfo
	err := filepath.WalkDir(w.Dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		rel, err := filepath.Rel(w.Dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if prefix != "" && !strings.HasPrefix(rel, prefix) {
			return nil
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		it := PageInfo{Path: rel, Title: titleOf(string(body), rel), Hash: HashBody(string(body)), Status: PageStatusPublished}
		if w.DB != nil {
			var title, status, at, by, cAt, cBy sql.NullString
			if err := w.DB.QueryRow(`SELECT title, status, updated_at, updated_by, confirmed_at, confirmed_by
				FROM pages WHERE path=?`, rel).
				Scan(&title, &status, &at, &by, &cAt, &cBy); err == nil {
				it.Status = orDefault(status.String, PageStatusPublished)
				it.UpdatedAt, it.UpdatedBy = at.String, by.String
				it.ConfirmedAt, it.ConfirmedBy = cAt.String, cBy.String
				if title.String != "" {
					it.Title = title.String
				}
			}
		}
		out = append(out, it)
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// Write 按分区规则落盘、提交 git、刷新派生缓存。
func (w *Wiki) Write(o WriteOpts) (WriteResult, error) {
	var res WriteResult
	np, err := NormalizePath(o.Path)
	if err != nil {
		return res, err
	}
	res.Path = np
	old, oldErr := w.readFile(np)
	exists := oldErr == nil
	if oldErr != nil && !errors.Is(oldErr, ErrPageNotFound) {
		return res, oldErr
	}
	curHash := ""
	if exists {
		curHash = HashBody(old)
	}
	if o.BaseHash != "" && o.BaseHash != curHash {
		return res, &ConflictError{Path: np, CurrentHash: curHash, ChangedBy: w.lastAuthor(np)}
	}

	body := o.Body
	if exists && !o.Force {
		switch {
		case hasAutoRegion(old) && hasAutoRegion(body):
			// 两边都有 auto 区：只换标记之间的内容，标记外一律保留。
			body = mergeAuto(old, body)
		case hasAutoRegion(old):
			// 新正文没带标记：整页覆盖会连同标记外的人写内容一起抹掉。
			if o.Agent || hasHumanOutside(old) {
				return res, ErrHumanRegion
			}
		case o.Agent:
			// 旧页没有 auto 区：整页都是人写的，agent 覆写必须显式 --force。
			return res, ErrHumanRegion
		}
	}
	if exists && body == old {
		srcs, refs := w.classifySources(body)
		res.Hash, res.Title = curHash, titleOf(body, np)
		res.Sources = srcs
		res.Status = pageStatus(o.Status, refs, o.ForcePublish)
		res.Links = w.linkCount(np)
		if res.Status == PageStatusDraft && w.storedStatus(np) == PageStatusPublished {
			if err := w.reindex(np, body, refs, WriteOpts{Status: res.Status, Author: o.Author}); err != nil {
				return res, err
			}
		}
		res.Warn, res.Hint = sourceNotes(res.Status, refs, o.ForcePublish)
		return res, nil
	}
	if err := w.commit(np, body, WriteOpts{Message: o.Message, Agent: o.Agent, Author: o.Author, Created: !exists}); err != nil {
		return res, err
	}
	res.Created = !exists
	res.Hash = HashBody(body)
	res.Title = titleOf(body, np)
	srcs, refs := w.classifySources(body)
	res.Sources = srcs
	res.Status = pageStatus(o.Status, refs, o.ForcePublish)
	if err := w.reindex(np, body, refs, WriteOpts{Status: res.Status, Author: o.Author}); err != nil {
		return res, err
	}
	res.Links = w.linkCount(np)
	for _, s := range brokenOf(refs) {
		res.Warn = append(res.Warn, "broken-source: "+s)
	}
	warn, hint := sourceNotes(res.Status, refs, o.ForcePublish)
	res.Warn = append(res.Warn, warn...)
	res.Hint = append(res.Hint, hint...)
	for _, l := range w.linksOf(np, body) {
		if _, err := os.Stat(w.abs(l.To)); err != nil {
			res.Warn = append(res.Warn, "broken-link: "+l.To)
		}
	}
	return res, nil
}

// pageStatus 定下这次写入该落什么状态。
// 没有 sources、有一条校验不过（broken），或有内容的已经漂了的强引用（drifted），
// 都只能 draft；Status 可显式再降级为 draft，ForcePublish 显式破例。
// 漂了的引用不能给 published：出处指到了另一条消息，这一页的结论已经失去依据。
func pageStatus(explicit string, refs []SourceRef, forcePublish bool) string {
	if explicit == PageStatusDraft {
		return PageStatusDraft
	}
	if forcePublish || verifiable(refs) {
		return PageStatusPublished
	}
	return PageStatusDraft
}

// sourceNotes 把「为什么是 draft」和「怎么变回 published」分成告警与提示两行。
func sourceNotes(status string, refs []SourceRef, forcePublish bool) (warn, hint []string) {
	if status == PageStatusPublished && !forcePublish {
		return nil, nil
	}
	if forcePublish {
		warn = append(warn, "无 sources，页面标为 draft（未验证）")
		hint = append(hint, "加 --sources 44:120-160，或 --force-publish 显式承担风险")
		return warn, hint
	}
	// 没有 sources、校验不过、引用漂移三种原因分开讲，人才能知道下一步该查什么。
	// 漂了的引用逐条写清楚是哪一条，不能只给一句泛泛的未验证。
	switch {
	case len(refs) == 0:
		warn = append(warn, "无 sources，页面标为 draft（未验证）")
	case len(driftedOf(refs)) > 0:
		for _, s := range driftedOf(refs) {
			warn = append(warn, driftNote(s))
		}
	case len(brokenOf(refs)) > 0:
		warn = append(warn, "sources 校验未通过，页面标为 draft（未验证）")
	}
	hint = append(hint, "加 --sources 44:120-160，或 --force-publish 显式承担风险")
	return warn, hint
}

// storedStatus 读派生表里该页当前的状态；没有记录时按 published 处理。
func (w *Wiki) storedStatus(p string) string {
	if w.DB == nil {
		return PageStatusPublished
	}
	var status sql.NullString
	if err := w.DB.QueryRow(`SELECT status FROM pages WHERE path=?`, p).Scan(&status); err != nil {
		return PageStatusPublished
	}
	return orDefault(status.String, PageStatusPublished)
}

// Patch 在现有正文上做一次文本替换。替换基于当前磁盘内容，因此不会丢人写的内容。
func (w *Wiki) Patch(p, replace, with, baseHash string, agent bool) (WriteResult, error) {
	var res WriteResult
	np, err := NormalizePath(p)
	if err != nil {
		return res, err
	}
	old, err := w.readFile(np)
	if err != nil {
		return res, err
	}
	cur := HashBody(old)
	if baseHash != "" && baseHash != cur {
		return res, &ConflictError{Path: np, CurrentHash: cur, ChangedBy: w.lastAuthor(np)}
	}
	if replace == "" {
		return res, errors.New("--replace 不能为空")
	}
	if !strings.Contains(old, replace) {
		return res, fmt.Errorf("%s 里没有要替换的文本 %q", np, replace)
	}
	if agent && !replacesOnlyAuto(old, replace) {
		return res, ErrHumanRegion
	}
	patched := strings.ReplaceAll(old, replace, with)
	return w.Write(WriteOpts{Path: np, Body: patched, BaseHash: cur, Agent: agent, Force: true,
		Message: "patch " + np})
}

// SourcesWithFlag 把 --sources 条目并进正文声明，供 CLI 在写入前调用。
func SourcesWithFlag(body string, extra []string) string { return withFlagSources(body, extra) }

// Rebuild 从 wiki/ 目录重建 pages / wiki_links / pages_fts。
// 状态也按磁盘内容重算：重建就是让派生表跟磁盘一致，
// 已漂移的引用不能因为上一次写时还正常就继续挂着 published。
func (w *Wiki) Rebuild() (int, error) {
	items, err := w.List("")
	if err != nil {
		return 0, err
	}
	for _, it := range items {
		body, err := w.readFile(it.Path)
		if err != nil {
			return 0, err
		}
		_, refs := w.classifySources(body)
		status := pageStatus(it.Status, refs, false)
		if err := w.reindex(it.Path, body, refs, WriteOpts{Status: status}); err != nil {
			return 0, err
		}
	}
	return len(items), nil
}

// LintReport 是 wiki lint 的清单与降级明细。
type LintReport struct {
	NoSources   []string `json:"no_sources"`
	BrokenLinks []string `json:"broken_links"`
	Orphans     []string `json:"orphans"`
	// Drifted 是证据已经漂了的页面：它引用的那条消息内容变了，结论失去依据。
	// 这类页单独成一类而不是并进无来源，因为处理方式不同 ——
	// 无来源要补出处，漂移要重新核对原文，或者把引用改到新位置。
	Drifted []string `json:"drifted"`
	Fixed   []string `json:"fixed"`
}

// Clean 报告四张清单是否全空。
func (r LintReport) Clean() bool {
	return len(r.NoSources)+len(r.BrokenLinks)+len(r.Orphans)+len(r.Drifted) == 0
}

// Lint 扫全库找无来源页、断链页与孤儿页。
// fix 为真时把库里存着的 published 且无 sources 的页面降级为 draft，并记下清单。
func (w *Wiki) Lint(fix bool) (LintReport, error) {
	var rep LintReport
	items, err := w.List("")
	if err != nil {
		return rep, err
	}
	for _, it := range items {
		body, err := w.readFile(it.Path)
		if err != nil {
			return rep, err
		}
		srcs, refs := w.classifySources(body)
		if len(srcs) == 0 {
			rep.NoSources = append(rep.NoSources, it.Path)
			if fix && w.storedStatus(it.Path) == PageStatusPublished {
				if err := w.reindex(it.Path, body, refs, WriteOpts{Status: PageStatusDraft}); err != nil {
					return rep, err
				}
				rep.Fixed = append(rep.Fixed, it.Path)
			}
		} else if drifted := driftedOf(refs); len(drifted) > 0 {
			// 有 sources 但内容漂了：出处指向的已经不是当初那条消息。
			// 这一页最需要人重新看一眼，所以清单里带上具体是哪条引用漂了。
			for _, d := range drifted {
				rep.Drifted = append(rep.Drifted, it.Path+" <- "+d)
			}
			if fix && w.storedStatus(it.Path) == PageStatusPublished {
				if err := w.reindex(it.Path, body, refs, WriteOpts{Status: PageStatusDraft}); err != nil {
					return rep, err
				}
				rep.Fixed = append(rep.Fixed, it.Path)
			}
		}
		if missing := w.missingLinks(it.Path, body); len(missing) > 0 {
			rep.BrokenLinks = append(rep.BrokenLinks, it.Path+" -> "+strings.Join(missing, ", "))
		}
		// 孤儿页只看入链：一页只要被别处引用着，就不算孤立。
		back, err := w.Backlinks(it.Path)
		if err != nil {
			return rep, err
		}
		if len(back) == 0 {
			rep.Orphans = append(rep.Orphans, it.Path)
		}
	}
	return rep, nil
}

// missingLinks 返回该页指向但磁盘上不存在的目标。
func (w *Wiki) missingLinks(p, body string) []string {
	var out []string
	for _, l := range w.linksOf(p, body) {
		if _, err := os.Stat(w.abs(l.To)); err != nil {
			out = append(out, l.To)
		}
	}
	return out
}

// commit 落盘并按 author 提交。仓库不存在时先 git init。
func (w *Wiki) commit(p, body string, o WriteOpts) error {
	abs := w.abs(p)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(w.Dir, ".git")); err != nil {
		if err := os.MkdirAll(w.Dir, 0o755); err != nil {
			return err
		}
		if out, err := git(w.Dir, "init", "-q", "-b", "main"); err != nil {
			return fmt.Errorf("git init: %v: %s", err, out)
		}
	}
	if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
		return err
	}
	author := authorOf(o)
	msg := o.Message
	if msg == "" {
		verb := "write"
		if o.Created {
			verb = "create"
		}
		msg = verb + " " + p
	}
	if out, err := git(w.Dir, "add", "--", p); err != nil {
		return fmt.Errorf("git add: %v: %s", err, out)
	}
	if out, err := gitAuthor(w.Dir, author, "commit", "-q", "-m", msg, "--", p); err != nil {
		return fmt.Errorf("git commit: %v: %s", err, out)
	}
	return nil
}

// lastAuthor 取该页最后一个 commit 的 author，用于冲突提示。
func (w *Wiki) lastAuthor(p string) string {
	out, err := git(w.Dir, "log", "-1", "--format=%an", "--", p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func gitAuthor(dir, author string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME="+author, "GIT_AUTHOR_EMAIL="+gitEmail(author),
		"GIT_COMMITTER_NAME="+author, "GIT_COMMITTER_EMAIL="+gitEmail(author),
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func gitEmail(author string) string {
	return strings.ReplaceAll(strings.TrimPrefix(author, "weave:"), ":", "-") + "@weave.local"
}

// reindex 在一个事务里重写 pages / wiki_links / pages_fts 中该页的部分。
func (w *Wiki) reindex(p, body string, refs []SourceRef, o WriteOpts) error {
	if w.DB == nil {
		return nil
	}
	links := w.linksOf(p, body)
	status := orDefault(o.Status, PageStatusPublished)
	srcs := make([]string, 0, len(refs))
	for _, r := range refs {
		srcs = append(srcs, r.Ref)
	}
	sj, _ := json.Marshal(srcs)
	bj, _ := json.Marshal(brokenOf(refs))
	tx, err := w.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 确认戳绑的是「这一份正文 + 这一批出处」。正文变了，或某条强引用漂了，
	// 当初那次确认就不再成立：不清掉的话，一个旧认可会挂到新内容上。
	var prevHash sql.NullString
	if err := tx.QueryRow(`SELECT hash FROM pages WHERE path=?`, p).Scan(&prevHash); err != nil &&
		!errors.Is(err, sql.ErrNoRows) {
		return err
	}
	keepConfirm := prevHash.String == HashBody(body) && len(driftedOf(refs)) == 0
	if _, err := tx.Exec(`INSERT INTO pages(path,hash,title,status,updated_at,updated_by,sources_json,broken_json)
		VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(path) DO UPDATE SET hash=excluded.hash, title=excluded.title,
			status=excluded.status, updated_at=excluded.updated_at, updated_by=excluded.updated_by,
			sources_json=excluded.sources_json, broken_json=excluded.broken_json`,
		p, HashBody(body), titleOf(body, p), status, w.now().UTC().Format(tsLayout),
		authorOf(o), string(sj), string(bj)); err != nil {
		return err
	}
	if !keepConfirm {
		if _, err := tx.Exec(`UPDATE pages SET confirmed_at=NULL, confirmed_by=NULL WHERE path=?`, p); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM wiki_links WHERE from_path=?`, p); err != nil {
		return err
	}
	for _, l := range links {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO wiki_links(from_path,to_path,anchor_text,kind)
			VALUES(?,?,?,?)`, l.From, l.To, l.Anchor, l.Kind); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM pages_fts WHERE path=?`, p); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO pages_fts(path,title,body) VALUES(?,?,?)`,
		p, titleOf(body, p), body); err != nil {
		return err
	}
	return tx.Commit()
}

func authorOf(o WriteOpts) string {
	if a := strings.TrimSpace(o.Author); a != "" {
		return a
	}
	if o.Agent {
		return wikiAuthorAgent
	}
	return wikiAuthorHuman
}

func (w *Wiki) linkCount(p string) int {
	if w.DB == nil {
		return 0
	}
	var n int
	w.DB.QueryRow(`SELECT COUNT(*) FROM wiki_links WHERE from_path=?`, p).Scan(&n)
	return n
}

// linksOf 解析正文里的 [[target]] / [[target|alias]] / ![[target]]。
func (w *Wiki) linksOf(from, body string) []WikiLink {
	var out []WikiLink
	seen := map[string]bool{}
	for _, l := range scanWikiLinks(body) {
		key := l.to + "\x00" + l.anchor + "\x00" + l.kind
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, WikiLink{From: from, To: l.to, Anchor: l.anchor, Kind: l.kind})
	}
	return out
}

// rawLink 是扫描中间结果。
type rawLink struct {
	to, anchor, kind string
}

var wikiLinkRe = regexp.MustCompile(`\[\[([^\[\]|\n]+)(?:\|([^\[\]\n]*))?\]\]`)

// scanWikiLinks 跳过代码围栏后扫描双向链接。
func scanWikiLinks(body string) []rawLink {
	var out []rawLink
	fence := ""
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:3]
			continue
		}
		scan := line
		for _, m := range wikiLinkRe.FindAllStringSubmatchIndex(scan, -1) {
			to := strings.TrimSpace(scan[m[2]:m[3]])
			anchor := to
			if m[4] >= 0 {
				if a := strings.TrimSpace(scan[m[4]:m[5]]); a != "" {
					anchor = a
				}
			}
			target, err := NormalizePath(to)
			if err != nil {
				continue
			}
			k := "explicit"
			if m[0] > 0 && scan[m[0]-1] == '!' {
				k = "embed"
			}
			out = append(out, rawLink{to: target, anchor: anchor, kind: k})
		}
	}
	return out
}

// fpPrefixLen 是 --sources 自动写进引用里的指纹前缀长度。
// 8 位 hex 是 32 位空间：同一个会话里两条消息撞上的概率可以忽略，
// 再长为的是一个能贴进正文的短标识。
const fpPrefixLen = 8

// SourceRefState 是一条 sources 引用的校验结果。
// 有出处与人已经确认过结论是两件事：这里的四态只说「出处还对不对得上」。
type SourceRefState string

const (
	// RefVerified 是强引用且内容指纹对得上：这就是当初引用的那条消息。
	RefVerified SourceRefState = "verified"
	// RefDrifted 是强引用的 seq 范围内有事件，但指纹对不上：插入或删改了消息，
	// 引用指到的已经是另一条。这一页的结论可能已经不对了。
	RefDrifted SourceRefState = "drifted"
	// RefBroken 是连 seq 范围都不存在：会话被删、被截短或序号越界。
	RefBroken SourceRefState = "broken"
	// RefWeak 是没带指纹的旧引用：只能确认这个位置上有事件，对不上原文。
	RefWeak SourceRefState = "weak"
)

// classifySources 读正文里的 <!-- weave:sources ... -->，返回全部声明与逐条校验结果。
func (w *Wiki) classifySources(body string) ([]string, []SourceRef) {
	var all []string
	states := []SourceRef{}
	for _, s := range scanSources(body) {
		all = append(all, s)
		states = append(states, SourceRef{Ref: s, State: w.sourceState(s)})
	}
	return all, states
}

// brokenOf 只留 broken 的那几条引用，供 pages.broken_json 与旧调用点使用。
func brokenOf(srcs []SourceRef) []string {
	var out []string
	for _, s := range srcs {
		if s.State == RefBroken {
			out = append(out, s.Ref)
		}
	}
	return out
}

// driftedOf 列出内容已经变了的强引用。
func driftedOf(srcs []SourceRef) []string {
	var out []string
	for _, s := range srcs {
		if s.State == RefDrifted {
			out = append(out, s.Ref)
		}
	}
	return out
}

// driftNote 把一条漂了的引用写成一句具体的话：ref 前半段是 sid:seq，去掉指纹方便直接回查。
func driftNote(ref string) string {
	loc := ref
	if i := strings.LastIndexByte(loc, '@'); i > 0 {
		loc = loc[:i]
	}
	return "来源 " + loc + " 的内容已变化，引用不再对应原文"
}

// verifiable 判断一页的 sources 能否支撑 published：
// 至少一条，没有 broken，也没有 drifted —— 内容已经漂了的出处不算验证通过。
func verifiable(srcs []SourceRef) bool {
	if len(srcs) == 0 {
		return false
	}
	for _, s := range srcs {
		if s.State == RefBroken || s.State == RefDrifted {
			return false
		}
	}
	return true
}

// scanSources 抽出去重后的 sources 列表。
func scanSources(body string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(body, "\n") {
		i := strings.Index(line, "<!--")
		if i < 0 {
			continue
		}
		inner := line[i+4:]
		if j := strings.Index(inner, "-->"); j >= 0 {
			inner = inner[:j]
		}
		inner = strings.TrimSpace(inner)
		if !strings.HasPrefix(inner, wikiSourcesPrefix) {
			continue
		}
		for _, part := range strings.Split(strings.TrimPrefix(inner, wikiSourcesPrefix), ",") {
			for _, f := range strings.Fields(part) {
				if f = strings.TrimSpace(f); f != "" && !seen[f] {
					seen[f] = true
					out = append(out, f)
				}
			}
		}
	}
	return out
}

// withFlagSources 把 --sources 的条目并入正文顶部声明，保证两种入口一致。
func withFlagSources(body string, extra []string) string {
	if len(extra) == 0 {
		return body
	}
	var add []string
	have := map[string]bool{}
	for _, s := range scanSources(body) {
		have[s] = true
	}
	for _, s := range extra {
		s = strings.TrimSpace(s)
		if s != "" && !have[s] {
			have[s] = true
			add = append(add, s)
		}
	}
	if len(add) == 0 {
		return body
	}
	var all []string
	all = append(all, scanSources(body)...)
	all = append(all, add...)
	line := "<!-- " + wikiSourcesPrefix + " " + strings.Join(all, ",") + " -->\n"
	return line + body
}

// parseSourceRef 解析 sid / sid:from / sid:from-to，末尾可带 @<指纹前缀>。
// fp 为空表示这是没绑指纹的旧引用，校验时降级为 weak。
func parseSourceRef(s string) (sid int64, from, to int, fp string, ok bool) {
	i := strings.IndexByte(s, ':')
	if i <= 0 {
		return 0, 0, 0, "", false
	}
	id, err := strconv.ParseInt(strings.TrimSpace(s[:i]), 10, 64)
	if err != nil || id <= 0 {
		return 0, 0, 0, "", false
	}
	rest := strings.TrimSpace(s[i+1:])
	// 指纹只可能出现在末尾，先切走它，再按 seq 范围解析。
	if j := strings.LastIndexByte(rest, '@'); j >= 0 {
		fp = strings.ToLower(strings.TrimSpace(rest[j+1:]))
		rest = strings.TrimSpace(rest[:j])
	}
	a, b, found := strings.Cut(rest, "-")
	from, err = strconv.Atoi(strings.TrimSpace(a))
	if err != nil || from < 0 {
		return 0, 0, 0, "", false
	}
	to = from
	if found {
		to, err = strconv.Atoi(strings.TrimSpace(b))
		if err != nil {
			return 0, 0, 0, "", false
		}
	}
	if to < from {
		from, to = to, from
	}
	return id, from, to, fp, true
}

// sourceState 把一条引用校验成三态之一。
// 强引用按指纹认消息：同一个 sid 下 eq 或 LIKE 命中即原文还在。
func (w *Wiki) sourceState(s string) SourceRefState {
	sid, from, to, fp, ok := parseSourceRef(s)
	if !ok || w.DB == nil {
		return RefBroken
	}
	if fp == "" {
		var one int
		if err := w.DB.QueryRow(`SELECT 1 FROM events WHERE sid=? AND seq BETWEEN ? AND ? LIMIT 1`,
			sid, from, to).Scan(&one); err != nil {
			return RefBroken
		}
		return RefWeak
	}
	var one int
	// 引用里带的是 8 位前缀，列里存的是 16 位全量，按前缀 LIKE 比。
	err := w.DB.QueryRow(`SELECT 1 FROM events WHERE sid=? AND seq BETWEEN ? AND ? AND fp LIKE ? LIMIT 1`,
		sid, from, to, fp+"%").Scan(&one)
	if err == nil {
		return RefVerified
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return RefBroken
	}
	// 原文没在手，再看这个位置上还有没有别的消息：有就是漂了，没就是破了。
	if err := w.DB.QueryRow(`SELECT 1 FROM events WHERE sid=? AND seq BETWEEN ? AND ? LIMIT 1`,
		sid, from, to).Scan(&one); err != nil {
		return RefBroken
	}
	return RefDrifted
}

// EventFingerprint 取某个会话某条事件的指纹；没有这条事件时返回空串
// 与 false，调用方据此决定保留不带指纹的旧写法。
func (w *Wiki) EventFingerprint(sid int64, seq int) (string, bool) {
	if w.DB == nil {
		return "", false
	}
	var fp sql.NullString
	if err := w.DB.QueryRow(`SELECT fp FROM events WHERE sid=? AND seq=?`, sid, seq).Scan(&fp); err != nil {
		return "", false
	}
	if !fp.Valid || fp.String == "" {
		return "", false
	}
	return fp.String, true
}

// WithFingerprints 给 --sources 里的每条引用补上指纹前缀，写进正文时一次成型。
// 已经手写了 @ 的保留原样；查不到指纹的（会话或序号不存在）原样返回并放进 miss。
func (w *Wiki) WithFingerprints(refs []string) (out []string, miss []string) {
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		sid, from, _, fp, ok := parseSourceRef(ref)
		if !ok || fp != "" {
			out = append(out, ref)
			continue
		}
		sum, found := w.EventFingerprint(sid, from)
		if !found {
			out = append(out, ref)
			miss = append(miss, ref)
			continue
		}
		out = append(out, ref+"@"+sum[:fpPrefixLen])
	}
	return out, miss
}

// hasAutoRegion 判断正文里有没有一对 auto 标记。
func hasAutoRegion(body string) bool {
	si := strings.Index(body, wikiAutoStart)
	if si < 0 {
		return false
	}
	return strings.Contains(body[si+len(wikiAutoStart):], wikiAutoEnd)
}

// mergeAuto 只替换 auto 标记之间的内容，标记之外原样保留。
func mergeAuto(existing, incoming string) string {
	xs, xe, _ := autoSpan(existing)
	is, ie, _ := autoSpan(incoming)
	inner := strings.TrimSpace(incoming[is:ie])
	if inner != "" {
		inner = "\n" + inner + "\n"
	}
	return existing[:xs] + inner + existing[xe:]
}

// autoSpan 返回第一对 auto 标记之间内容的 [start,end)，以及是否找到。
func autoSpan(body string) (int, int, bool) {
	si := strings.Index(body, wikiAutoStart)
	if si < 0 {
		return 0, 0, false
	}
	start := si + len(wikiAutoStart)
	rel := strings.Index(body[start:], wikiAutoEnd)
	if rel < 0 {
		return 0, 0, false
	}
	return start, start + rel, true
}

// hasHumanOutside 判断 auto 区之外是否有非空内容（忽略空行与空白）。
func hasHumanOutside(body string) bool {
	s, e, ok := autoSpan(body)
	if !ok {
		return true
	}
	return strings.TrimSpace(body[:s-len(wikiAutoStart)]) != "" ||
		strings.TrimSpace(body[e+len(wikiAutoEnd):]) != ""
}

// replacesOnlyAuto 判断所有命中位置是否都落在 auto 区内。
func replacesOnlyAuto(body, target string) bool {
	s, e, ok := autoSpan(body)
	if !ok || target == "" {
		return false
	}
	for i := 0; ; {
		j := strings.Index(body[i:], target)
		if j < 0 {
			return true
		}
		j += i
		if j < s || j+len(target) > e {
			return false
		}
		i = j + len(target)
	}
}

// titleOf 取首个一级标题；没有就取首个非空行；再没有就用路径。
func titleOf(body, p string) string {
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(t, "# "))
		}
	}
	for _, line := range strings.Split(body, "\n") {
		if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "<!--") {
			return cutRunes(t, 80)
		}
	}
	return strings.TrimSuffix(path.Base(p), ".md")
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

// Section 取出某个 h2 小节的正文；标题找不到时返回错误。
func Section(body, name string) (string, error) {
	want := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(name), "#"))
	lines := strings.Split(body, "\n")
	start, level := -1, 0
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "#") {
			continue
		}
		n := len(t) - len(strings.TrimLeft(t, "#"))
		title := strings.TrimSpace(t[n:])
		if start < 0 {
			if n <= 2 && strings.EqualFold(title, want) {
				start, level = i, n
			}
			continue
		}
		if n > 0 && n <= level {
			return strings.Join(lines[start:i], "\n"), nil
		}
	}
	if start < 0 {
		return "", fmt.Errorf("正文里没有小节 %q", name)
	}
	return strings.Join(lines[start:], "\n"), nil
}
