package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wuxiaobai24/weave"
)

// 闸门 wait 的退出码约定。批准是唯一成功，超时与自身失败都算 2：
// 超时不是人做的决定，调用方不该把它当成「人看过并否了」来处理。
const (
	gateExitApproved = 0
	gateExitNotOK    = 1
	gateExitFailed   = 2
)

// gateWaitPoll 是 wait 默认的轮询间隔。
const gateWaitPoll = time.Second

// exitCodeError 让子命令自己指定退出码，main 见到它直接用它退出。
// Err 为 nil 表示「不打印任何东西」，人没批准就属于这种：结论已经通过 stdout 或
// --result-file 交出去了，再补一行 stderr 只是噪声。
type exitCodeError struct {
	Code int
	Err  error
}

func (e *exitCodeError) Error() string {
	if e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *exitCodeError) Unwrap() error { return e.Err }

// exitWith 把一个错误包成指定退出码；已经带退出码的保持不变。
func exitWith(code int, err error) error {
	if err == nil {
		return nil
	}
	var ec *exitCodeError
	if errors.As(err, &ec) {
		return err
	}
	return &exitCodeError{Code: code, Err: err}
}

// cmdGate 是 `weave gate <open|ls|show|wait|decide|comment>` 的入口。
func cmdGate(args []string) error {
	if subcommandHelp("gate", args) {
		return nil
	}
	if len(args) == 0 {
		return fmt.Errorf("用法: weave gate <open|ls|show|wait|decide|comment> ...")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "open":
		return exitWith(gateExitFailed, gateOpen(rest))
	case "ls", "list":
		return exitWith(gateExitFailed, gateLs(rest))
	case "show":
		return exitWith(gateExitFailed, gateShow(rest))
	case "wait":
		return gateWaitCmd(rest)
	case "decide":
		return exitWith(gateExitFailed, gateDecide(rest))
	case "comment":
		return exitWith(gateExitFailed, gateComment(rest))
	}
	return exitWith(gateExitFailed, fmt.Errorf("未知的 gate 子命令 %q", sub))
}

// openGates 打开库并构造 GateStore。Author 留空：CLI 侧的回退链在 GateStore 里。
func openGates(data, dbPath string) (*weave.GateStore, func(), error) {
	if dbPath == "" {
		dbPath = weave.DbPath(data)
	}
	db, err := weave.Open(dbPath)
	if err != nil {
		return nil, nil, err
	}
	return &weave.GateStore{DB: db, Author: gateAuthorOf(os.Getenv)}, func() { db.Close() }, nil
}

// gateAuthorOf 取提交方：$WEAVE_AUTHOR 优先，没有就按 agent:<machine>。
// 与 library 侧的回退链一致，CLI 只多读一个环境变量。
func gateAuthorOf(getenv func(string) string) string {
	if a := strings.TrimSpace(getenv("WEAVE_AUTHOR")); a != "" {
		return a
	}
	return "agent:" + weave.MachineID()
}

