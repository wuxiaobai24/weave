package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wuxiaobai24/weave"
)

// cmdWiki 是 `weave wiki <read|write|patch|rename|links|ls|rebuild|lint|publish|confirm>` 的入口。
func cmdWiki(args []string) error {
	if subcommandHelp("wiki", args) {
		return nil
	}
	if len(args) == 0 {
		return fmt.Errorf("用法: weave wiki <read|write|patch|rename|delete|links|ls|rebuild|lint|publish|confirm|comment|comments> ...")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "read":
		return wikiRead(rest)
	case "write":
		return wikiWrite(rest)
	case "patch":
		return wikiPatch(rest)
	case "rename":
		return wikiRename(rest)
	case "delete":
		return wikiDelete(rest)
	case "links":
		return wikiLinks(rest)
	case "ls", "list":
		return wikiLs(rest)
	case "rebuild":
		return wikiRebuild(rest)
	case "lint":
		return wikiLint(rest)
	case "publish":
		return wikiPublish(rest)
	case "confirm":
		return wikiConfirm(rest)
	case "comment":
		return cmdWikiComment(rest)
	case "comments":
		return cmdWikiComments(rest)
	}
	return fmt.Errorf("未知的 wiki 子命令 %q", sub)
}

// openWiki 打开库并定位 <data>/wiki。data 已经过 DataDir 归一。
func openWiki(data, dbPath string) (*weave.Wiki, func(), error) {
	if dbPath == "" {
		dbPath = weave.DbPath(data)
	}
	db, err := weave.Open(dbPath)
	if err != nil {
		return nil, nil, err
	}
	return &weave.Wiki{Dir: weave.WikiDir(data), DB: db}, func() { db.Close() }, nil
}

// dataFlag 把 --data 与 WEAVE_DATA 归一，全部子命令共用同一个解析。
func dataFlag(v string) string { return weave.DataDir(v) }

func wikiRead(args []string) error {
	fs := newFlags("wiki read")
	section := fs.String("section", "", "只输出某个标题下的小节")
	asJSON := fs.Bool("json", false, "输出 JSON")
	withComments := fs.Bool("with-comments", false, "正文后附「批注」段，改页面前必读")
	hub := fs.String("hub", "", "从远程 hub 读：url 或 $WEAVE_URL；给了就不开本机库")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	dbPath := fs.String("db", "", "库文件路径，缺省 <data>/weave.db")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave wiki read <path> [--section <h2>] [--json] [--with-comments] [--hub <url>]")
	}
	if c := newHubClient(*hub, "", *data); c != nil {
		return wikiReadRemote(c, fs.Arg(0), *section, *withComments, *asJSON)
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	pg, err := w.Read(fs.Arg(0))
	if err != nil {
		return err
	}
	if *section != "" {
		body, err := weave.Section(pg.Body, *section)
		if err != nil {
			return err
		}
		pg.Body = body
	}
	if *asJSON {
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
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(pg)
	}
	fmt.Print(pg.Body)
	if !strings.HasSuffix(pg.Body, "\n") {
		fmt.Println()
	}
	// 状态与确认是两个独立的事实：有出处不等于人看过，所以两行都打。
	// 走 stderr，`weave wiki read > 文件` 拿到的仍是纯正文。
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
	if *withComments {
		return printCommentsSection(w, pg.Path)
	}
	return nil
}

