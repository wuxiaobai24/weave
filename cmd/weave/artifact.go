package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/wuxiaobai24/weave"
)

// defaultHubBase 是 put 打印 URL 时的缺省前缀，与 serve 的默认监听地址一致。
const defaultHubBase = "http://127.0.0.1:18080"

// cmdArtifact 是 `weave artifact <put|sign|ls|show|rm>` 的入口。
func cmdArtifact(args []string) error {
	if subcommandHelp("artifact", args) {
		return nil
	}
	if len(args) == 0 {
		return fmt.Errorf("用法: weave artifact <put|sign|ls|show|rm> ...")
	}
	switch args[0] {
	case "put":
		return artifactPut(args[1:])
	case "sign":
		return artifactSign(args[1:])
	case "ls":
		return artifactLs(args[1:])
	case "show":
		return artifactShow(args[1:])
	case "rm":
		return artifactRm(args[1:])
	}
	return fmt.Errorf("未知的 artifact 子命令: %s", args[0])
}

// openArtifacts 打开库并构造 ArtifactStore，同时返回实际用的库路径。
func openArtifacts(data, dbPath string) (*weave.ArtifactStore, string, func(), error) {
	dir := dataFlag(data)
	if dbPath == "" {
		dbPath = weave.DbPath(dir)
	}
	db, err := weave.Open(dbPath)
	if err != nil {
		return nil, "", nil, err
	}
	sender := os.Getenv("WEAVE_SENDER")
	if sender == "" {
		sender = "agent:" + weave.MachineID()
	}
	return &weave.ArtifactStore{DB: db, Data: dir, Author: sender}, dbPath, func() { db.Close() }, nil
}

// hubBase 是打印 URL 用的前缀：--hub-base > $WEAVE_BASE_URL > 缺省。
func hubBase(flagValue string) string {
	for _, v := range []string{flagValue, os.Getenv("WEAVE_BASE_URL")} {
		if v = strings.TrimSpace(v); v != "" {
			return strings.TrimSuffix(v, "/")
		}
	}
	return defaultHubBase
}

// cmdArtifactPut 把一个文件复制进产物库，并打印可访问的 URL。
func artifactPut(args []string) error {
	fs := newFlags("artifact put")
	title := fs.String("title", "", "展示名，缺省用原文件名")
	session := fs.String("session", "last", "关联会话：<id> | last（自动推断）| none（不关联）")
	hub := fs.String("hub-base", "", "打印 URL 用的前缀，缺省 $WEAVE_BASE_URL 或 "+defaultHubBase)
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave artifact put <file> [--title T] [--session <id>|last|none] [--json]")
	}
	st, _, closer, err := openArtifacts(*data, *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	ctx := context.Background()
	sid, err := weave.ArtifactSession(ctx, st.DB, *session, os.Getenv)
	if err != nil {
		return err
	}
	a, err := st.Put(ctx, fs.Arg(0), *title, sid)
	if err != nil {
		return err
	}
	url := hubBase(*hub) + "/a/" + strconv.FormatInt(a.ID, 10)
	if *asJSON {
		return encodeJSON(struct {
			weave.Artifact
			URL string `json:"url"`
		}{a, url})
	}
	fmt.Println(url)
	return nil
}

// cmdArtifactLs 列出产物，可按会话过滤。
func artifactLs(args []string) error {
	fs := newFlags("artifact ls")
	session := fs.Int64("session", 0, "只列某个会话的产物")
	limit := fs.Int("limit", 50, "最多列多少条")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	st, used, closer, err := openArtifacts(*data, *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	ctx := context.Background()
	list, err := st.List(ctx, *session, *limit)
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(list)
	}
	fmt.Printf("库文件: %s\n", used)
	if len(list) == 0 {
		fmt.Println("没有产物。")
		return nil
	}
	for _, a := range list {
		fmt.Printf("%-5d %-10s %-24s %-11s %s\n", a.ID, weave.ArtifactSize(a.Size),
			a.Mime, sessionCell(a.SID), a.Display())
	}
	return nil
}

// sessionCell 是列表里那条会话列的文字。
func sessionCell(sid int64) string {
	if sid <= 0 {
		return "-"
	}
	return "#" + strconv.FormatInt(sid, 10)
}

// cmdArtifactShow 打印一条产物的全部字段。
func artifactShow(args []string) error {
	fs := newFlags("artifact show")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave artifact show <id> [--json]")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("id 必须是正整数: %q", fs.Arg(0))
	}
	st, _, closer, err := openArtifacts(*data, *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	a, err := st.ByID(context.Background(), id)
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(struct {
			weave.Artifact
			Path string `json:"path"`
		}{a, st.FilePath(a)})
	}
	fmt.Printf("id:       %d\n", a.ID)
	fmt.Printf("name:     %s\n", a.Name)
	fmt.Printf("title:    %s\n", a.Display())
	fmt.Printf("mime:     %s\n", a.Mime)
	fmt.Printf("size:     %s (%d 字节)\n", weave.ArtifactSize(a.Size), a.Size)
	fmt.Printf("sha256:   %s\n", a.SHA256)
	fmt.Printf("session:  %s\n", sessionCell(a.SID))
	fmt.Printf("created:  %s\n", formatTS(a.CreatedAt))
	fmt.Printf("by:       %s\n", a.CreatedBy)
	fmt.Printf("path:     %s\n", st.FilePath(a))
	return nil
}

// cmdArtifactRm 删掉一条产物以及它在磁盘上的那份文件。
func artifactRm(args []string) error {
	fs := newFlags("artifact rm")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave artifact rm <id>")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("id 必须是正整数: %q", fs.Arg(0))
	}
	st, _, closer, err := openArtifacts(*data, *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	if err := st.Remove(context.Background(), id); err != nil {
		return err
	}
	fmt.Printf("removed %d\n", id)
	return nil
}