// gateOpen 把一份计划提交成 pending 闸门。正文可以给位置参数，也可以用 --file - 走标准输入。
func gateOpen(args []string) error {
	fs := newFlags("gate open")
	file := fs.String("file", "", "正文路径，- 表示标准输入")
	title := fs.String("title", "", "闸门标题，缺省取正文首个标题")
	kind := fs.String("kind", weave.GateKindPlan, "种类: plan|doc|diff")
	session := fs.Int64("session", 0, "关联会话 id，供 Web 回跳")
	ttl := fs.String("ttl", "", "有效期，如 30m / 2h；缺省不过期")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	src := strings.TrimSpace(*file)
	if src == "" && fs.NArg() > 0 {
		src = fs.Arg(0)
	}
	if src == "" {
		return fmt.Errorf(`用法: weave gate open <file>|--file - [--title T] [--kind plan|doc] [--ttl 30m] [--json]`)
	}
	body, err := readGateBody(src)
	if err != nil {
		return err
	}
	st, closer, err := openGates(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	ttlSec, err := gateTTLSeconds(*ttl)
	if err != nil {
		return err
	}
	g, err := st.Open(weave.Gate{
		Kind: *kind, Title: *title, Body: body, TTLSeconds: ttlSec, Machine: weave.MachineID(),
		SessionID: *session,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(g)
	}
	fmt.Printf("opened #%d  %s  %s  hash=%s\n", g.ID, g.Status, g.Kind, g.ShortHash())
	fmt.Printf("等人在 Web 上决定: %s/gate/%d\n", hubBase(""), g.ID)
	fmt.Printf("阻塞等待: weave gate wait %d --json --result-file /tmp/gate-%d.json\n", g.ID, g.ID)
	return nil
}

// readGateBody 读被审正文；"-" 表示标准输入。
func readGateBody(path string) (string, error) {
	var b []byte
	var err error
	if path == "-" {
		b, err = io.ReadAll(os.Stdin)
	} else {
		b, err = os.ReadFile(path)
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(b)) == "" {
		return "", errors.New("闸门正文是空的")
	}
	return string(b), nil
}

// gateTTLSeconds 把 30m / 2h 这样的时长换成秒；空串表示不过期。
func gateTTLSeconds(v string) (int64, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, nil
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n < 0 {
			return 0, fmt.Errorf("ttl 不能是负数：%q", v)
		}
		return n, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("ttl 应形如 30m / 2h，收到 %q", v)
	}
	return int64(d / time.Second), nil
}

func gateLs(args []string) error {
	fs := newFlags("gate ls")
	status := fs.String("status", "", "只列某个状态")
	limit := fs.Int("limit", 20, "最多列多少条")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	st, closer, err := openGates(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	list, err := st.List(weave.GateFilter{Status: *status, Limit: *limit})
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(list)
	}
	if len(list) == 0 {
		fmt.Println("没有符合条件的闸门")
		return nil
	}
	for _, g := range list {
		fmt.Printf("#%-4d %-10s %-8s %-6s %s  %s\n", g.ID, g.Status, g.Kind, g.ShortHash(),
			formatTS(g.CreatedAt), g.Title)
	}
	return nil
}

// gateShow 看一条闸门：正文 + 已发生的决定 + 批注。
func gateShow(args []string) error {
	fs := newFlags("gate show")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave gate show <id> [--json]")
	}
	id, err := parseGateID(fs.Arg(0))
	if err != nil {
		return err
	}
	st, closer, err := openGates(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	g, err := st.Show(id)
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(g)
	}
	fmt.Printf("#%d  %s  %s  hash=%s\n", g.ID, g.Status, g.Kind, g.ShortHash())
	fmt.Printf("标题: %s\n", g.Title)
	fmt.Printf("提交: %s", g.Author)
	if g.Machine != "" {
		fmt.Printf(" @ %s", g.Machine)
	}
	fmt.Printf(" · %s\n", formatTS(g.CreatedAt))
	if g.Decided() {
		fmt.Printf("决定: %s by %s · %s\n", g.Status, orDashCLI(g.DecidedBy), formatTS(g.DecidedAt))
		if g.Note != "" {
			fmt.Printf("附言: %s\n", g.Note)
		}
	}
	fmt.Printf("\n--- 正文 ---\n%s\n", g.Body)
	printGateComments(os.Stdout, g.Comments)
	return nil
}

// printGateComments 逐条打印批注：先按锚点分组，再列出每条与它的回复。
func printGateComments(w io.Writer, list []weave.WikiComment) {
	if len(list) == 0 {
		fmt.Fprintf(w, "\n没有批注\n")
		return
	}
	replies := map[int64][]weave.WikiComment{}
	for _, c := range list {
		if c.ParentID != 0 {
			replies[c.ParentID] = append(replies[c.ParentID], c)
		}
	}
	fmt.Fprintf(w, "\n--- 批注 · %d 条 ---\n", len(list))
	for _, th := range weave.ThreadsOf(list) {
		fmt.Fprintf(w, "anchor:%s  「%s」\n", th.Anchor, firstRunes(th.Quote, 40))
		for _, root := range th.Comments {
			fmt.Fprintf(w, "  [%d] %s: %s\n", root.ID, root.Author, root.Body)
			for _, r := range replies[root.ID] {
				fmt.Fprintf(w, "    ↳ [%d] %s: %s\n", r.ID, r.Author, r.Body)
			}
		}
	}
}

