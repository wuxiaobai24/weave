package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wuxiaobai24/weave"
)

// defaultHubBase 是 put 打印 URL 时的缺省前缀。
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

// hubBase 是打印 URL 用的前缀：--hub > $WEAVE_URL > $WEAVE_BASE_URL > 缺省。
func hubBase(flagValue string) string {
	for _, v := range []string{flagValue, os.Getenv("WEAVE_URL"), os.Getenv("WEAVE_BASE_URL")} {
		if v = strings.TrimSpace(v); v != "" {
			return normalizeHubBase(v)
		}
	}
	return defaultHubBase
}

// artifactPut 把一个文件交给 hub（没配 hub 地址时交给本机库），并打印可访问的 URL。
//
// 有 hub 地址就走 HTTP：产物必须落在 hub 上，打印出来的链接才在别的机器上也打得开。
// 没有 hub 地址就保持原来的单机行为，本机库与链接前缀在同一台机器上自洽。
func artifactPut(args []string) error {
	fs := newFlags("artifact put")
	title := fs.String("title", "", "展示名，缺省用原文件名")
	session := fs.String("session", "last", "关联会话：<id> | last（自动推断）| none（不关联）")
	hub := fs.String("hub", "", "hub 地址，给了就走 HTTP 上传，缺省读 $WEAVE_URL / $WEAVE_BASE_URL")
	token := fs.String("token", "", "bearer token，缺省读 $WEAVE_TOKEN 或数据目录下的 token 文件")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave artifact put <file> [--title T] [--session <id>|last|none] [--hub url] [--json]")
	}
	src := fs.Arg(0)
	if c := newHubClient(*hub, *token, *data); c != nil {
		return artifactPutRemote(c, src, *title, *session, *asJSON)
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
	a, err := st.Put(ctx, src, *title, sid)
	if err != nil {
		return err
	}
	url := hubBase(*hub) + "/a/" + strconv.FormatInt(a.ID, 10)
	return printArtifactPut(a, url, *asJSON)
}

// artifactPutRemote 是 put 的 HTTP 分支。
//
// --session last 在这里只能靠 $WEAVE_SESSION_ID：hub 不知道该机器最近是哪个会话，
// 而那需要 edge 持续上报「当前会话」才算得出来。推断不出来就不关联，并明确告警，
// 让人知道该显式给 --session <id>，免得以为产物挂上了会话。
func artifactPutRemote(c *hubClient, src, title, session string, asJSON bool) error {
	sid, err := remoteSessionRef(session)
	if err != nil {
		return err
	}
	if sid == 0 && strings.TrimSpace(session) == "last" {
		fmt.Fprintln(os.Stderr, "weave: --session last 在远程模式下推不出会话（hub 不知道本机最近的会话），"+
			"这次不关联会话；要关联请显式给 --session <id>，或设 $WEAVE_SESSION_ID")
	}
	a, _, err := c.putArtifact(src, title, filepath.Base(src), sid)
	if err != nil {
		return err
	}
	return printArtifactPut(a, c.artifactURL(a.ID), asJSON)
}

// remoteSessionRef 解析远程模式下的 --session：none 不关联，正整数直接用，
// last 只看 $WEAVE_SESSION_ID；其余写法都需要查库，远程模式做不到。
func remoteSessionRef(ref string) (int64, error) {
	ref = strings.TrimSpace(ref)
	switch ref {
	case "none":
		return 0, nil
	case "", "auto":
		// 这两个在老语义里也是「能推断就推断」，远程模式下退化成同一个行为。
		ref = "last"
	case "last":
		v := strings.TrimSpace(os.Getenv("WEAVE_SESSION_ID"))
		if v == "" {
			return 0, nil
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			return 0, fmt.Errorf("$WEAVE_SESSION_ID 不是正整数: %q", v)
		}
		return id, nil
	}
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("远程模式下 --session 只接受正整数、last 或 none，收到 %q；"+
			"sid / 文件路径这类写法要查库，只在本机库模式下可用", ref)
	}
	return id, nil
}

