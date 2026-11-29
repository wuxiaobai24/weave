package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/wuxiaobai24/weave"
)

// cmdWikiComment 是 `weave wiki comment <add|reply|resolve>` 的入口。
func cmdWikiComment(args []string) error {
	if subcommandHelp("wiki comment", args) {
		return nil
	}
	if len(args) == 0 {
		return fmt.Errorf("用法: weave wiki comment <add|reply|resolve> ...")
	}
	switch args[0] {
	case "add":
		return wikiCommentAdd(args[1:])
	case "reply":
		return wikiCommentReply(args[1:])
	case "resolve":
		return wikiCommentResolve(args[1:])
	}
	return fmt.Errorf("未知的 wiki comment 子命令 %q", args[0])
}

// cmdWikiComments 是 `weave wiki comments <path>` 的入口。
func cmdWikiComments(args []string) error {
	fs := newFlags("wiki comments")
	asJSON := fs.Bool("json", false, "输出 JSON")
	all := fs.Bool("all", false, "连已解决的一起列出")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave wiki comments <path> [--json] [--all]")
	}
	st, closer, err := openComments(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	list, err := st.List(fs.Arg(0), *all)
	if err != nil {
		return err
	}
	if *asJSON {
		if list == nil {
			list = []weave.WikiComment{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(list)
	}
	printComments(list)
	return nil
}

// openComments 打开库并构造批注 store，作者取 --author 或 $WEAVE_AUTHOR。
func openComments(data, dbPath string) (*weave.WikiCommentStore, func(), error) {
	if dbPath == "" {
		dbPath = weave.DbPath(data)
	}
	db, err := weave.Open(dbPath)
	if err != nil {
		return nil, nil, err
	}
	author := os.Getenv("WEAVE_AUTHOR")
	return &weave.WikiCommentStore{DB: db, Author: author}, func() { db.Close() }, nil
}

// commentTarget 是 add 与 reply 共用的落点：页面、锚点与引用文本。
type commentTarget struct {
	page   *weave.Wiki
	pg     weave.Page
	anchor string
	quote  string
}

// resolveTarget 定位 add 的落点：--anchor 直接给出，--quote 按段落前缀匹配。
func resolveTarget(page *weave.Wiki, path, anchor, quote string) (commentTarget, error) {
	pg, err := page.Read(path)
	if err != nil {
		return commentTarget{}, err
	}
	src := weave.WikiSource(pg.Body, pg.Title)
	blocks := weave.WikiBlocks(src)
	if anchor != "" {
		for _, b := range blocks {
			if b.Anchor == anchor {
				return commentTarget{page: page, pg: pg, anchor: b.Anchor, quote: b.Quote}, nil
			}
		}
		return commentTarget{}, fmt.Errorf("页面上没有锚点 %s，用 weave wiki comments %s 看已有的，或用 --quote 重试", anchor, pg.Path)
	}
	if quote == "" {
		return commentTarget{}, fmt.Errorf("必须给 --quote（段落开头若干字）或 --anchor <hash>")
	}
	hits := weave.MatchQuote(blocks, quote)
	switch len(hits) {
	case 0:
		return commentTarget{}, fmt.Errorf("没有段落以 %q 开头，先 weave wiki read %s 看一眼正文", quote, pg.Path)
	case 1:
		return commentTarget{page: page, pg: pg, anchor: hits[0].Anchor, quote: hits[0].Quote}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "找到 %d 个段落以 %q 开头，改用 --anchor：\n", len(hits), quote)
	for _, h := range hits {
		fmt.Fprintf(&b, "  --anchor %s  「%s」\n", h.Anchor, firstRunes(h.Quote, 40))
	}
	return commentTarget{}, fmt.Errorf("%s", strings.TrimRight(b.String(), "\n"))
}

// firstRunes 截取前 n 个字符，超出补省略号。
func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func wikiCommentAdd(args []string) error {
	fs := newFlags("wiki comment add")
	quote := fs.String("quote", "", "段落开头若干字，按前缀匹配")
	anchor := fs.String("anchor", "", "段落锚点 hash，前缀有歧义时用")
	body := fs.String("body", "", "批注正文")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf(`用法: weave wiki comment add <path> --quote "段落开头" --body "…"`)
	}
	if strings.TrimSpace(*body) == "" {
		return fmt.Errorf("必须给 --body")
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	t, err := resolveTarget(w, fs.Arg(0), *anchor, *quote)
	if err != nil {
		return err
	}
	st := &weave.WikiCommentStore{DB: w.DB, Author: os.Getenv("WEAVE_AUTHOR")}
	c, err := st.Add(weave.WikiComment{Path: t.pg.Path, Anchor: t.anchor, Quote: t.quote, Body: *body})
	if err != nil {
		return err
	}
	fmt.Printf("added #%d  %s  anchor:%s\n引用：「%s」\n", c.ID, c.Path, c.Anchor, c.Quote)
	return nil
}

func wikiCommentReply(args []string) error {
	fs := newFlags("wiki comment reply")
	body := fs.String("body", "", "回复正文")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf(`用法: weave wiki comment reply <id> --body "…"`)
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("批注 id 必须是正整数：%q", fs.Arg(0))
	}
	if strings.TrimSpace(*body) == "" {
		return fmt.Errorf("必须给 --body")
	}
	st, closer, err := openComments(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	parent, err := st.ByID(id)
	if err != nil {
		return err
	}
	c, err := st.Add(weave.WikiComment{Path: parent.Path, Anchor: parent.Anchor,
		Quote: parent.Quote, Body: *body, ParentID: parent.ID})
	if err != nil {
		return err
	}
	fmt.Printf("replied #%d → #%d  %s\n", c.ID, parent.ID, parent.Path)
	return nil
}

func wikiCommentResolve(args []string) error {
	fs := newFlags("wiki comment resolve")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave wiki comment resolve <id>")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("批注 id 必须是正整数：%q", fs.Arg(0))
	}
	st, closer, err := openComments(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	if err := st.Resolve(id); err != nil {
		return err
	}
	c, err := st.ByID(id)
	if err == nil {
		fmt.Printf("resolved #%d  %s\n", c.ID, c.Path)
		return nil
	}
	fmt.Printf("resolved #%d\n", id)
	return nil
}

// printComments 把批注按锚点分组打印：顶层缩进一级，回复再缩进一级。
func printComments(list []weave.WikiComment) {
	if len(list) == 0 {
		fmt.Println("没有未解决的批注")
		return
	}
	threads := weave.ThreadsOf(list)
	roots := map[int64]weave.WikiComment{}
	replies := map[int64][]weave.WikiComment{}
	open := 0
	for _, c := range list {
		if c.ParentID == 0 {
			roots[c.ID] = c
			continue
		}
		replies[c.ParentID] = append(replies[c.ParentID], c)
	}
	for _, th := range threads {
		fmt.Printf("anchor:%s  「%s」\n", th.Anchor, firstRunes(th.Quote, 40))
		for _, root := range th.Comments {
			c := roots[root.ID]
			fmt.Printf("  [%d] %s @ %s: %s\n", c.ID, c.Author, formatTS(c.CreatedAt), c.Body)
			for _, r := range replies[c.ID] {
				fmt.Printf("    ↳ [%d] %s @ %s: %s\n", r.ID, r.Author, formatTS(r.CreatedAt), r.Body)
			}
		}
	}
	for _, c := range list {
		if !c.Resolved() {
			open++
		}
	}
	fmt.Printf("\n共 %d 条未解决\n", open)
}

// formatTS 把库里的 UTC 时间显示成本地「2026-11-29 14:02」。
// 库内一律存 UTC，所有对外输出都经这里转到 time.Local；
// 输出格式与 Web 侧 fmtTS 一致，两处打印同一时刻得到同一字符串。
func formatTS(v string) string {
	if v == "" {
		return ""
	}
	if d, ok := parseLocal(v); ok {
		return d.Format("2006-01-02 15:04")
	}
	if len(v) > 16 {
		return strings.ReplaceAll(v[:16], "T", " ")
	}
	return v
}

// parseLocal 把库里的时间串解成本地时间；两种写法都要认，缺时区一律按 UTC。
func parseLocal(v string) (time.Time, bool) {
	if d, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return d.Local(), true
	}
	if d, err := time.ParseInLocation("2006-01-02T15:04:05.999999999", v, time.UTC); err == nil {
		return d.Local(), true
	}
	return time.Time{}, false
}