// gateDecision 是 wait 的结果，也是 --result-file 写出去的那条记录。
type gateDecision struct {
	Decision string              `json:"decision"`
	Gate     weave.Gate          `json:"gate"`
	Comments []weave.WikiComment `json:"comments"`
	Note     string              `json:"note"`
}

// gateWaitResult 是一次「查一遍状态」的结果，供 wait 循环与测试共用。
type gateWaitResult struct {
	Decision *gateDecision
	// Waiting 为真表示仍是 pending，调用方该继续等。
	Waiting bool
}

// gateProbe 查一次闸门状态：还 pending 就返回 Waiting，已决就组装成一条决定。
// 时间自然会到期的闸门也在这里转 expired，这样 wait 不依赖 Web 侧有没有人触发。
func gateProbe(st *weave.GateStore, id int64, now time.Time) (gateWaitResult, error) {
	g, err := st.Show(id)
	if err != nil {
		return gateWaitResult{}, err
	}
	if g.Status == weave.GatePending && weave.GateExpiredAt(g.CreatedAt, g.TTLSeconds, now) {
		if _, derr := st.Expire(now); derr != nil {
			return gateWaitResult{}, derr
		}
		if g, err = st.Show(id); err != nil {
			return gateWaitResult{}, err
		}
	}
	if g.Status == weave.GatePending {
		return gateWaitResult{Waiting: true}, nil
	}
	// 正文与批注分两个字段交出：agent 读 JSON 时一眼能分清「决定」与「逐段反馈」。
	comments := g.Comments
	if comments == nil {
		comments = []weave.WikiComment{}
	}
	g.Comments = nil
	return gateWaitResult{Decision: &gateDecision{Decision: g.Status, Gate: g,
		Comments: comments, Note: g.Note}}, nil
}

// gateWaitExit 是决定到退出码的映射：只有 approved 是 0。
func gateWaitExit(d *gateDecision) int {
	if d.Decision == weave.GateApproved {
		return gateExitApproved
	}
	return gateExitNotOK
}

// gateWaitPollOnce 是一次轮询：已决就返回结果，未决返回 Waiting。
// 轮询与 sleep 分开，测试才能在不睡几十秒的前提下验完全部分支。
func gateWaitPollOnce(st *weave.GateStore, id int64, now func() time.Time) (gateWaitResult, error) {
	return gateProbe(st, id, now())
}

// gateWaitLoop 是 wait 的完整循环：每 interval 查一次，直到离开 pending 或 timeout。
// timeout 为 0 表示不限时；超时按闸门自身失败（退出码 2）处理。
func gateWaitLoop(st *weave.GateStore, id int64, now func() time.Time, interval, timeout time.Duration,
	sleep func(time.Duration)) (*gateDecision, error) {
	start := now()
	for {
		res, err := gateWaitPollOnce(st, id, now)
		if err != nil {
			return nil, err
		}
		if !res.Waiting {
			return res.Decision, nil
		}
		if timeout > 0 && now().Sub(start) >= timeout {
			return nil, fmt.Errorf("等 %d 超过 %s，人还没决定", id, timeout)
		}
		sleep(interval)
	}
}

// writeGateResult 原子写结果文件：先落临时文件再 rename，
// 并且要求目标文件不存在——调用方拿到的必须是这一次的结论，不能是上一轮留下的旧文件。
func writeGateResult(path string, d *gateDecision) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("--result-file 不能为空")
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s 已经存在，请换一个路径", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(path)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("%s 的父目录不存在", path)
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".gate-result-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		tmp.Close()
		if !keep {
			os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	keep = true
	return nil
}

