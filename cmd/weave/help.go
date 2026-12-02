package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wuxiaobai24/weave"
)

// cmdUsage 是一个子命令的用法行与一句话说明，既给顶层 usage 用，也给 `--help` 用。
type cmdUsage struct{ group, name, use, desc string }

var cmdUsages = []cmdUsage{
	{name: "index", use: "weave index [--force] [--harness h[,...]] [--machine m[,...]]", desc: "扫描本机与归档目录的会话文件，增量解析入库"},
	{name: "stats", use: "weave stats", desc: "各 harness 的会话数、事件数、字符数与时间跨度"},
	{name: "sessions", use: "weave sessions [--machine m] [--harness h] [--since 7d] [--limit 30] [--offset 0] [--json] [--data dir]", desc: "按机器、harness 和开始时间浏览会话，支持分页"},
	{name: "search", use: `weave search "<query>" [--in all|sessions|wiki|artifacts] [--limit 20] [--machine m] [--harness h] [--kind k] [--json]`, desc: "全文检索，覆盖会话 / wiki / 产物，会话命中带 <id>:<seq> 与原始文件行号"},
	{name: "show", use: "weave show <id>:<seq> [--radius 3]", desc: "按 <id>:<seq> 展开一条命中的上下文"},
	{name: "resume", use: "weave resume <id> [--exec]", desc: "打印在原 CLI 里续上这条会话的命令；--exec 直接执行"},
	{name: "export", use: "weave export (--out <path.tar.gz> | --list) [--with-artifacts] [--with-raw] [--json] [--data dir]", desc: "备份 SQLite、Wiki 与可选的产物和原始会话文件"},
	{name: "restore", use: "weave restore <path.tar.gz> (--data <new-dir> | --check) [--json]", desc: "校验备份，或将其恢复到一个新数据目录"},
	{name: "serve", use: "weave serve [--addr 127.0.0.1:18080] [--token t] [--no-auth] [--data dir]", desc: "起 HTTP API 与 Web UI，兼收 edge 上传"},
	{name: "local", use: "weave local [--addr 127.0.0.1:0] [--data dir] [--no-open] [--bind-loopback-only]", desc: "单机即用：只监听 loopback、不鉴权，打印 URL 并开浏览器，前台阻塞到 Ctrl-C"},
	{name: "edge", use: "weave edge --hub ws://127.0.0.1:18080 --token t [--machine m1] [--home dir] [--verbose] [--once] [--interval 2s] [--source fs [--resync] [--project p] | --source cmd --harness h --list-cmd c --fetch-cmd c]", desc: "把本机会话增量推给 hub：source=fs 扫文件系统，source=cmd 定期执行命令拿 JSON"},
	{name: "ingest", use: "weave ingest <file.json> [--hub http://127.0.0.1:18080] [--token t]", desc: "把一份会话 JSON 推给 hub，不依赖 edge 与本机 harness 目录"},

	{group: "产物", name: "artifact put", use: "weave artifact put <file> [--title T] [--session <id>|last|none] [--hub url] [--token t] [--json]", desc: "上传到 hub（没配 hub 地址时进本机库），打印可访问的 URL"},
	{group: "产物", name: "artifact sign", use: "weave artifact sign <id> [--ttl 7d] [--hub-base url] [--json]", desc: "给一条产物签一个到期自动作废的链接，不登录也能看；须在 hub 机器上用同一份数据目录执行"},
	{group: "产物", name: "artifact ls", use: "weave artifact ls [--session <id>] [--limit 50] [--hub url] [--json]", desc: "列出已上传的产物"},
	{group: "产物", name: "artifact show", use: "weave artifact show <id> [--hub url] [--json]", desc: "看一条产物的字段与位置"},
	{group: "产物", name: "artifact rm", use: "weave artifact rm <id> [--hub url]", desc: "删掉一条产物的记录"},

	{group: "wiki", name: "wiki read", use: "weave wiki read <path> [--section <h2>] [--json] [--with-comments]", desc: "读一个页面，可只取某个二级标题下的小节，--with-comments 附上未解决批注"},
	{group: "wiki", name: "wiki write", use: "weave wiki write <path> --file -|<f> [--base-hash h] [--sources 44:120-160,...] [--force-publish] [--agent]", desc: "整页写入，带 --sources 与 --base-hash 冲突检测"},
	{group: "wiki", name: "wiki patch", use: `weave wiki patch <path> --replace "旧" --with "新" [--base-hash h] [--agent]`, desc: "按字面替换局部内容"},
	{group: "wiki", name: "wiki rename", use: "weave wiki rename <old-path> <new-path> [--no-redirect] [--json]", desc: "改名或移动页面，改写全库指向它的双向链接，旧路径默认留跳转页"},
	{group: "wiki", name: "wiki links", use: "weave wiki links <path>", desc: "列出页面的出链、反链与断链"},
	{group: "wiki", name: "wiki ls", use: "weave wiki ls [--prefix topics/] [--json]", desc: "列出全部页面"},
	{group: "wiki", name: "wiki rebuild", use: "weave wiki rebuild", desc: "从 wiki 目录重建索引表"},
	{group: "wiki", name: "wiki lint", use: "weave wiki lint [--fix]", desc: "列出无来源页 / 证据漂移页 / 断链页 / 孤儿页，--fix 把无来源与漂移的 published 降为 draft"},
	{group: "wiki", name: "wiki confirm", use: "weave wiki confirm <path>", desc: "记下「人已核对过这一页的结论」；引用的内容漂了会拒绝确认"},
	{group: "wiki", name: "wiki delete", use: "weave wiki delete <path> [--yes] [--json] [--hub url]", desc: "删掉一页；不改 --yes 只报告将要删的内容"},
	{group: "wiki", name: "wiki publish", use: "weave wiki publish <path> | --all [--prefix topics/]", desc: "把 draft 改回 published，只改状态不动正文；--all 批量并逐条打印"},
	{group: "wiki", name: "wiki comments", use: "weave wiki comments <path> [--json] [--all]", desc: "列出某页的段落批注，默认只看未解决"},
	{group: "wiki", name: "wiki comment add", use: `weave wiki comment add <path> --quote "段落开头" --body "…"`, desc: "给一个段落留批注，--quote 前缀有歧义时改用 --anchor"},
	{group: "wiki", name: "wiki comment reply", use: `weave wiki comment reply <id> --body "…"`, desc: "回复一条批注"},
	{group: "wiki", name: "wiki comment resolve", use: "weave wiki comment resolve <id>", desc: "把一条批注标为已解决"},

	{group: "评审", name: "review open", use: "weave review open --repo /abs/path --range HEAD~1..HEAD | HEAD..WORKTREE [--json]", desc: "对某个 diff 范围开一条评审线"},
	{group: "评审", name: "review show", use: "weave review show <id> [--json] [--out]", desc: "看一条评审的 diff 与全部批注"},
	{group: "评审", name: "review ls", use: "weave review ls [--status draft|submitted|addressed] [--json]", desc: "按状态列出评审"},
	{group: "评审", name: "review comment add", use: "weave review comment add <id> --path p --line n --side new --disposition blocking --body \"…\"", desc: "在 diff 的某一行挂一条批注"},
	{group: "评审", name: "review submit", use: "weave review submit <id> --verdict request_changes --summary \"…\"", desc: "提交结论：approve|request_changes|comment"},
	{group: "评审", name: "review reply", use: "weave review reply <id> --comment cid --status resolved --note \"已改\"", desc: "回复某条批注并标记 resolved"},
	{group: "评审", name: "review done", use: "weave review done <id>", desc: "收尾一条评审"},

	{group: "闸门", name: "gate open", use: "weave gate open <file>|--file - [--title T] [--kind plan|doc] [--ttl 30m] [--session <id>] [--json]", desc: "提交一份等人决定的计划或文档，建一条 pending 闸门"},
	{group: "闸门", name: "gate ls", use: "weave gate ls [--status pending|approved|annotated|dismissed|expired] [--limit 20] [--json]", desc: "按时间倒序列出闸门"},
	{group: "闸门", name: "gate show", use: "weave gate show <id> [--json]", desc: "看一条闸门的正文、决定与全部批注"},
	{group: "闸门", name: "gate wait", use: "weave gate wait <id> [--json] [--timeout 10m] [--result-file <path>]", desc: "阻塞等人决定；退出码 0=通过 1=没批准 2=闸门自身失败（含超时）"},
	{group: "闸门", name: "gate decide", use: `weave gate decide <id> --approve|--annotate|--dismiss [--note "…"]`, desc: "在命令行上做决定，与 Web 上的三个按钮等价"},
	{group: "闸门", name: "gate comment", use: `weave gate comment <id> --anchor <a> --quote "…" --body "…"`, desc: "给被审正文的一个段落留批注"},

	{group: "消息", name: "send", use: `weave send "<body>" [--action] [--page <path>] [--session <id>] [--no-webhook] [--json] [--data dir]`, desc: "从 agent 侧给人发一条消息，--action 表示需要人拍板；设 `WEAVE_WEBHOOK` 时同时 POST 一份 JSON"},
	{group: "消息", name: "msg ls", use: "weave msg ls [--kind note|action] [--unread] [--limit 50] [--json] [--data dir]", desc: "列出收到的消息"},
	{group: "消息", name: "msg read", use: "weave msg read <id> [--data dir]", desc: "把某条消息标记为已读"},
	{group: "消息", name: "msg reply", use: `weave msg reply <id> --body "…" [--json] [--data dir]`, desc: "回复一条消息，同时标记已读"},

	{group: "skill", name: "skill install", use: "weave skill install [--all] [--dir <path>] [--dry-run]", desc: "把内置的 SKILL.md 装到各 harness 的技能目录"},
}

