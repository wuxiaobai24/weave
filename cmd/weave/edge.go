package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/wuxiaobai24/weave"
)

// cmdEdge 启动采集端：扫描本机 5 种 harness，把增量推给 hub。
func cmdEdge(args []string) error {
	fs := newFlags("edge")
	hub := fs.String("hub", "ws://127.0.0.1:18080", "hub 的 WS 地址")
	token := fs.String("token", "", "bearer token，缺省读 WEAVE_TOKEN")
	machine := fs.String("machine", "", "机器名，缺省用 hostname")
	home := fs.String("home", "", "覆盖 $HOME，测试用")
	verbose := fs.Bool("verbose", false, "输出 debug 日志（同 -v）")
	shortV := fs.Bool("v", false, "输出 debug 日志（同 --verbose）")
	once := fs.Bool("once", false, "只跑一轮就退出，配合 cron/systemd 定时唤起")
	resync := fs.Bool("resync", false, "fs 源：忽略已保存的位点，重传会话文件")
	source := fs.String("source", "fs", "数据源：fs 扫文件系统，cmd 定期执行命令")
	listCmd := fs.String("list-cmd", "", "cmd 源：返回会话列表 JSON 的命令")
	fetchCmd := fs.String("fetch-cmd", "", "cmd 源：返回某会话消息 JSON 的命令，支持 {sid} {offset} {limit}")
	harness := fs.String("harness", "", "cmd 源：写进 session 的 harness 字段")
	interval := fs.Duration("interval", 0, "常驻时的轮询间隔，缺省 fs 源 2s、cmd 源 60s")
	// flag 包不支持重复标志，--project 走自定义收集器。
	var projectValues []string
	fs.Func("project", "只上传 cwd 落在该目录下的会话，可重复；首次给过后存进状态文件", func(v string) error {
		projectValues = append(projectValues, v)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *interval < 0 {
		return fmt.Errorf("--interval 不能为负数，收到 %q", interval.String())
	}
	tok := *token
	if tok == "" {
		tok = os.Getenv("WEAVE_TOKEN")
	}
	level := slog.LevelInfo
	if *verbose || *shortV {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	src := strings.TrimSpace(*source)
	switch src {
	case "fs":
		e := &weave.Edge{Hub: *hub, Token: tok, Machine: *machine, Home: *home, Log: log, Resync: *resync}
		if e.Machine == "" {
			e.Machine = hostnameOr("unknown")
		}
		if e.Home == "" {
			e.Home = homeDir()
		}
		// --project 只在首次给一次就够了：init 之后写进状态文件，之后从那里读回。
		if len(projectValues) > 0 {
			if err := e.Init(); err != nil {
				return err
			}
			e.SetProjects(projectValues)
		}
		// 0 表示没给 --interval，由各源在 init 里按自己的缺省值补。
		e.Interval = *interval
		log.Info("edge 启动", "source", src, "hub", strings.TrimSpace(*hub), "machine", e.Machine, "home", e.Home)
		if *once {
			_, err := e.RunOnce(ctx)
			return err
		}
		return runEdgeLoop(ctx, log, func() error { return e.Run(ctx) })
	case "cmd":
		if *resync {
			return fmt.Errorf("--resync 适用于 --source fs")
		}
		if len(projectValues) > 0 {
			return fmt.Errorf("--project 只对 --source fs 生效：cmd 源的会话由命令自己给出，edge 无法独立判定 cwd")
		}
		c := &weave.EdgeCmd{
			Hub: *hub, Token: tok, Machine: *machine, Home: *home,
			Harness: strings.TrimSpace(*harness), ListCmd: *listCmd, FetchCmd: *fetchCmd,
			Log: log, Out: os.Stderr, Interval: *interval,
		}
		if c.Machine == "" {
			c.Machine = hostnameOr("unknown")
		}
		if c.Home == "" {
			c.Home = homeDir()
		}
		runInterval := c.Interval
		if runInterval <= 0 {
			runInterval = weave.CmdScanInterval
		}
		log.Info("edge 启动", "source", src, "hub", strings.TrimSpace(*hub),
			"machine", c.Machine, "harness", c.Harness, "home", c.Home,
			"interval", runInterval.String(), "once", *once)
		if *once {
			_, err := c.RunOnce(ctx)
			return err
		}
		return runEdgeLoop(ctx, log, func() error { return c.Run(ctx) })
	default:
		return fmt.Errorf("--source 只能是 fs 或 cmd，收到 %q", src)
	}
}

// runEdgeLoop 跑常驻循环，收到 SIGTERM/SIGINT 时打一行说明后正常返回 0。
// systemd stop 与 Ctrl-C 不该看起来像崩溃。
func runEdgeLoop(ctx context.Context, log *slog.Logger, run func() error) error {
	err := run()
	if ctx.Err() != nil {
		log.Info("收到信号，退出")
		return nil
	}
	return err
}

func hostnameOr(def string) string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return def
	}
	return h
}
