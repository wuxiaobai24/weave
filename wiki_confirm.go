package weave

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ConfirmResult 是一次「确认结论」的结果。
type ConfirmResult struct {
	Path string `json:"path"`
	// From 是确认前的状态：只有 published 的页面才谈得上「人确认过这条结论」。
	From string `json:"from"`
	// ConfirmedAt / ConfirmedBy 是写下的戳。
	ConfirmedAt string `json:"confirmed_at"`
	ConfirmedBy string `json:"confirmed_by"`
	// Drifted 是拒绝确认时挡下来的漂移引用，供 CLI 逐条打印。
	Drifted []string `json:"drifted_sources"`
}

// Confirm 记下「人已经核对过这一页的结论」。
// 它跟 published 是两件事：published 只说「有出处且出处校验通过」，
// 确认才是人看过、认可这个结论。
//
// 拒绝确认的情形有两条：页面还是 draft（没有足够出处可核），
// 或存在内容已经漂了的强引用 —— 出处都指到别的消息了，这一刻的确认没有意义。
func (w *Wiki) Confirm(p, author string) (ConfirmResult, error) {
	var res ConfirmResult
	np, err := NormalizePath(p)
	if err != nil {
		return res, err
	}
	body, err := w.readFile(np)
	if err != nil {
		return res, err
	}
	res.Path, res.From = np, w.storedStatus(np)
	if res.From != PageStatusPublished {
		return res, fmt.Errorf("%s 还是 %s，先补上能核对的 sources 并发布再确认", np, res.From)
	}
	_, refs := w.classifySources(body)
	if drifted := driftedOf(refs); len(drifted) > 0 {
		res.Drifted = drifted
		return res, errors.New(driftRefusal(drifted))
	}
	if w.DB == nil {
		return res, errors.New("没有可写的库")
	}
	res.ConfirmedAt = w.now().UTC().Format(tsLayout)
	res.ConfirmedBy = strings.TrimSpace(author)
	if res.ConfirmedBy == "" {
		res.ConfirmedBy = wikiAuthorHuman
	}
	if _, err := w.DB.Exec(`UPDATE pages SET confirmed_at=?, confirmed_by=? WHERE path=?`,
		res.ConfirmedAt, res.ConfirmedBy, np); err != nil {
		return res, err
	}
	return res, nil
}

// driftRefusal 把挡下来的漂移引用拼成一句能直接照着查的错误。
func driftRefusal(drifted []string) string {
	var notes []string
	for _, s := range drifted {
		notes = append(notes, driftNote(s))
	}
	return "拒绝确认：" + strings.Join(notes, "；")
}

// ConfirmedAt 读一页的确认戳；没有记录时返回空串。
func (w *Wiki) Confirmed(p string) (string, string) {
	if w.DB == nil {
		return "", ""
	}
	var at, by sql.NullString
	if err := w.DB.QueryRow(`SELECT confirmed_at, confirmed_by FROM pages WHERE path=?`, p).
		Scan(&at, &by); err != nil {
		return "", ""
	}
	return at.String, by.String
}
