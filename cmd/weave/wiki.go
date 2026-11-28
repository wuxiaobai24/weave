package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wxb24/weave"
)

// cmdWiki 是 `weave wiki <read|write|patch|links|ls|rebuild>` 的入口。
func cmdWiki(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: weave wiki <read|write|patch|links|ls|rebuild> ...")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "read":
		return wikiRead(rest)
	case "write":
		return wikiWrite(rest)
	case "patch":
		return wikiPatch(rest)
	case "links":
		return wikiLinks(rest)
	case "ls", "list":
		return wikiLs(rest)
	case "rebuild":
		return wikiRebuild(rest)
	}
	return fmt.Errorf("未知的 wiki 子命令 %q", sub)
}

// openWiki 打开库并定位 <data>/wiki。--data 优先，其次 WEAVE_DATA，最后 $HOME/.weave。
func openWiki(data, dbPath string) (*weave.Wiki, func(), error) {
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
	return &weave.Wiki{Dir: weave.WikiDir(data), DB: db}, func() { db.Close() }, nil
}

// dataFlag 把 --data 与 WEAVE_DATA 归一成一个值。
func dataFlag(v string) string {
	if v != "" {
		return v
	}
	return os.Getenv("WEAVE_DATA")
}

func wikiRead(args []string) error {
	fs := flag.NewFlagSet("wiki read", flag.ExitOnError)
	section := fs.String("section", "", "只输出某个标题下的小节")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	dbPath := fs.String("db", "", "库文件路径，缺省 <data>/weave.db")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave wiki read <path> [--section <h2>] [--json]")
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
	return nil
}

func wikiWrite(args []string) error {
	fs := flag.NewFlagSet("wiki write", flag.ExitOnError)
	file := fs.String("file", "", "正文来源，- 表示 stdin")
	baseHash := fs.String("base-hash", "", "乐观锁基准 hash，不符则 409")
	sources := fs.String("sources", "", "逗号分隔的 sid:seq 或 sid:from-to")
	status := fs.String("status", "", "published | draft")
	agent := fs.Bool("agent", false, "以 weave:agent 身份提交，并受 human 区保护")
	force := fs.Bool("force", false, "允许整页覆盖，包括 human 区")
	msg := fs.String("message", "", "git commit message")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	dbPath := fs.String("db", "", "库文件路径，缺省 <data>/weave.db")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave wiki write <path> --file -|<f> [--base-hash h] [--sources ...] [--status draft]")
	}
	body, err := readBody(*file)
	if err != nil {
		return err
	}
	w, closer, err := openWiki(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	res, err := w.Write(weave.WriteOpts{
		Path: fs.Arg(0), Body: weave.SourcesWithFlag(body, splitList(*sources)),
		BaseHash: *baseHash, Status: *status, Agent: *agent, Force: *force, Message: *msg,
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
	fs := flag.NewFlagSet("wiki patch", flag.ExitOnError)
	replace := fs.String("replace", "", "要替换的旧文本")
	with := fs.String("with", "", "替换成的文本，可为空")
	baseHash := fs.String("base-hash", "", "乐观锁基准 hash")
	agent := fs.Bool("agent", false, "以 weave:agent 身份提交")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	dbPath := fs.String("db", "", "库文件路径，缺省 <data>/weave.db")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf(`用法: weave wiki patch <path> --replace "旧" --with "新" [--base-hash h]`)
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

func wikiLinks(args []string) error {
	fs := flag.NewFlagSet("wiki links", flag.ExitOnError)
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
	fs := flag.NewFlagSet("wiki ls", flag.ExitOnError)
	prefix := fs.String("prefix", "", "只看某个目录前缀")
	asJSON := fs.Bool("json", false, "输出 JSON")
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

func wikiRebuild(args []string) error {
	fs := flag.NewFlagSet("wiki rebuild", flag.ExitOnError)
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

// reportWrite 打印写入结果与告警。
func reportWrite(res weave.WriteResult) {
	action := "updated"
	if res.Created {
		action = "created"
	}
	fmt.Printf("%s %s  hash=%s  links=%d\n", action, res.Path, res.Hash[:12], res.Links)
	if len(res.Sources) > 0 {
		fmt.Printf("sources: %s\n", strings.Join(res.Sources, ","))
	}
	for _, w := range res.Warn {
		fmt.Fprintln(os.Stderr, "warn:", w)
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