// printCommentsSection 在正文后追加「批注」段：未解决的全部列出，已解决的给一行提示。
func printCommentsSection(w *weave.Wiki, path string) error {
	st := &weave.WikiCommentStore{DB: w.DB}
	open, err := st.List(path, false)
	if err != nil {
		return err
	}
	all, err := st.List(path, true)
	if err != nil {
		return err
	}
	// 标题数的是顶层批注（线程条数），回复挂在各自线程下跟随展示。
	threads := weave.ThreadsOf(open)
	fmt.Printf("\n## 批注（%d 条未解决）\n", len(threads))
	if len(threads) == 0 {
		fmt.Println("没有未解决的批注。")
	}
	replies := map[int64][]weave.WikiComment{}
	for _, c := range open {
		if c.ParentID != 0 {
			replies[c.ParentID] = append(replies[c.ParentID], c)
		}
	}
	for _, th := range threads {
		for _, c := range th.Comments {
			fmt.Printf("- [%d] anchor:%s… 引用「%s」\n", c.ID, th.Anchor[:4], firstRunes(c.Quote, 40))
			fmt.Printf("  %s @ %s: %s\n", c.Author, formatTS(c.CreatedAt), c.Body)
			for _, r := range replies[c.ID] {
				fmt.Printf("  ↳ [%d] %s @ %s: %s\n", r.ID, r.Author, formatTS(r.CreatedAt), r.Body)
			}
		}
	}
	if n := len(all) - len(open); n > 0 {
		fmt.Printf("\n另有 %d 条已解决的批注（weave wiki comments %s --all 查看）\n", n, path)
	}
	return nil
}

func wikiWrite(args []string) error {
	fs := newFlags("wiki write")
	file := fs.String("file", "", "正文来源，- 表示 stdin")
	baseHash := fs.String("base-hash", "", "乐观锁基准 hash，不符则 409")
	sources := fs.String("sources", "", "逗号分隔的 sid:seq 或 sid:from-to，全页合法才 published")
	forcePublish := fs.Bool("force-publish", false, "无 sources 也标 published，显式承担风险")
	agent := fs.Bool("agent", false, "以 weave:agent 身份提交，并受 human 区保护")
	force := fs.Bool("force", false, "允许整页覆盖，包括 human 区")
	msg := fs.String("message", "", "git commit message")
	hub := fs.String("hub", "", "写到远程 hub；给了就不开本机库")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	dbPath := fs.String("db", "", "库文件路径，缺省 <data>/weave.db")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave wiki write <path> --file -|<f> [--base-hash h] [--sources ...] [--force-publish] [--hub <url>]")
	}
	body, err := readBody(*file)
	if err != nil {
		return err
	}
	if c := newHubClient(*hub, "", *data); c != nil {
		// 远端拿不到本地库，指纹绑定交给 hub 侧完成；这里只传字面 refs。
		return wikiWriteRemote(c, fs.Arg(0), body, *baseHash, splitList(*sources),
			*force, *forcePublish, *agent, false)
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	// 自动把 --sources 绑上指纹：位置序号会随插入消息平移，指纹才能认住原文。
	// 已经手写了 @ 的保留原样，查不到指纹的保留旧形式并把原因写到 stderr。
	refs, miss := w.WithFingerprints(splitList(*sources))
	for _, s := range miss {
		fmt.Fprintf(os.Stderr, "warn: 查不到 %s 的事件指纹，引用保持不带指纹的形式\n", s)
	}
	res, err := w.Write(weave.WriteOpts{
		Path: fs.Arg(0), Body: weave.SourcesWithFlag(body, refs),
		BaseHash: *baseHash, Agent: *agent, Force: *force, ForcePublish: *forcePublish, Message: *msg,
	})
	if err != nil {
		var ce *weave.ConflictError
		if errors.As(err, &ce) {
			fmt.Fprintf(os.Stderr, "weave wiki write: 409 conflict\ncurrent_hash: %s\nchanged_by: %s\n",
				ce.CurrentHash, orDash(ce.ChangedBy))
			os.Exit(1)
		}
		return err
	}
	reportWrite(res)
	return nil
}