// gateWaitCmd 是默认阻塞的闸门：等到人的决定再返回，退出码说明人怎么决定的。
func gateWaitCmd(args []string) error {
	fs := newFlags("gate wait")
	asJSON := fs.Bool("json", false, "输出 JSON")
	timeoutStr := fs.String("timeout", "10m", "最长等多久，0 表示不限时")
	resultFile := fs.String("result-file", "", "把结果 JSON 原子写到这个路径")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return exitWith(gateExitFailed, err)
	}
	if fs.NArg() < 1 {
		return exitWith(gateExitFailed, fmt.Errorf("用法: weave gate wait <id> [--json] [--timeout 10m] [--result-file <path>]"))
	}
	id, err := parseGateID(fs.Arg(0))
	if err != nil {
		return exitWith(gateExitFailed, err)
	}
	timeout := time.Duration(0)
	if strings.TrimSpace(*timeoutStr) != "" && *timeoutStr != "0" {
		d, err := time.ParseDuration(*timeoutStr)
		if err != nil || d <= 0 {
			return exitWith(gateExitFailed, fmt.Errorf("--timeout 应形如 10m，收到 %q", *timeoutStr))
		}
		timeout = d
	}
	st, closer, err := openGates(dataFlag(*data), *dbPath)
	if err != nil {
		return exitWith(gateExitFailed, err)
	}
	defer closer()
	d, err := gateWaitLoop(st, id, time.Now, gateWaitPoll, timeout, time.Sleep)
	if err != nil {
		return exitWith(gateExitFailed, err)
	}
	if *resultFile != "" {
		if err := writeGateResult(*resultFile, d); err != nil {
			return exitWith(gateExitFailed, err)
		}
	}
	if *asJSON {
		if err := encodeJSON(d); err != nil {
			return exitWith(gateExitFailed, err)
		}
	} else {
		printGateDecision(os.Stdout, d)
	}
	if code := gateWaitExit(d); code != gateExitApproved {
		return &exitCodeError{Code: code}
	}
	return nil
}

// printGateDecision 是人读形态：通过只报一句，没通过就把每条批注与附言摊开。
func printGateDecision(w io.Writer, d *gateDecision) {
	g := d.Gate
	switch d.Decision {
	case weave.GateApproved:
		fmt.Fprintf(w, "通过。#%d %s（hash %s）", g.ID, g.Title, g.ShortHash())
		if d.Note != "" {
			fmt.Fprintf(w, "\n附言: %s", d.Note)
		}
		fmt.Fprintln(w)
	case weave.GateAnnotated:
		fmt.Fprintf(w, "留有批注。#%d %s\n", g.ID, g.Title)
		printGateComments(w, d.Comments)
		if d.Note != "" {
			fmt.Fprintf(w, "附言: %s\n", d.Note)
		}
	case weave.GateDismissed:
		fmt.Fprintf(w, "驳回。#%d %s\n", g.ID, g.Title)
		if d.Note != "" {
			fmt.Fprintf(w, "附言: %s\n", d.Note)
		}
		printGateComments(w, d.Comments)
	case weave.GateExpired:
		fmt.Fprintf(w, "过期。#%d %s 在时限内没有人决定\n", g.ID, g.Title)
	default:
		fmt.Fprintf(w, "%s。#%d %s\n", d.Decision, g.ID, g.Title)
	}
}

