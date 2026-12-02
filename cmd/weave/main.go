package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/wuxiaobai24/weave"
)

func main() {
	if len(os.Args) < 2 {
		usage(os.Stderr)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "index":
		err = cmdIndex(args)
	case "stats":
		err = cmdStats(args)
	case "sessions":
		err = cmdSessions(args)
	case "search":
		err = cmdSearch(args)
	case "show":
		err = cmdShow(args)
	case "resume":
		err = cmdResume(args)
	case "serve":
		err = cmdServe(args)
	case "local":
		err = cmdLocal(args)
	case "edge":
		err = cmdEdge(args)
	case "ingest":
		err = cmdIngest(args)
	case "wiki":
		err = cmdWiki(args)
	case "review":
		err = cmdReview(args)
	case "send":
		err = cmdSend(args)
	case "msg":
		err = cmdMsg(args)
	case "skill":
		err = cmdSkill(args)
	case "artifact":
		err = cmdArtifact(args)
	case "gate":
		err = cmdGate(args)
	case "export":
		err = cmdExport(args)
	case "restore":
		err = cmdRestore(args)
	case "--version", "version":
		fmt.Println("weave " + weave.Version)
		return
	case "-h", "--help", "help":
		if len(args) > 0 {
			if subcommandHelp("", args) {
				return
			}
			usage(os.Stderr)
			os.Exit(2)
		}
		usage(os.Stdout)
		return
	default:
		usage(os.Stderr)
		os.Exit(2)
	}
	if err != nil {
		var ec *exitCodeError
		if errors.As(err, &ec) {
			// 闸门的 wait 自己定退出码：1 表示人没批准，不补打 stderr。
			if msg := err.Error(); msg != "" {
				fmt.Fprintln(os.Stderr, "weave:", msg)
			}
			os.Exit(ec.Code)
		}
		fmt.Fprintln(os.Stderr, "weave:", err)
		os.Exit(1)
	}
}

// usage 打印全部子命令。正常查帮助写 stdout，用法错误写 stderr。
func usage(w io.Writer) {
	fmt.Fprint(w, "weave — 多机多 harness 的 agent 会话索引\n\n每个子命令下面一句话说明它做什么。\n\n")
	for i, g := range []string{"", "产物", "wiki", "评审", "闸门", "消息", "skill"} {
		if i > 0 {
			fmt.Fprint(w, "\n")
		}
		printGroupUsages(w, g)
	}
	printDataNote(w)
}

func cmdIndex(args []string) error {
	fs := newFlags("index")
	force := fs.Bool("force", false, "忽略 mtime/size，强制重解析全部文件")
	harn := fs.String("harness", "", "只索引指定 harness，逗号分隔")
	mach := fs.String("machine", "", "只索引指定 machine，逗号分隔")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	dir := dataFlag(*data)
	dbPath := weave.DbPath(dir)
	db, err := weave.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	ix := &weave.Indexer{
		DB: db, Home: homeDir(), Data: dir, Log: os.Stderr, Force: *force,
		Harn: setOf(*harn), Mach: setOf(*mach),
	}
	st, err := ix.Index()
	if err != nil {
		return err
	}
	ev, ss, err := weave.Count(db)
	if err != nil {
		return err
	}
	fmt.Printf("scanned=%d reindexed=%d skipped=%d failed=%d +events=%d\n",
		st.Scanned, st.Indexed, st.Skipped, st.Failed, st.Events)
	fmt.Printf("db: %d sessions / %d events · %s\n", ss, ev, dbPath)
	for _, h := range weave.SourceNames() {
		if n := st.PerHarnes[h]; n > 0 {
			fmt.Printf("  %s: +%d\n", h, n)
		}
	}
	return nil
}

func cmdStats(args []string) error {
	fs := newFlags("stats")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	db, err := weave.Open(weave.DbPath(dataFlag(*data)))
	if err != nil {
		return err
	}
	defer db.Close()
	stats, tot, err := weave.Stats(db)
	if err != nil {
		return err
	}
	fmt.Printf("%-8s %10s %10s %14s   %s\n", "harness", "sessions", "events", "chars", "first→last")
	nchar := int64(0)
	for _, s := range stats {
		nchar += s.Chars
		fmt.Printf("%-8s %10d %10d %14s   %s → %s\n", s.Harness, s.Sessions, s.Events,
			comma(s.Chars), shortDate(s.First), shortDate(s.Last))
	}
	fmt.Printf("\ntotal: %s events / %d sessions / %s chars\n", comma(int64(tot.Events)), tot.Sessions, comma(nchar))
	return nil
}

// searchInModes 是 search --in 接受的范围名。
var searchInModes = []string{"all", "sessions", "wiki", "artifacts"}

