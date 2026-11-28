package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/wxb24/weave"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "index":
		err = cmdIndex(args)
	case "stats":
		err = cmdStats(args)
	case "search":
		err = cmdSearch(args)
	case "show":
		err = cmdShow(args)
	case "serve":
		err = cmdServe(args)
	case "edge":
		err = cmdEdge(args)
	case "wiki":
		err = cmdWiki(args)
	case "review":
		err = cmdReview(args)
	case "send":
		err = cmdSend(args)
	case "msg":
		err = cmdMsg(args)
	case "-h", "--help", "help":
		usage()
		return
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "weave:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `weave — 多机多 harness 的 agent 会话索引

用法:
  weave index [--force] [--harness h[,...]] [--machine m[,...]]
  weave stats
  weave search "<query>" [--limit 20] [--machine m] [--harness h] [--kind k] [--json]
  weave show <id>:<seq> [--radius 3]
  weave serve [--addr 127.0.0.1:18080] [--token t] [--no-auth] [--data dir]
  weave edge  --hub ws://127.0.0.1:18080 --token t [--machine m1] [--home dir] [--verbose]
  weave wiki read <path> [--section <h2>] [--json]
  weave wiki write <path> --file -|<f> [--base-hash h] [--sources 44:120-160,...] [--status draft] [--agent]
  weave wiki patch <path> --replace "旧" --with "新" [--base-hash h] [--agent]
  weave wiki links <path>
  weave wiki ls [--prefix topics/] [--json]
  weave wiki rebuild
  weave review open --repo /abs/path --range HEAD~1..HEAD | HEAD..WORKTREE [--json]
  weave review show <id> [--json] [--out]
  weave review ls [--status draft|submitted|addressed] [--json]
  weave review comment add <id> --path p --line n --side new --disposition blocking --body "…"
  weave review submit <id> --verdict request_changes --summary "…"
  weave review reply <id> --comment cid --status resolved --note "已改"
  weave review done <id>
  weave send "<body>" [--action] [--page <path>] [--session <id>] [--json] [--data dir]
  weave msg ls [--kind note|action] [--unread] [--limit 50] [--json] [--data dir]
  weave msg read <id> [--data dir]

数据目录优先级: --data > $WEAVE_DATA > $HOME/.weave
库文件: `+weave.DbPath("")+`
`)
}

func cmdIndex(args []string) error {
	fs := flag.NewFlagSet("index", flag.ExitOnError)
	force := fs.Bool("force", false, "忽略 mtime/size，强制重解析全部文件")
	harn := fs.String("harness", "", "只索引指定 harness，逗号分隔")
	mach := fs.String("machine", "", "只索引指定 machine，逗号分隔")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	dbPath := weave.DbPath(dataFlag(*data))
	db, err := weave.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	ix := &weave.Indexer{
		DB: db, Home: homeDir(), Log: os.Stderr, Force: *force,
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
	fs := flag.NewFlagSet("stats", flag.ExitOnError)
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

func cmdSearch(args []string) error {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	limit := fs.Int("limit", 20, "最多返回条数")
	machine := fs.String("machine", "", "限定 machine")
	harness := fs.String("harness", "", "限定 harness")
	kind := fs.String("kind", "", "限定 kind")
	asJSON := fs.Bool("json", false, "输出 JSON 数组")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	q := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(q) == "" {
		return fmt.Errorf(`用法: weave search "<query>"`)
	}
	dbPath := weave.DbPath(dataFlag(*data))
	db, err := weave.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	hits, err := weave.Search(db, weave.SearchOpts{
		Query: q, Limit: *limit, Machine: *machine, Harness: *harness, Kind: *kind,
	})
	if err != nil {
		return err
	}
	if *asJSON {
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
	for i, h := range hits {
		fmt.Printf("[%d] id=%d:%d  machine=%s harness=%s  %s  %s/%s\n", i+1, h.SID, h.Seq,
			h.Machine, h.Harness, weave.FormatTS(h.TS), h.Role, h.Kind)
		fmt.Printf("    %s\n", weave.Snippet(h.Text, q, 110))
	}
	fmt.Printf("\n%d hits  (db=%s)\n", len(hits), dbPath)
	return nil
}

func cmdShow(args []string) error {
	fs := flag.NewFlagSet("show", flag.ExitOnError)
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

func shortDate(s string) string {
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
