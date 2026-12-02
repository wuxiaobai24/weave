package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/wuxiaobai24/weave"
)

// hubClient 是产物的远程客户端：有 hub 地址时 CLI 走它，而不是开本机库。
// 这是产物在多机之间真正共用的关键 —— 本地库只属于执行命令的那台机器，
// 产出的链接却指向 hub，跨机就是死链。
type hubClient struct {
	base  string
	token string
	// HTTP 供测试替换；为空时用带超时的缺省客户端。
	HTTP *http.Client
}

// newHubClient 按优先级归一 hub 地址与凭据。
// 地址：--hub > $WEAVE_URL > $WEAVE_BASE_URL；凭据：--token > $WEAVE_TOKEN > <data>/token。
func newHubClient(hub, token, data string) *hubClient {
	base := ""
	for _, v := range []string{hub, os.Getenv("WEAVE_URL"), os.Getenv("WEAVE_BASE_URL")} {
		if v = strings.TrimSpace(v); v != "" {
			base = v
			break
		}
	}
	if base == "" {
		return nil
	}
	if token == "" {
		token = strings.TrimSpace(os.Getenv("WEAVE_TOKEN"))
	}
	if token == "" {
		// 与 serve 落盘的是同一个文件；用 EnsureToken 而不是自己读，是为了不重复维护解析规则。
		if tok, _, _, err := weave.EnsureToken(dataFlag(data)); err == nil {
			token = tok
		}
	}
	return &hubClient{base: normalizeHubBase(base), token: token}
}

// normalizeHubBase 补齐 scheme、去掉尾斜杠，并把 edge 用的 ws:// 换成 http://。
func normalizeHubBase(v string) string {
	if !strings.Contains(v, "://") {
		v = "http://" + v
	}
	switch {
	case strings.HasPrefix(v, "ws://"):
		v = "http://" + strings.TrimPrefix(v, "ws://")
	case strings.HasPrefix(v, "wss://"):
		v = "https://" + strings.TrimPrefix(v, "wss://")
	}
	return strings.TrimRight(v, "/")
}

// url 拼出一条完整的 API 地址。
func (c *hubClient) url(path string) string { return c.base + path }

// artifactURL 是产物在浏览器里的地址，也是 put 打印出来的那个链接。
func (c *hubClient) artifactURL(id int64) string {
	return c.url("/a/" + strconv.FormatInt(id, 10))
}

func (c *hubClient) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 120 * time.Second}
}

// do 发请求并把非 2xx 翻成带状态码与 hub 错误信息的 error。
func (c *hubClient) do(req *http.Request) (*http.Response, error) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", req.Method, req.URL.Redacted(), err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		return resp, nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	return nil, fmt.Errorf("%s %s: %s: %s", req.Method, req.URL.Redacted(),
		resp.Status, strings.TrimSpace(string(b)))
}

// putArtifact 把 src 上传到 hub，返回产物与该次请求的状态码
// （201 表示新建，200 表示同内容的幂等命中）。title 由调用方先做 URL 编码，
// 因为非 ASCII 字符过不了 HTTP 头。
func (c *hubClient) putArtifact(src, title, name string, sid int64) (weave.Artifact, int, error) {
	f, err := os.Open(src)
	if err != nil {
		return weave.Artifact{}, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return weave.Artifact{}, 0, err
	}
	if !st.Mode().IsRegular() {
		return weave.Artifact{}, 0, fmt.Errorf("%s 不是普通文件", src)
	}
	// 先在本地卡一道上限，省得把 20MB 的垃圾推到网络上再被拒。
	if st.Size() > weave.ArtifactMaxBytes {
		return weave.Artifact{}, 0, fmt.Errorf("文件 %s，超过单文件上限 %s（%d 字节）",
			weave.ArtifactSize(st.Size()), weave.ArtifactSize(weave.ArtifactMaxBytes), weave.ArtifactMaxBytes)
	}
	req, err := http.NewRequest(http.MethodPost, c.url("/v1/artifacts"), f)
	if err != nil {
		return weave.Artifact{}, 0, err
	}
	req.ContentLength = st.Size()
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Weave-Artifact-Name", name)
	if title != "" {
		req.Header.Set("X-Weave-Artifact-Title", title)
	}
	if sid > 0 {
		req.Header.Set("X-Weave-Artifact-Session", strconv.FormatInt(sid, 10))
	}
	resp, err := c.do(req)
	if err != nil {
		return weave.Artifact{}, 0, err
	}
	defer resp.Body.Close()
	var a weave.Artifact
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil {
		return weave.Artifact{}, 0, fmt.Errorf("hub 的响应不是产物 JSON: %w", err)
	}
	return a, resp.StatusCode, nil
}

// listArtifacts 取产物列表；sid 为 0 表示不限会话。
func (c *hubClient) listArtifacts(sid int64, limit int) ([]weave.Artifact, error) {
	q := url.Values{}
	if sid > 0 {
		q.Set("session", strconv.FormatInt(sid, 10))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	target := c.url("/v1/artifacts")
	if enc := q.Encode(); enc != "" {
		target += "?" + enc
	}
	resp, err := c.do(mustRequest(http.MethodGet, target))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return decodeArtifacts(resp.Body)
}

// getArtifact 取单条产物的元信息。
func (c *hubClient) getArtifact(id int64) (weave.Artifact, error) {
	resp, err := c.do(mustRequest(http.MethodGet, c.url("/v1/artifacts/"+strconv.FormatInt(id, 10))))
	if err != nil {
		return weave.Artifact{}, err
	}
	defer resp.Body.Close()
	var a weave.Artifact
	err = json.NewDecoder(resp.Body).Decode(&a)
	return a, err
}

// deleteArtifact 让 hub 删掉一条产物的记录。
func (c *hubClient) deleteArtifact(id int64) error {
	resp, err := c.do(mustRequest(http.MethodDelete, c.url("/v1/artifacts/"+strconv.FormatInt(id, 10))))
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// mustRequest 拼一个没有 body 的请求；URL 已经在调用方拼好，出错说明调用方写错了地址。
func mustRequest(method, target string) *http.Request {
	req, err := http.NewRequest(method, target, nil)
	if err != nil {
		panic(err)
	}
	return req
}

// decodeArtifacts 解 /v1/artifacts 的 JSON 数组。
func decodeArtifacts(r io.Reader) ([]weave.Artifact, error) {
	var out []weave.Artifact
	if err := json.NewDecoder(r).Decode(&out); err != nil {
		return nil, fmt.Errorf("hub 的响应不是产物数组: %w", err)
	}
	return out, nil
}

// getJSON 取一个 /v1 读端点并解进 v。
func (c *hubClient) getJSON(path string, v any) error {
	resp, err := c.do(mustRequest(http.MethodGet, c.url(path)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("hub 的响应不是 JSON: %w", err)
	}
	return nil
}

// postJSON 把 body 编成 JSON 送给一个 /v1 写端点，并把响应解进 v。
// v 为 nil 时丢弃响应体。
func (c *hubClient) postJSON(path string, body, v any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(http.MethodPost, c.url(path), rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if v == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("hub 的响应不是 JSON: %w", err)
	}
	return nil
}

// deleteJSON 删一个资源。
func (c *hubClient) deleteJSON(path string, v any) error {
	resp, err := c.do(mustRequest(http.MethodDelete, c.url(path)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if v == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("hub 的响应不是 JSON: %w", err)
	}
	return nil
}