// searchSectionLimit 是 --in all 时每段最多打印的条数。
const searchSectionLimit = 10

// sessionSnippetWidth 是会话语义摘要的半径，与改动前的 CLI 一致。
const sessionSnippetWidth = 110

func cmdSearch(args []string) error {
	fs := newFlags("search")
	limit := fs.Int("limit", 20, "最多返回条数")
	in := fs.String("in", "all", "检索范围: all|sessions|wiki|artifacts")
	machine := fs.String("machine", "", "限定 machine")
	harness := fs.String("harness", "", "限定 harness")
	kind := fs.String("kind", "", "限定 kind")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if !stringIn(*in, searchInModes) {
		return fmt.Errorf("--in 只能是 %s，收到 %q", strings.Join(searchInModes, "|"), *in)
	}
	q := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(q) == "" {
		return fmt.Errorf(`用法: weave search "<query>" [--in all|sessions|wiki|artifacts]`)
	}
	dir := dataFlag(*data)
	dbPath := weave.DbPath(dir)
	db, err := weave.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	// --in sessions 是改动前的行为，一条路径都不多走，输出逐字节保持一致。
	if *in == "sessions" {
		return searchSessions(db, dbPath, q, *limit, *machine, *harness, *kind, *asJSON)
	}
	sessLimit := *limit
	if *in == "all" {
		sessLimit = searchSectionLimit
	}
	var sess []weave.Hit
	if *in == "all" || *in == "sessions" {
		if sess, err = weave.Search(db, weave.SearchOpts{Query: q, Limit: sessLimit,
			Machine: *machine, Harness: *harness, Kind: *kind}); err != nil {
			return err
		}
	}
	var wikiHits []weave.WikiHit
	if *in == "all" || *in == "wiki" {
		if wikiHits, err = weave.SearchWiki(&weave.Wiki{Dir: weave.WikiDir(dir), DB: db}, q, sessLimit); err != nil {
			return err
		}
	}
	var artHits []weave.ArtifactHit
	if *in == "all" || *in == "artifacts" {
		if artHits, err = weave.SearchArtifacts(context.Background(), db, q, sessLimit); err != nil {
			return err
		}
	}
	if *asJSON {
		out := map[string]any{}
		if sess != nil {
			out["sessions"] = sess
		}
		if wikiHits != nil {
			out["wiki"] = wikiHits
		}
		if artHits != nil {
			out["artifacts"] = artHits
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(out)
	}
	if *in == "wiki" {
		printWikiHits(wikiHits)
		return nil
	}
	if *in == "artifacts" {
		printArtifactHits(artHits)
		return nil
	}
	// --in all：分三段，空段不打印。
	if len(sess) == 0 && len(wikiHits) == 0 && len(artHits) == 0 {
		fmt.Println("no hits")
		return nil
	}
	first := true
	section := func(name string) {
		if !first {
			fmt.Println()
		}
		first = false
		fmt.Println(name)
	}
	if len(sess) > 0 {
		section("会话")
		printSessionHits(sess, q, sessionSnippetWidth)
	}
	if len(wikiHits) > 0 {
		section("wiki")
		printWikiHits(wikiHits)
	}
	if len(artHits) > 0 {
		section("产物")
		printArtifactHits(artHits)
	}
	fmt.Printf("\n%d 条  (db=%s)\n", len(sess)+len(wikiHits)+len(artHits), dbPath)
	return nil
}

// searchSessions 是 --in sessions 的完整行为，输出格式与改动前逐字节相同。
func searchSessions(db *sql.DB, dbPath, q string, limit int, machine, harness, kind string, asJSON bool) error {
	hits, err := weave.Search(db, weave.SearchOpts{
		Query: q, Limit: limit, Machine: machine, Harness: harness, Kind: kind,
	})
	if err != nil {
		return err
	}
	if asJSON {
		if hits == nil {
			hits = []weave.Hit{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(hits)
	}
	if len(hits) == 0 {
		fmt.Println("no hits")
		return nil
	}
	printSessionHits(hits, q, sessionSnippetWidth)
	fmt.Printf("\n%d hits  (db=%s)\n", len(hits), dbPath)
	return nil
}

// printSessionHits 打印会话命中，每条两行：一行元信息、一行摘要。
func printSessionHits(hits []weave.Hit, q string, snippetWidth int) {
	for i, h := range hits {
		fmt.Printf("[%d] id=%d:%d  machine=%s harness=%s  %s  %s/%s\n", i+1, h.SID, h.Seq,
			h.Machine, h.Harness, weave.FormatTS(h.TS), h.Role, h.Kind)
		fmt.Printf("    %s\n", weave.Snippet(h.Text, q, snippetWidth))
	}
}

// printWikiHits 打印 wiki 命中：`wiki  <path>  <片段>`。
func printWikiHits(hits []weave.WikiHit) {
	if len(hits) == 0 {
		fmt.Println("no hits")
		return
	}
	for _, h := range hits {
		fmt.Printf("wiki  %s  %s\n", h.Path, h.Snippet)
	}
}

// printArtifactHits 打印产物命中：`artifact <id>  <name>  <mime> <size>`。
func printArtifactHits(hits []weave.ArtifactHit) {
	if len(hits) == 0 {
		fmt.Println("no hits")
		return
	}
	for _, a := range hits {
		fmt.Printf("artifact %d  %s  %s %s\n", a.ID, a.Name, a.Mime, weave.ArtifactSize(a.Size))
	}
}

// stringIn 报告 v 是否等于 list 里的某一项。
func stringIn(v string, list []string) bool {
	for _, s := range list {
		if v == s {
			return true
		}
	}
	return false
}

func cmdShow(args []string) error {
	fs := newFlags("show")
	radius := fs.Int("radius", 3, "前后各展开多少条")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave show <id>:<seq>")
	}
	id, seq, err := parseRef(fs.Arg(0))
	if err != nil {
		return err
	}
	db, err := weave.Open(weave.DbPath(dataFlag(*data)))
	if err != nil {
		return err
	}
	defer db.Close()
	c, err := weave.Show(db, id, seq, *radius)
	if err != nil {
		return err
	}
	s := c.Session
	fmt.Printf("# %s on %s  (id=%d  %s)\n", s.Harness, s.Machine, s.ID, s.NativeID)
	fmt.Printf("# %s\n", s.Title)
	fmt.Printf("# cwd=%s  model=%s  %s → %s  msgs=%d\n", s.Cwd, s.Model,
		weave.FormatTS(s.StartedAt), weave.FormatTS(s.EndedAt), s.NMsg)
	fmt.Printf("# src=%s\n\n", s.SrcPath)
	for _, e := range c.Events {
		mark := " "
		if e.Seq == c.HitSeq {
			mark = ">"
		}
		tool := ""
		if e.Tool != "" {
			tool = " [" + e.Tool + "]"
		}
		fmt.Printf("%s --- id=%d:%d %s %s/%s%s L%d\n", mark, s.ID, e.Seq,
			weave.FormatTS(e.TS), e.Role, e.Kind, tool, e.Line)
		fmt.Println(e.Text)
	}
	return nil
}

// parseRef 解析 <id>:<seq>。
func parseRef(s string) (int64, int, error) {
	i := strings.LastIndexByte(s, ':')
	if i <= 0 {
		return 0, 0, fmt.Errorf("引用格式应为 <id>:<seq>，收到 %q", s)
	}
	id, err := strconv.ParseInt(s[:i], 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("id 不是整数: %q", s[:i])
	}
	seq, err := strconv.Atoi(s[i+1:])
	if err != nil {
		return 0, 0, fmt.Errorf("seq 不是整数: %q", s[i+1:])
	}
	return id, seq, nil
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

func setOf(s string) map[string]bool {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	out := map[string]bool{}
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out[p] = true
		}
	}
	return out
}

// comma 千位分隔。
func comma(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

// shortDate 把库里的 UTC 时间按 time.Local 取日期，跨零点时不会错到前一天。
func shortDate(s string) string {
	if d, ok := parseLocal(s); ok {
		return d.Format("2006-01-02")
	}
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// permute 把选项搬到位置参数之前，支持 weave search "x" --limit 3 的写法。
func permute(fs *flag.FlagSet, args []string) []string {
	isFlag := func(a string) bool {
		if a == "--" {
			return true
		}
		if len(a) < 2 || a[0] != '-' {
			return false
		}
		if strings.HasPrefix(a, "--") {
			name := strings.TrimPrefix(a, "--")
			if i := strings.IndexByte(name, '='); i >= 0 {
				name = name[:i]
			}
			return fs.Lookup(name) != nil
		}
		return fs.Lookup(a[1:]) != nil
	}
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i+1:]...)
			break
		}
		if !isFlag(a) {
			rest = append(rest, a)
			continue
		}
		flags = append(flags, a)
		// 形如 --limit 3 的布尔之外选项，把值一起带走。
		if !strings.Contains(a, "=") {
			name := strings.TrimLeft(a, "-")
			if f := fs.Lookup(name); f != nil {
				if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
					if i+1 < len(args) {
						i++
						flags = append(flags, args[i])
					}
				}
			}
		}
	}
	return append(flags, rest...)
}