func wikiPatch(args []string) error {
	fs := newFlags("wiki patch")
	replace := fs.String("replace", "", "要替换的旧文本")
	with := fs.String("with", "", "替换成的文本，可为空")
	baseHash := fs.String("base-hash", "", "乐观锁基准 hash")
	agent := fs.Bool("agent", false, "以 weave:agent 身份提交")
	hub := fs.String("hub", "", "写到远程 hub；给了就不开本机库")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	dbPath := fs.String("db", "", "库文件路径，缺省 <data>/weave.db")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf(`用法: weave wiki patch <path> --replace "旧" --with "新" [--base-hash h] [--hub <url>]`)
	}
	if c := newHubClient(*hub, "", *data); c != nil {
		return wikiPatchRemote(c, fs.Arg(0), *replace, *with, *baseHash, *agent, false)
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	res, err := w.Patch(fs.Arg(0), *replace, *with, *baseHash, *agent)
	if err != nil {
		var ce *weave.ConflictError
		if errors.As(err, &ce) {
			fmt.Fprintf(os.Stderr, "weave wiki patch: 409 conflict\ncurrent_hash: %s\nchanged_by: %s\n",
				ce.CurrentHash, orDash(ce.ChangedBy))
			os.Exit(1)
		}
		return err
	}
	reportWrite(res)
	return nil
}

// wikiRename 把一页移到新路径，改掉全库指向它的链接，旧路径留跳转页。
func wikiRename(args []string) error {
	fs := newFlags("wiki rename")
	noRedirect := fs.Bool("no-redirect", false, "旧路径不留跳转页")
	asJSON := fs.Bool("json", false, "输出 JSON")
	hub := fs.String("hub", "", "写到远程 hub；给了就不开本机库")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return fmt.Errorf("用法: weave wiki rename <old-path> <new-path> [--no-redirect] [--json] [--hub <url>]")
	}
	if c := newHubClient(*hub, "", *data); c != nil {
		return wikiRenameRemote(c, fs.Arg(0), fs.Arg(1), *noRedirect, *asJSON)
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	res, err := w.Rename(fs.Arg(0), fs.Arg(1), weave.RenameOpts{NoRedirect: *noRedirect})
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(res)
	}
	fmt.Printf("renamed %s -> %s，改写 %d 处链接，%d 个页面受影响\n", res.Old, res.New, res.Links, res.Pages)
	if res.Stub {
		fmt.Printf("旧路径留了跳转页: %s\n", res.Old)
	}
	return nil
}

func wikiLinks(args []string) error {
	fs := newFlags("wiki links")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave wiki links <path>")
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	pg, err := w.Read(fs.Arg(0))
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(struct {
			Path      string           `json:"path"`
			Links     []weave.WikiLink `json:"links"`
			Backlinks []weave.WikiLink `json:"backlinks"`
		}{pg.Path, pg.Links, pg.Back})
	}
	fmt.Printf("%s\n", pg.Path)
	if len(pg.Back) == 0 {
		fmt.Println("反链: 无")
	} else {
		fmt.Println("反链:")
		for _, l := range pg.Back {
			fmt.Printf("  ← %s  (%q, %s)\n", l.From, l.Anchor, l.Kind)
		}
	}
	if len(pg.Links) == 0 {
		fmt.Println("出链: 无")
	} else {
		fmt.Println("出链:")
		for _, l := range pg.Links {
			mark := ""
			if l.Broken {
				mark = "  [broken]"
			}
			fmt.Printf("  → %s  (%q, %s)%s\n", l.To, l.Anchor, l.Kind, mark)
		}
	}
	return nil
}