// artifactRow 是 put 的打印结果：产物字段 + 可访问的 URL。
type artifactRow struct {
	weave.Artifact
	URL string `json:"url"`
}

// printArtifactPut 按 --json 或纯文本输出一条上传结果。
func printArtifactPut(a weave.Artifact, url string, asJSON bool) error {
	if asJSON {
		return encodeJSON(artifactRow{a, url})
	}
	fmt.Println(url)
	return nil
}

// artifactLs 列出产物，可按会话过滤。
func artifactLs(args []string) error {
	fs := newFlags("artifact ls")
	session := fs.Int64("session", 0, "只列某个会话的产物")
	limit := fs.Int("limit", 50, "最多列多少条")
	asJSON := fs.Bool("json", false, "输出 JSON")
	hub := fs.String("hub", "", "hub 地址，给了就查 hub，缺省读 $WEAVE_URL / $WEAVE_BASE_URL")
	token := fs.String("token", "", "bearer token，缺省读 $WEAVE_TOKEN 或数据目录下的 token 文件")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	ctx := context.Background()
	var (
		list       []weave.Artifact
		sourceline string
	)
	if c := newHubClient(*hub, *token, *data); c != nil {
		var err error
		if list, err = c.listArtifacts(*session, *limit); err != nil {
			return err
		}
		sourceline = "hub: " + c.base
	} else {
		st, dbUsed, closer, err := openArtifacts(*data, *dbPath)
		if err != nil {
			return err
		}
		defer closer()
		if list, err = st.List(ctx, *session, *limit); err != nil {
			return err
		}
		sourceline = "库文件: " + dbUsed
	}
	if *asJSON {
		return encodeJSON(list)
	}
	fmt.Println(sourceline)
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

// artifactShow 打印一条产物的全部字段。
func artifactShow(args []string) error {
	fs := newFlags("artifact show")
	asJSON := fs.Bool("json", false, "输出 JSON")
	hub := fs.String("hub", "", "hub 地址，给了就问 hub，缺省读 $WEAVE_URL / $WEAVE_BASE_URL")
	token := fs.String("token", "", "bearer token，缺省读 $WEAVE_TOKEN 或数据目录下的 token 文件")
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
	var (
		a    weave.Artifact
		path string
	)
	if c := newHubClient(*hub, *token, *data); c != nil {
		if a, err = c.getArtifact(id); err != nil {
			return err
		}
		// 远程模式下产物在 hub 的磁盘上，本机看不到路径；给出可下载的地址。
		path = c.url("/v1/artifacts/" + strconv.FormatInt(id, 10) + "/content")
	} else {
		st, _, closer, err := openArtifacts(*data, *dbPath)
		if err != nil {
			return err
		}
		defer closer()
		if a, err = st.ByID(context.Background(), id); err != nil {
			return err
		}
		path = st.FilePath(a)
	}
	if *asJSON {
		return encodeJSON(struct {
			weave.Artifact
			Path string `json:"path"`
		}{a, path})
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
	fmt.Printf("path:     %s\n", path)
	return nil
}

// artifactRm 删掉一条产物的记录。
// 本地模式把磁盘文件一起删；远程模式只删 hub 上的记录，文件留着（hub 侧同理，见 handleArtifactDelete）。
func artifactRm(args []string) error {
	fs := newFlags("artifact rm")
	hub := fs.String("hub", "", "hub 地址，给了就删 hub 上的，缺省读 $WEAVE_URL / $WEAVE_BASE_URL")
	token := fs.String("token", "", "bearer token，缺省读 $WEAVE_TOKEN 或数据目录下的 token 文件")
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
	if c := newHubClient(*hub, *token, *data); c != nil {
		if err := c.deleteArtifact(id); err != nil {
			return err
		}
		fmt.Printf("removed %d\n", id)
		return nil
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
