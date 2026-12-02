package main

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/wuxiaobai24/weave"
)

// hubPage 是 /v1/wiki/pages/{path} 的响应：Page 加渲染后的 HTML 与批注。
// 只有 html 与 comments 是 API 独有，其余字段与本地 Page 一致。
type hubPage struct {
	weave.Page
	HTML     string              `json:"html"`
	Comments []weave.WikiComment `json:"comments"`
}

// wikiRemotePath 拼出一页的远端地址。
// 先按本地的规则归一化（补 .md、去掉前导斜杠），否则 `topics/x` 与
// `topics/x.md` 在服务端会落到不同路由上 —— 本地命令行一直允许省略 .md。
// 页面路径里的斜杠是语义的一部分（topics/x.md），要保留；每段单独转义，
// 中文与空格才能安全地进 URL。
func wikiRemotePath(p string) string {
	norm, err := weave.NormalizePath(p)
	if err != nil {
		// 归一化失败就按原样拼，让服务端给出更具体的错误。
		norm = strings.TrimPrefix(strings.TrimSpace(p), "/")
	}
	segs := strings.Split(norm, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return "/v1/wiki/pages/" + strings.Join(segs, "/")
}

// wikiReadRemote 是 `weave wiki read --hub` 的实现。
// 输出格式与本地版逐字节对齐：正文走 stdout，状态与 sources 走 stderr，
// 这样 `weave wiki read > p.md` 在远端与本地拿到的东西一样。
func wikiReadRemote(c *hubClient, p, section string, withComments, asJSON bool) error {
	var hp hubPage
	path := wikiRemotePath(p)
	if withComments {
		path += "?comments=all"
	}
	if err := c.getJSON(path, &hp); err != nil {
		return err
	}
	pg := hp.Page
	if section != "" {
		body, err := weave.Section(pg.Body, section)
		if err != nil {
			return err
		}
		pg.Body = body
	}
	if asJSON {
		// 远端已经把 links/backlinks/sources 归成空数组或 null，规格化与本地一致。
		if pg.Links == nil {
			pg.Links = []weave.WikiLink{}
		}
		if pg.Back == nil {
			pg.Back = []weave.WikiLink{}
		}
		if pg.Sources == nil {
			pg.Sources = []string{}
		}
		if pg.Refs == nil {
			pg.Refs = []weave.SourceRef{}
		}
		if pg.Broken == nil {
			pg.Broken = []string{}
		}
		return encodeJSON(pg)
	}
	fmt.Print(pg.Body)
	if !strings.HasSuffix(pg.Body, "\n") {
		fmt.Println()
	}
	fmt.Fprintf(os.Stderr, "status: %s\n", pg.Status)
	if pg.ConfirmedAt != "" {
		fmt.Fprintf(os.Stderr, "confirmed: 已由 %s 于 %s 确认\n", pg.ConfirmedBy, pg.ConfirmedAt)
	} else if pg.Status == weave.PageStatusPublished {
		fmt.Fprintln(os.Stderr, "confirmed: 未确认（还没有人核对过这条结论）")
	}
	for _, r := range pg.Refs {
		if r.State != weave.RefVerified {
			fmt.Fprintf(os.Stderr, "source: %s  %s\n", r.Ref, r.State)
		}
	}
	if withComments {
		printRemoteComments(hp.Comments)
	}
	return nil
}

// printRemoteComments 按本地 printCommentsSection 的形状打印批注。
func printRemoteComments(cs []weave.WikiComment) {
	var open []weave.WikiComment
	for _, c := range cs {
		if c.ResolvedAt == "" && c.ParentID == 0 {
			open = append(open, c)
		}
	}
	if len(open) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "\n批注（%d 条未解决）\n", len(open))
	for _, c := range open {
		fmt.Fprintf(os.Stderr, "- [%d] %s 于 %s\n  引用「%s」\n  %s\n",
			c.ID, c.Author, c.CreatedAt, firstRunes(c.Quote, 40), c.Body)
		for _, r := range cs {
			if r.ParentID == c.ID {
				fmt.Fprintf(os.Stderr, "  ↳ [%d] %s: %s\n", r.ID, r.Author, r.Body)
			}
		}
	}
}