func wikiLs(args []string) error {
	fs := newFlags("wiki ls")
	prefix := fs.String("prefix", "", "只看某个目录前缀")
	asJSON := fs.Bool("json", false, "输出 JSON")
	hub := fs.String("hub", "", "从远程 hub 读；给了就不开本机库")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if c := newHubClient(*hub, "", *data); c != nil {
		return wikiLsRemote(c, *prefix, *asJSON)
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	items, err := w.List(*prefix)
	if err != nil {
		return err
	}
	if *asJSON {
		if items == nil {
			items = []weave.PageInfo{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(items)
	}
	if len(items) == 0 {
		fmt.Println("wiki 还是空的")
		return nil
	}
	for _, it := range items {
		mark := " "
		if it.Status == "draft" {
			mark = "·"
		}
		fmt.Printf("%s %-40s  %-9s  %s  %s\n", mark, it.Path, it.Status, it.UpdatedBy, it.Title)
	}
	fmt.Printf("\n共 %d 页\n", len(items))
	return nil
}

// wikiPublish 把 draft 发出去：只改状态，不动正文与 git。
// --all 时逐条打印，--prefix 收窄范围。
func wikiPublish(args []string) error {
	fs := newFlags("wiki publish")
	all := fs.Bool("all", false, "发布全部 draft")
	prefix := fs.String("prefix", "", "--all 时只看某个目录前缀")
	hub := fs.String("hub", "", "写到远程 hub；给了就不开本机库")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if !*all && fs.NArg() < 1 {
		return fmt.Errorf("用法: weave wiki publish <path> | --all [--prefix topics/] [--hub <url>]")
	}
	if *all && fs.NArg() > 0 {
		return fmt.Errorf("--all 与页面路径二选一")
	}
	if c := newHubClient(*hub, "", *data); c != nil {
		if *all {
			return fmt.Errorf("--all 目前只在本地库支持；远程请逐页 publish")
		}
		return wikiPublishRemote(c, fs.Arg(0), false)
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	if !*all {
		res, err := w.Publish(fs.Arg(0))
		if err != nil {
			return err
		}
		reportPublish(res)
		return nil
	}
	list, err := w.PublishPrefix(*prefix)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("没有待发布的页面")
		return nil
	}
	for _, res := range list {
		reportPublish(res)
	}
	fmt.Printf("\n共发布 %d 页\n", len(list))
	return nil
}

// reportPublish 打印一页的发布结果；仍无 sources 的提示走 stderr，不污染批量输出。
func reportPublish(res weave.PublishResult) {
	fmt.Printf("published %s  %s -> %s\n", res.Path, res.From, weave.PageStatusPublished)
	if res.NoSources {
		fmt.Fprintln(os.Stderr, "warn: 该页仍无 sources，结论未经对话验证")
	}
	for _, s := range res.Drifted {
		fmt.Fprintf(os.Stderr, "warn: 来源 %s 的内容已变化，引用不再对应原文\n", sourceLoc(s))
	}
}

// sourceLoc 去掉引用末尾的 @指纹，只留 sid:seq，方便人直接回查。
func sourceLoc(ref string) string {
	if i := strings.LastIndexByte(ref, '@'); i > 0 {
		return ref[:i]
	}
	return ref
}

// wikiConfirm 记下「人已核对过这一页的结论」。
// 它跟 published 是两件事：发布说的是有出处，确认说的是人看过。
func wikiConfirm(args []string) error {
	fs := newFlags("wiki confirm")
	by := fs.String("by", "", "确认人，缺省 weave:human")
	hub := fs.String("hub", "", "写到远程 hub；给了就不开本机库")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave wiki confirm <path> [--by <author>] [--hub <url>]")
	}
	if c := newHubClient(*hub, "", *data); c != nil {
		return wikiConfirmRemote(c, fs.Arg(0), *by, false)
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	res, err := w.Confirm(fs.Arg(0), *by)
	if err != nil {
		return err
	}
	fmt.Printf("confirmed %s  已由 %s 于 %s 确认\n", res.Path, res.ConfirmedBy, res.ConfirmedAt)
	return nil
}

func wikiRebuild(args []string) error {
	fs := newFlags("wiki rebuild")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	n, err := w.Rebuild()
	if err != nil {
		return err
	}
	fmt.Printf("rebuild: %d 页\n", n)
	return nil
}

// wikiLint 列出无来源页 / 断链页 / 孤儿页；--fix 把无来源的 published 降级为 draft。
func wikiLint(args []string) error {
	fs := newFlags("wiki lint")
	fix := fs.Bool("fix", false, "把无 sources 的 published 页面降级为 draft")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	report, err := w.Lint(*fix)
	if err != nil {
		return err
	}
	printLint(report)
	return nil
}

// printLint 把三张清单打印到 stdout，降级明细打印到 stderr。
func printLint(rep weave.LintReport) {
	groups := []struct {
		title string
		items []string
	}{
		{"无来源页", rep.NoSources},
		{"证据漂移页", rep.Drifted},
		{"断链页", rep.BrokenLinks},
		{"孤儿页", rep.Orphans},
	}
	for _, g := range groups {
		fmt.Printf("%s · %d\n", g.title, len(g.items))
		for _, it := range g.items {
			fmt.Printf("  %s\n", it)
		}
	}
	if len(rep.Fixed) > 0 {
		fmt.Printf("降级为 draft · %d\n", len(rep.Fixed))
		for _, it := range rep.Fixed {
			fmt.Fprintf(os.Stderr, "demote: %s published -> draft\n", it)
		}
	}
	if rep.Clean() {
		fmt.Println("lint: 干净")
		return
	}
	fmt.Printf("\n共 %d 个问题\n", len(rep.NoSources)+len(rep.Drifted)+len(rep.BrokenLinks)+len(rep.Orphans))
	if len(rep.Drifted) > 0 {
		fmt.Println("证据漂移：引用的消息内容已变，请重新核对原文，或把引用改到新位置（weave wiki patch）")
	}
}

// reportWrite 打印写入结果、状态、告警与提示。
// reportWrite 打印一次写入的结果。hash 只显示前 12 位：完整的 64 位在终端里没法读，
// 需要完整值时用 --json。远端响应异常时 hash 可能不满 12 位，这里按实际长度截。
func reportWrite(res weave.WriteResult) {
	action := "updated"
	if res.Created {
		action = "created"
	}
	short := res.Hash
	if len(short) > 12 {
		short = short[:12]
	}
	fmt.Printf("%s %s  hash=%s  links=%d  status=%s\n", action, res.Path, short, res.Links, res.Status)
	if len(res.Sources) > 0 {
		fmt.Printf("sources: %s\n", strings.Join(res.Sources, ","))
	}
	for _, w := range res.Warn {
		fmt.Fprintln(os.Stderr, "warn:", w)
	}
	for _, h := range res.Hint {
		fmt.Fprintln(os.Stderr, "hint:", h)
	}
}

// readBody 从 -（stdin）或文件读取正文。
func readBody(file string) (string, error) {
	switch file {
	case "-":
		b, err := io.ReadAll(os.Stdin)
		return string(b), err
	case "":
		return "", fmt.Errorf("必须给 --file - 或 --file <文件>")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// wikiDelete 删掉一页。删除不可恢复，所以要多给一个 --yes，
// 与 Web 上发布/删除前的确认弹窗是同一个意思。
func wikiDelete(args []string) error {
	fs := newFlags("wiki delete")
	yes := fs.Bool("yes", false, "确认删除；不给则只打印将要删的内容")
	asJSON := fs.Bool("json", false, "输出 JSON")
	hub := fs.String("hub", "", "删远程 hub 上的页；给了就不开本机库")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave wiki delete <path> [--yes] [--json] [--hub <url>]")
	}
	if c := newHubClient(*hub, "", *data); c != nil {
		if !*yes {
			return fmt.Errorf("删除不可恢复；确认后加 --yes")
		}
		return wikiDeleteRemote(c, fs.Arg(0), *asJSON)
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	pg, err := w.Read(fs.Arg(0))
	if err != nil {
		return err
	}
	if !*yes {
		return fmt.Errorf("%s 将被删除（正文 %d 字节）。确认后加 --yes", pg.Path, len(pg.Body))
	}
	if err := w.Delete(pg.Path); err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(struct {
			Deleted bool   `json:"deleted"`
			Path    string `json:"path"`
		}{true, pg.Path})
	}
	fmt.Printf("deleted %s\n", pg.Path)
	return nil
}
