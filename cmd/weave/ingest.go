package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ingestDefaultHub 是 --hub 的缺省值，与 weave serve 的缺省地址一致。
const ingestDefaultHub = "127.0.0.1:18080"

// cmdIngest 是 `weave ingest <file.json>`：把一个会话文件推给 hub。
// 只做 HTTP 客户端，不打开本地库，因此可以在没有 weave 数据库的机器上跑。
func cmdIngest(args []string) error {
	fs := newFlags("ingest")
	hub := fs.String("hub", ingestDefaultHub, "hub 地址，可带 http:// 前缀")
	token := fs.String("token", "", "bearer token，缺省读 WEAVE_TOKEN")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave ingest <file.json> [--hub http://127.0.0.1:18080] [--token t]")
	}
	body, err := readIngestFile(fs.Arg(0))
	if err != nil {
		return err
	}
	resp, err := postIngest(*hub, *token, body)
	if err != nil {
		return err
	}
	fmt.Println(strings.TrimSpace(string(resp)))
	return nil
}

// readIngestFile 读会话 JSON；"-" 表示标准输入，方便 ssh 过来直接管道传输。
func readIngestFile(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, fmt.Errorf("%s 是空文件", path)
	}
	return b, nil
}

// postIngest 把 body POST 到 <hub>/v1/ingest，返回响应体。
// 非 2xx 时错误里带上状态码与 hub 给的错误信息。
func postIngest(hub, token string, body []byte) ([]byte, error) {
	url, err := ingestEndpoint(hub)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token == "" {
		token = os.Getenv("WEAVE_TOKEN")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST %s: %w", url, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("POST %s: %s: %s", url, resp.Status, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// ingestEndpoint 把 --hub 归一成完整的 /v1/ingest 地址。
// 接受纯 host:port 与带 http:// / https:// / ws:// / wss:// 前缀这几种写法。
func ingestEndpoint(hub string) (string, error) {
	h := strings.TrimSpace(hub)
	if h == "" {
		return "", fmt.Errorf("--hub 不能为空")
	}
	if !strings.Contains(h, "://") {
		h = "http://" + h
	}
	switch {
	case strings.HasPrefix(h, "ws://"):
		h = "http://" + strings.TrimPrefix(h, "ws://")
	case strings.HasPrefix(h, "wss://"):
		h = "https://" + strings.TrimPrefix(h, "wss://")
	case strings.HasPrefix(h, "http://"), strings.HasPrefix(h, "https://"):
	default:
		return "", fmt.Errorf("--hub 应以 http:// / https:// / ws:// / wss:// 开头，收到 %q", hub)
	}
	h = strings.TrimRight(h, "/")
	if !strings.HasSuffix(h, "/v1/ingest") {
		h += "/v1/ingest"
	}
	return h, nil
}
