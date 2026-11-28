package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wxb24/weave"
)

// cmdReview 是 `weave review <open|show|ls|comment|submit|reply|done>` 的入口。
func cmdReview(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: weave review <open|show|ls|comment|submit|reply|done> ...")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "open":
		return reviewOpen(rest)
	case "show":
		return reviewShow(rest)
	case "ls", "list":
		return reviewLs(rest)
	case "comment":
		return reviewComment(rest)
	case "submit":
		return reviewSubmit(rest)
	case "reply":
		return reviewReply(rest)
	case "done":
		return reviewDone(rest)
	}
	return fmt.Errorf("未知的 review 子命令 %q", sub)
}

// openReview 打开库并构造 ReviewStore。author 取 WEAVE_AUTHOR，缺省 human。
func openReview(data, dbPath string) (*weave.ReviewStore, func(), error) {
	if dbPath == "" {
		if data != "" {
			dbPath = filepath.Join(data, "weave.db")
		} else {
			dbPath = weave.DBPath()
		}
	}
	db, err := weave.Open(dbPath)
	if err != nil {
		return nil, nil, err
	}
	author := os.Getenv("WEAVE_AUTHOR")
	if author == "" {
		author = "human"
	}
	return &weave.ReviewStore{DB: db, Author: author}, func() { db.Close() }, nil
}

func reviewOpen(args []string) error {
	fs := flag.NewFlagSet("review open", flag.ExitOnError)
	repo := fs.String("repo", "", "本地仓库绝对路径")
	rng := fs.String("range", "", "A..B；B 为 WORKTREE 时采集未提交改动")
	pr := fs.String("pr", "", "PR 链接（本票不做）")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if *pr != "" {
		return fmt.Errorf("--pr 尚未实现，先在本机仓库跑 --repo/--range 采集")
	}
	st, closer, err := openReview(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	st.GitDir = *repo
	rv, err := st.Open(*rng)
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(rv)
	}
	fmt.Printf("opened %s  round=%d  status=%s\n", rv.ID, rv.Round, rv.Status)
	d := rv.Diff
	add, del := 0, 0
	for _, f := range d.Files {
		add += f.Add
		del += f.Del
	}
	fmt.Printf("repo=%s  range=%s  base=%s  head=%s\n", d.Repo, d.Range, short(d.BaseSHA), short(d.HeadSHA))
	fmt.Printf("files=%d  +%d -%d  patch=%s%s\n", len(d.Files), add, del, bytesOf(int64(len(d.Patch))),
		truncatedMark(d))
	for _, f := range d.Files {
		fmt.Printf("  %-40s +%d -%d\n", f.Path, f.Add, f.Del)
	}
	if rv.Round > 1 {
		fmt.Printf("relocated=%d  outdated=%d（上一轮批注已按行文本重定位）\n", rv.Relocated, rv.Outdated)
	}
	return nil
}

func reviewShow(args []string) error {
	fs := flag.NewFlagSet("review show", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "输出 JSON")
	out := fs.Bool("out", false, "导出 patch+批注到 <data>/cache/reviews/<id>.md")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave review show <id> [--json] [--out]")
	}
	st, closer, err := openReview(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	rv, err := st.Show(fs.Arg(0))
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(rv)
	}
	if *out {
		p, err := writeReviewMD(dataDir(*data), rv)
		if err != nil {
			return err
		}
		fmt.Printf("exported %s\n", p)
		return nil
	}
	printReview(rv)
	return nil
}

func reviewLs(args []string) error {
	fs := flag.NewFlagSet("review ls", flag.ExitOnError)
	status := fs.String("status", "", "只看 draft|submitted|addressed")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if s := *status; s != "" && s != weave.ReviewDraft && s != weave.ReviewSubmitted && s != weave.ReviewAddressed {
		return fmt.Errorf("--status 应是 draft|submitted|addressed，收到 %q", s)
	}
	st, closer, err := openReview(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	items, err := st.List(*status)
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(items)
	}
	if len(items) == 0 {
		fmt.Println("还没有 review")
		return nil
	}
	for _, it := range items {
		fmt.Printf("%-10s r%d  %-9s  %-15s  open=%d/%d  %s  %s\n", it.ID, it.Round, it.Status,
			orDash(it.Verdict), it.Open, it.Total, it.TargetID, it.Summary)
	}
	fmt.Printf("\n共 %d 条\n", len(items))
	return nil
}

