package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/wuxiaobai24/weave"
)

// webhookTimeout 是投递 webhook 的最长耗时，到点就放弃。
const webhookTimeout = 5 * time.Second

// webhookPayload 是投给 WEAVE_WEBHOOK 的 JSON。字段名与 brief 一致。
type webhookPayload struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind"`
	From    string `json:"from"`
	Body    string `json:"body"`
	Page    string `json:"page,omitempty"`
	Session int64  `json:"session,omitempty"`
	At      string `json:"at"`
}

// webhookEnv 是投递目标的环境变量名。
const webhookEnv = "WEAVE_WEBHOOK"

// payloadOf 把一条消息转成 webhook 载荷。At 按 brief 的样例收成秒级 RFC3339。
func payloadOf(m weave.Message) webhookPayload {
	at := m.CreatedAt
	if t, err := time.Parse(time.RFC3339Nano, m.CreatedAt); err == nil {
		at = t.UTC().Format(time.RFC3339)
	}
	return webhookPayload{ID: m.ID, Kind: m.Kind, From: m.Sender, Body: m.Body,
		Page: m.RefPage, Session: m.RefSession, At: at}
}

// postWebhook 把载荷 POST 给 url。任何失败都只写 stderr：webhook 是可选的旁路，
// 它坏掉不能影响 send 本身的结果。
func postWebhook(url string, p webhookPayload) {
	body, err := json.Marshal(p)
	if err != nil {
		fmt.Fprintf(os.Stderr, "webhook: 编码失败: %v\n", err)
		return
	}
	client := &http.Client{Timeout: webhookTimeout}
	resp, err := client.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(os.Stderr, "webhook: POST %s 失败: %v\n", url, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		fmt.Fprintf(os.Stderr, "webhook: POST %s 返回 %d\n", url, resp.StatusCode)
	}
}