// groupTitles 是 usage 里各分组的标题。
var groupTitles = map[string]string{"": "会话索引", "产物": "产物", "wiki": "wiki", "评审": "评审", "闸门": "闸门", "消息": "消息", "skill": "skill"}

// groupCmds 是各组在命令行里的前缀，用于拼「选项用 X <子命令> --help 查」。
var groupCmds = map[string]string{"": "weave", "产物": "weave artifact", "wiki": "weave wiki", "评审": "weave review", "闸门": "weave gate", "消息": "weave msg", "skill": "weave skill"}

// lookupUsage 按子命令名查用法行；找不到时返回空。
func lookupUsage(name string) (cmdUsage, bool) {
	for _, c := range cmdUsages {
		if c.name == name {
			return c, true
		}
	}
	return cmdUsage{}, false
}

// newFlags 建一个带统一用法说明的 FlagSet，-h/--help 打印该子命令的用法与说明后退出 0。
func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	fs.Usage = func() { printUsageLine(os.Stdout, name) }
	return fs
}

// printUsageLine 打印单个子命令的用法与说明。
func printUsageLine(w io.Writer, name string) {
	if c, ok := lookupUsage(name); ok {
		fmt.Fprintf(w, "用法:\n  %s\n      %s\n", c.use, c.desc)
		return
	}
	fmt.Fprintf(w, "用法: weave %s ...\n", name)
}