func reviewComment(args []string) error {
	if len(args) == 0 || args[0] != "add" {
		return fmt.Errorf(`用法: weave review comment add <review-id> --path <p> --line <n> --side new --disposition blocking --body "…"`)
	}
	fs := flag.NewFlagSet("review comment add", flag.ExitOnError)
	path := fs.String("path", "", "文件路径")
	line := fs.Int("line", 0, "行号（old 侧按旧文件，new 侧按新文件）")
	side := fs.String("side", "new", "old | new")
	disp := fs.String("disposition", "", "blocking | suggested | nit | question")
	body := fs.String("body", "", "批注正文")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args[1:])); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave review comment add <review-id> ...")
	}
	st, closer, err := openReview(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	c, err := st.AddComment(fs.Arg(0), weave.Comment{
		Path: *path, Side: *side, Line: *line, Disposition: *disp, Body: *body,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(c)
	}
	fmt.Printf("added %s  %s  %s:%d %s  status=%s\n", c.ID, c.Disposition, c.Path, c.Line, c.Side, c.Status)
	return nil
}

func reviewSubmit(args []string) error {
	fs := flag.NewFlagSet("review submit", flag.ExitOnError)
	verdict := fs.String("verdict", "", "approve | request_changes | comment")
	summary := fs.String("summary", "", "总体意见")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf(`用法: weave review submit <review-id> --verdict request_changes --summary "…"`)
	}
	st, closer, err := openReview(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	rv, err := st.Submit(fs.Arg(0), *verdict, *summary)
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(rv)
	}
	fmt.Printf("submitted %s  verdict=%s  status=%s  open=%d/%d\n", rv.ID, rv.Verdict, rv.Status,
		countOpen(rv.Comments), len(rv.Comments))
	return nil
}

func reviewReply(args []string) error {
	fs := flag.NewFlagSet("review reply", flag.ExitOnError)
	comment := fs.String("comment", "", "要结清的批注 id")
	status := fs.String("status", weave.CommentResolved, "resolved | wontfix")
	note := fs.String("note", "", "结清说明")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 || *comment == "" {
		return fmt.Errorf(`用法: weave review reply <review-id> --comment <cid> --status resolved --note "已改"`)
	}
	st, closer, err := openReview(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	rv, err := st.Reply(fs.Arg(0), *comment, *status, *note)
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(rv)
	}
	fmt.Printf("reply %s → %s  review=%s  status=%s  open=%d/%d\n", *comment, *status, rv.ID, rv.Status,
		countOpen(rv.Comments), len(rv.Comments))
	return nil
}

func reviewDone(args []string) error {
	fs := flag.NewFlagSet("review done", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave review done <review-id>")
	}
	st, closer, err := openReview(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	rv, err := st.Done(fs.Arg(0))
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(rv)
	}
	fmt.Printf("done %s  status=%s  verdict=%s\n", rv.ID, rv.Status, orDash(rv.Verdict))
	return nil
}