// gateDecide 让人在命令行上做决定，与 Web 上的三个按钮等价。
func gateDecide(args []string) error {
	fs := newFlags("gate decide")
	approve := fs.Bool("approve", false, "通过")
	annotate := fs.Bool("annotate", false, "留有批注")
	dismiss := fs.Bool("dismiss", false, "驳回")
	note := fs.String("note", "", "决定附言")
	by := fs.String("by", "", "决定人，缺省 $WEAVE_AUTHOR 或 human")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave gate decide <id> --approve|--annotate|--dismiss [--note \"…\"]")
	}
	status := ""
	for _, one := range []struct {
		on bool
		st string
	}{{*approve, weave.GateApproved}, {*annotate, weave.GateAnnotated}, {*dismiss, weave.GateDismissed}} {
		if !one.on {
			continue
		}
		if status != "" {
			return errors.New("--approve / --annotate / --dismiss 只能选一个")
		}
		status = one.st
	}
	if status == "" {
		return errors.New("必须给 --approve、--annotate 或 --dismiss")
	}
	id, err := parseGateID(fs.Arg(0))
	if err != nil {
		return err
	}
	st, closer, err := openGates(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	who := strings.TrimSpace(*by)
	if who == "" {
		who = "human"
		if v := strings.TrimSpace(os.Getenv("WEAVE_AUTHOR")); v != "" {
			who = v
		}
	}
	g, err := st.Decide(id, status, who, *note)
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(g)
	}
	fmt.Printf("#%d  %s  by %s\n", g.ID, g.Status, g.DecidedBy)
	if g.Note != "" {
		fmt.Printf("附言: %s\n", g.Note)
	}
	return nil
}

// gateComment 从命令行给一段正文留批注，锚点语义与 wiki 页面一致。
func gateComment(args []string) error {
	fs := newFlags("gate comment")
	anchor := fs.String("anchor", "", "段落锚点 hash")
	quote := fs.String("quote", "", "段落开头若干字，按前缀匹配")
	body := fs.String("body", "", "批注正文")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf(`用法: weave gate comment <id> --anchor <a> --quote "…" --body "…"`)
	}
	if strings.TrimSpace(*body) == "" {
		return errors.New("必须给 --body")
	}
	id, err := parseGateID(fs.Arg(0))
	if err != nil {
		return err
	}
	st, closer, err := openGates(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	g, err := st.Get(id)
	if err != nil {
		return err
	}
	if g.Decided() {
		return fmt.Errorf("%d 已是 %s，不能再加批注；要补意见让 agent 重新 open 一条", id, g.Status)
	}
	blocks := weave.WikiBlocks(weave.WikiSource(g.Body, g.Title))
	target, err := gateAnchorOf(blocks, *anchor, *quote)
	if err != nil {
		return err
	}
	c, err := st.AddComment(id, target, *body, 0)
	if err != nil {
		return err
	}
	fmt.Printf("added #%d  gate:%d  anchor:%s\n引用：「%s」\n", c.ID, id, c.Anchor, firstRunes(c.Quote, 40))
	return nil
}

// gateAnchorOf 定批注落点：给了 --anchor 就要求它在正文里，否则按 --quote 前缀匹配。
func gateAnchorOf(blocks []weave.WikiBlock, anchor, quote string) (weave.WikiBlock, error) {
	if anchor != "" {
		for _, b := range blocks {
			if b.Anchor == anchor {
				return b, nil
			}
		}
		return weave.WikiBlock{}, fmt.Errorf("正文里没有锚点 %s，用 weave gate show 看全部锚点", anchor)
	}
	if quote == "" {
		return weave.WikiBlock{}, errors.New("必须给 --anchor 或 --quote")
	}
	hits := weave.MatchQuote(blocks, quote)
	switch len(hits) {
	case 0:
		return weave.WikiBlock{}, fmt.Errorf("没有段落以 %q 开头", quote)
	case 1:
		return hits[0], nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "找到 %d 个段落以 %q 开头，改用 --anchor：\n", len(hits), quote)
	for _, h := range hits {
		fmt.Fprintf(&b, "  --anchor %s  「%s」\n", h.Anchor, firstRunes(h.Quote, 40))
	}
	return weave.WikiBlock{}, errors.New(strings.TrimRight(b.String(), "\n"))
}

// parseGateID 把位置参数解成闸门 id。
func parseGateID(v string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(v, "#")), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("闸门 id 必须是正整数：%q", v)
	}
	return id, nil
}

// orDashCLI 给空值一个占位符。
func orDashCLI(v string) string {
	if strings.TrimSpace(v) == "" {
		return "—"
	}
	return v
}
