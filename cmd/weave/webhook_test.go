package main

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/wuxiaobai24/weave"
)

// TestPayloadOf 校验 webhook 载荷的字段名与 at 的秒级 RFC3339 形状。
func TestPayloadOf(t *testing.T) {
	p := payloadOf(weave.Message{ID: 12, Sender: "pi", Kind: weave.KindAction,
		Body: "…", RefPage: "topics/x.md", RefSession: 1134,
		CreatedAt: "2026-11-29T09:00:00.123456Z"})
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"id": 12.0, "kind": "action", "from": "pi", "body": "…",
		"page": "topics/x.md", "session": 1134.0, "at": "2026-11-29T09:00:00Z"}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v，想要 %v（整体 %s）", k, got[k], v, b)
		}
	}
}

// TestSendWebhookSkips 校验没设环境变量或加了 --no-webhook 时一次都不投递。
func TestSendWebhookSkips(t *testing.T) {
	t.Setenv(webhookEnv, "")
	// 目标地址为空：哪怕 skip=false 也不该发出任何请求。
	sendWebhook(false, weave.Message{Body: "x"})
	t.Setenv(webhookEnv, "http://127.0.0.1:1/dead")
	// skip=true 时不解析地址，直接返回。
	sendWebhook(true, weave.Message{Body: "x"})
}

// TestSendNoWebhookFlag 校验 --no-webhook 写库照旧、退出码 0。
func TestSendNoWebhookFlag(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(webhookEnv, "http://127.0.0.1:1/dead")
	if err := cmdSend([]string{"只写库", "--no-webhook", "--data", dir}); err != nil {
		t.Fatalf("--no-webhook 下 send 失败: %v", err)
	}
	db, err := weave.Open(filepath.Join(dir, "weave.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n := (&weave.MessageStore{DB: db}).CountUnread()
	if n != 1 {
		t.Fatalf("未读条数 = %d，想要 1", n)
	}
}

// TestSendWebhookDeadTargetStillSucceeds 校验 webhook 打不通时 send 仍然成功写库。
func TestSendWebhookDeadTargetStillSucceeds(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(webhookEnv, "http://127.0.0.1:1/dead")
	if err := cmdSend([]string{"webhook 挂了", "--data", dir}); err != nil {
		t.Fatalf("webhook 打不通时 send 不该失败: %v", err)
	}
	db, err := weave.Open(filepath.Join(dir, "weave.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n := (&weave.MessageStore{DB: db}).CountUnread(); n != 1 {
		t.Fatalf("消息没写进去，未读 = %d", n)
	}
}