// printGroupUsages 打印一个分组的全部子命令，末行提示叶子命令的 --help。
func printGroupUsages(w io.Writer, group string) {
	if t := groupTitles[group]; t != "" {
		fmt.Fprintf(w, "%s:\n", t)
	}
	for _, c := range cmdUsages {
		if c.group == group {
			fmt.Fprintf(w, "  %s\n      %s\n", c.use, c.desc)
		}
	}
	fmt.Fprintf(w, "\n选项用 %s <子命令> --help 查。\n", groupCmds[group])
}

// groupOf 由子命令名推出它所属分组；`review --help` 里的 review 也能查到「评审」。
func groupOf(name string) (string, bool) {
	if c, ok := lookupUsage(name); ok {
		return c.group, true
	}
	for _, c := range cmdUsages {
		if strings.HasPrefix(c.name, name+" ") {
			return c.group, true
		}
	}
	return "", false
}

// hasHelp 判断参数里是否出现 -h/--help。
func hasHelp(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

// subcommandHelp 处理分组入口上的 -h/--help：叶子命令交给它自己的 FlagSet，
// 分组则列出该组全部子命令。返回 true 表示已经处理完，调用方直接返回。
func subcommandHelp(group string, args []string) bool {
	if !hasHelp(args) {
		return false
	}
	name := group
	for _, a := range args {
		if a == "-h" || a == "--help" {
			continue
		}
		name = strings.TrimSpace(name + " " + a)
	}
	if _, leaf := lookupUsage(name); leaf {
		fs := newFlags(name)
		fs.SetOutput(os.Stdout)
		_ = fs.Parse([]string{"--help"})
		return true
	}
	g, ok := groupOf(name)
	if !ok {
		return false
	}
	fmt.Fprint(os.Stdout, "weave — 多机多 harness 的 agent 会话索引\n\n")
	printGroupUsages(os.Stdout, g)
	printDataNote(os.Stdout)
	return true
}

// printDataNote 打印数据目录与库文件来源，附在各命令的 --help 之后。
func printDataNote(w io.Writer) {
	fmt.Fprintf(w, "\n数据目录优先级: --data > $WEAVE_DATA > $HOME/.weave\n库文件: %s\n", weave.DbPath(""))
}