// wikiLsRemote 是 `weave wiki ls --hub` 的实现。
func wikiLsRemote(c *hubClient, prefix string, asJSON bool) error {
	path := "/v1/wiki"
	if prefix != "" {
		path += "?prefix=" + url.QueryEscape(prefix)
	}
	var out struct {
		Total int              `json:"total"`
		Pages []weave.PageInfo `json:"pages"`
	}
	if err := c.getJSON(path, &out); err != nil {
		return err
	}
	if asJSON {
		return encodeJSON(out)
	}
	for _, it := range out.Pages {
		mark := " "
		if it.Status == "draft" {
			mark = "·"
		}
		fmt.Printf("%s %-40s  %-9s  %s  %s\n", mark, it.Path, it.Status, it.UpdatedBy, it.Title)
	}
	fmt.Printf("\n共 %d 页\n", out.Total)
	return nil
}

// wikiWriteRemote 是 `weave wiki write --hub` 的实现。
func wikiWriteRemote(c *hubClient, p, body, baseHash string, sources []string,
	force, forcePublish, agent, asJSON bool) error {
	req := map[string]any{
		"body": body, "base_hash": baseHash, "sources": sources,
		"force": force, "force_publish": forcePublish, "agent": agent,
	}
	var res weave.WriteResult
	if err := c.postJSON(wikiRemotePath(p)+"/write", req, &res); err != nil {
		return err
	}
	if asJSON {
		return encodeJSON(res)
	}
	reportWrite(res)
	return nil
}

// wikiPatchRemote 是 `weave wiki patch --hub` 的实现。
func wikiPatchRemote(c *hubClient, p, replace, with, baseHash string, agent, asJSON bool) error {
	req := map[string]any{"replace": replace, "with": with, "base_hash": baseHash, "agent": agent}
	var res weave.WriteResult
	if err := c.postJSON(wikiRemotePath(p)+"/patch", req, &res); err != nil {
		return err
	}
	if asJSON {
		return encodeJSON(res)
	}
	reportWrite(res)
	return nil
}

// wikiPublishRemote 是 `weave wiki publish --hub <path>` 的实现。
func wikiPublishRemote(c *hubClient, p string, asJSON bool) error {
	var res weave.PublishResult
	if err := c.postJSON(wikiRemotePath(p)+"/publish", nil, &res); err != nil {
		return err
	}
	if asJSON {
		return encodeJSON(res)
	}
	fmt.Printf("published %s  %s -> %s\n", res.Path, res.From, weave.PageStatusPublished)
	if res.NoSources {
		fmt.Fprintln(os.Stderr, "提示: 这一页没有 sources")
	}
	for _, d := range res.Drifted {
		fmt.Fprintf(os.Stderr, "警告: 引用漂移 %s\n", d)
	}
	return nil
}

// wikiConfirmRemote 是 `weave wiki confirm --hub` 的实现。
func wikiConfirmRemote(c *hubClient, p, by string, asJSON bool) error {
	var res weave.ConfirmResult
	if err := c.postJSON(wikiRemotePath(p)+"/confirm", map[string]any{"by": by}, &res); err != nil {
		return err
	}
	if asJSON {
		return encodeJSON(res)
	}
	fmt.Printf("confirmed %s  已由 %s 于 %s 确认\n", res.Path, res.ConfirmedBy, res.ConfirmedAt)
	return nil
}

// wikiRenameRemote 是 `weave wiki rename --hub` 的实现。
func wikiRenameRemote(c *hubClient, oldP, newP string, noRedirect, asJSON bool) error {
	var res weave.RenameResult
	req := map[string]any{"new_path": newP, "no_redirect": noRedirect}
	if err := c.postJSON(wikiRemotePath(oldP)+"/rename", req, &res); err != nil {
		return err
	}
	if asJSON {
		return encodeJSON(res)
	}
	fmt.Printf("renamed %s -> %s，改写 %d 处链接，%d 个页面受影响\n", res.Old, res.New, res.Links, res.Pages)
	if res.Stub {
		fmt.Printf("旧路径留了跳转页: %s\n", res.Old)
	}
	return nil
}

// wikiDeleteRemote 是 `weave wiki delete --hub` 的实现。
func wikiDeleteRemote(c *hubClient, p string, asJSON bool) error {
	var res struct {
		Deleted bool   `json:"deleted"`
		Path    string `json:"path"`
	}
	if err := c.deleteJSON(wikiRemotePath(p), &res); err != nil {
		return err
	}
	if asJSON {
		return encodeJSON(res)
	}
	fmt.Printf("deleted %s\n", res.Path)
	return nil
}
