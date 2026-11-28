package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/wxb24/weave"
)

// cmdEdge 启动采集端：扫描本机 5 种 harness，把增量推给 hub。
func cmdEdge(args []string) error {
	fs := flag.NewFlagSet("edge", flag.ExitOnError)
	hub := fs.String("hub", "ws://127.0.0.1:18080", "hub 的 WS 地址")
	token := fs.String("token", "", "bearer token，缺省读 WEAVE_TOKEN")
	machine := fs.String("machine", "", "机器名，缺省用 hostname")
	home := fs.String("home", "", "覆盖 $HOME，测试用")
	verbose := fs.Bool("verbose", false, "输出 debug 日志（同 -v）")
	shortV := fs.Bool("v", false, "输出 debug 日志（同 --verbose）")
	if err := fs.Parse(args); err != nil {
		return err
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

	e := &weave.Edge{Hub: *hub, Token: tok, Machine: *machine, Home: *home, Log: log}
	if e.Machine == "" {
		e.Machine = hostnameOr("unknown")
	}
	if e.Home == "" {
		e.Home = homeDir()
	}
	log.Info("edge 启动", "hub", strings.TrimSpace(*hub), "machine", e.Machine, "home", e.Home)
	return e.Run(ctx)
}

func hostnameOr(def string) string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return def
	}
	return h
}
