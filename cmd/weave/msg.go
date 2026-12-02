package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/wuxiaobai24/weave"
)

// openMessages 打开库并构造 MessageStore，同时返回实际用的库路径。
// data 已经过 dataFlag 归一（--data > WEAVE_DATA > $HOME/.weave）。
// sender 取 WEAVE_SENDER，缺省 agent:<machine>。
func openMessages(data, dbPath string) (*weave.MessageStore, string, func(), error) {
	if dbPath == "" {
		dbPath = weave.DbPath(data)
	}
	db, err := weave.Open(dbPath)
	if err != nil {
		return nil, "", nil, err
	}
	sender := os.Getenv("WEAVE_SENDER")
	if sender == "" {
		sender = "agent:" + weave.MachineID()
	}
	return &weave.MessageStore{DB: db, Author: sender}, dbPath, func() { db.Close() }, nil
}

// cmdSend 是 `weave send "<body>"`：agent 往人的收件箱投一条消息。
func cmdSend(args []string) error {
	fs := newFlags("send")
	action := fs.Bool("action", false, "标记为需要人动手（进「需要你」组）")
	page := fs.String("page", "", "关联 wiki 页面路径")
	session := fs.Int64("session", 0, "关联会话 id")
	asJSON := fs.Bool("json", false, "输出 JSON")
	noWebhook := fs.Bool("no-webhook", false, "不投递 WEAVE_WEBHOOK，只写库")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf(`用法: weave send "<body>" [--action] [--page <path>] [--session <id>] [--no-webhook] [--json]`)
	}
	kind := weave.KindNote
	if *action {
		kind = weave.KindAction
	}
	st, used, closer, err := openMessages(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	m, err := st.Send(weave.Message{
		Body: fs.Arg(0), Kind: kind, RefPage: *page, RefSession: *session,
	})
	if err != nil {
		return err
	}
	sendWebhook(*noWebhook, m)
	if *asJSON {
		return encodeJSON(m)
	}
	fmt.Printf("库文件: %s\n", used)
	fmt.Printf("sent %d  kind=%s  %s\n", m.ID, m.Kind, formatTS(m.CreatedAt))
	if m.RefPage != "" {
		fmt.Printf("page=%s\n", m.RefPage)
	}
	if m.RefSession != 0 {
		fmt.Printf("session=%d\n", m.RefSession)
	}
	return nil
}

// sendWebhook 在库写入成功之后投递一份 Webhook。目标取 WEAVE_WEBHOOK，未设置就什么都不做。
// 投递在 goroutine 里做，但发完才返回：send 是短命进程，不等就连包都出不去。
// 失败只写 stderr，不影响 send 的退出码。
func sendWebhook(skip bool, m weave.Message) {
	url := strings.TrimSpace(os.Getenv(webhookEnv))
	if skip || url == "" {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		postWebhook(url, payloadOf(m))
	}()
	<-done
}

// cmdMsg 是 `weave msg <ls|read>` 的入口。
func cmdMsg(args []string) error {
	if subcommandHelp("msg", args) {
		return nil
	}
	if len(args) == 0 {
		return fmt.Errorf("用法: weave msg <ls|read|reply> ...")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "ls", "list":
		return msgLs(rest)
	case "read":
		return msgRead(rest)
	case "reply":
		return msgReply(rest)
	}
	return fmt.Errorf("未知的 msg 子命令 %q", sub)
}

func msgLs(args []string) error {
	fs := newFlags("msg ls")
	kind := fs.String("kind", "", "只看 note 或 action")
	unread := fs.Bool("unread", false, "只看未读")
	limit := fs.Int("limit", 50, "最多返回条数")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	st, used, closer, err := openMessages(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	items, err := st.List(weave.MessageFilter{Kind: *kind, Unread: *unread, Limit: *limit})
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(items)
	}
	if len(items) == 0 {
		fmt.Printf("没有消息\n库文件: %s\n", used)
		return nil
	}
	for _, m := range items {
		mark := "未读"
		if !m.Unread() {
			mark = "已读"
		}
		fmt.Printf("[%d] %s %s  %s  %s\n", m.ID, mark, m.Kind, m.Sender, formatTS(m.CreatedAt))
		fmt.Printf("    %s\n", m.Body)
		if m.RefPage != "" {
			fmt.Printf("    page=%s\n", m.RefPage)
		}
		if m.Reply != "" {
			fmt.Printf("    回复：%s\n", m.Reply)
		}
	}
	return nil
}

func msgRead(args []string) error {
	fs := newFlags("msg read")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave msg read <id>")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("id 必须是正整数: %q", fs.Arg(0))
	}
	st, used, closer, err := openMessages(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	if err := st.Read(id); err != nil {
		return err
	}
	fmt.Printf("read %d  库文件: %s\n", id, used)
	return nil
}

// msgReply 回复一条消息，同时把它标为已读。
func msgReply(args []string) error {
	fs := newFlags("msg reply")
	body := fs.String("body", "", "回复正文")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf(`用法: weave msg reply <id> --body "…"`)
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("id 必须是正整数: %q", fs.Arg(0))
	}
	st, _, closer, err := openMessages(dataFlag(*data), *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	if err := st.Reply(id, *body); err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(struct {
			OK bool  `json:"ok"`
			ID int64 `json:"id"`
		}{true, id})
	}
	fmt.Printf("replied %d\n", id)
	return nil
}