// printReview 打一条 review 的人读视图，结构对齐 Web 上的评审卡。
func printReview(rv weave.Review) {
	fmt.Printf("%s  round=%d  status=%s  verdict=%s\n", rv.ID, rv.Round, rv.Status, orDash(rv.Verdict))
	fmt.Printf("target=%s/%s  author=%s\n", rv.TargetType, rv.TargetID, rv.Author)
	fmt.Printf("created=%s  submitted=%s\n", rv.CreatedAt, orDash(rv.SubmittedAt))
	if rv.Summary != "" {
		fmt.Printf("summary: %s\n", rv.Summary)
	}
	if d := rv.Diff; d != nil {
		add, del := 0, 0
		for _, f := range d.Files {
			add += f.Add
			del += f.Del
		}
		fmt.Printf("diff: repo=%s range=%s base=%s head=%s files=%d +%d -%d patch=%s%s\n",
			d.Repo, d.Range, short(d.BaseSHA), short(d.HeadSHA), len(d.Files), add, del,
			bytesOf(int64(len(d.Patch))), truncatedMark(d))
	}
	fmt.Printf("comments=%d（open %d）\n", len(rv.Comments), countOpen(rv.Comments))
	for _, c := range rv.Comments {
		anchor := fmt.Sprintf("%s:%d %s", c.Path, c.Line, c.Side)
		if c.AnchorJSON != "" {
			anchor = c.AnchorJSON
		}
		note := ""
		if c.ResolveNote != "" {
			note = "  note=" + strconv.Quote(c.ResolveNote)
		}
		fmt.Printf("  [%s] %s  %s  %s\n", c.Status, c.ID, c.Disposition, anchor)
		fmt.Printf("      %s%s\n", strings.ReplaceAll(c.Body, "\n", "\n      "), note)
	}
}

// writeReviewMD 导出 review 的 markdown：头部 + 批注 + patch，落到 <data>/cache/reviews/<id>.md。
func writeReviewMD(data string, rv weave.Review) (string, error) {
	dir := filepath.Join(data, "cache", "reviews")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, rv.ID+".md")
	var b strings.Builder
	fmt.Fprintf(&b, "# review %s\n\n", rv.ID)
	fmt.Fprintf(&b, "- round: %d\n- status: %s\n- verdict: %s\n- author: %s\n",
		rv.Round, rv.Status, orDash(rv.Verdict), rv.Author)
	fmt.Fprintf(&b, "- created: %s\n- submitted: %s\n", rv.CreatedAt, orDash(rv.SubmittedAt))
	if d := rv.Diff; d != nil {
		fmt.Fprintf(&b, "- repo: %s\n- range: %s\n- base: %s\n- head: %s\n",
			d.Repo, d.Range, d.BaseSHA, d.HeadSHA)
	}
	if rv.Summary != "" {
		fmt.Fprintf(&b, "\n## summary\n\n%s\n", rv.Summary)
	}
	fmt.Fprintf(&b, "\n## comments (%d)\n\n", len(rv.Comments))
	for _, c := range rv.Comments {
		fmt.Fprintf(&b, "- `%s` **%s** %s:%d %s — %s\n", c.ID, c.Disposition, c.Path, c.Line, c.Side, c.Status)
		fmt.Fprintf(&b, "  %s\n", strings.ReplaceAll(c.Body, "\n", "\n  "))
	}
	if d := rv.Diff; d != nil {
		fmt.Fprintf(&b, "\n## patch\n\n```diff\n%s\n```\n", strings.TrimRight(d.Patch, "\n"))
		if d.Truncated {
			fmt.Fprintf(&b, "\n> patch 已截断：原始 %d 字节\n", d.Bytes)
		}
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	return p, nil
}

func encodeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// dataDir 返回导出的落盘根目录：--data，其次 WEAVE_DATA，最后 $HOME/.weave。
func dataDir(data string) string {
	if data = dataFlag(data); data != "" {
		return data
	}
	return filepath.Join(homeDir(), ".weave")
}

func countOpen(cs []weave.Comment) int {
	n := 0
	for _, c := range cs {
		if c.Status == weave.CommentOpen {
			n++
		}
	}
	return n
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func bytesOf(n int64) string {
	if n < 1024 {
		return strconv.FormatInt(n, 10) + "B"
	}
	return strconv.FormatInt(n/1024, 10) + "KiB"
}

func truncatedMark(d *weave.Diff) string {
	if d.Truncated {
		return fmt.Sprintf("（已截断，原始 %s）", bytesOf(d.Bytes))
	}
	return ""
}
