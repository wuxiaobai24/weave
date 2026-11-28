package weave

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fastHeartbeat 把 hub 的心跳尺度压到毫秒级；配置挂在各自测试的 Server 上，不动全局状态。
func fastHeartbeat(srv *Server) {
	srv.edges.Ping = 20 * time.Millisecond
	srv.edges.Timeout = 200 * time.Millisecond
}

// dialEdge 拨 /v1/edge 并完成 hello 握手。
func dialEdge(t *testing.T, url, machine, token string) *websocket.Conn {
	t.Helper()
	opts := &websocket.DialOptions{}
	if token != "" {
		opts.HTTPHeader = map[string][]string{"Authorization": {"Bearer " + token}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url+"/v1/edge", opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	if err := writeEdgeMsg(ctx, conn, edgeMsg{T: "hello", Machine: machine, Version: Version}); err != nil {
		t.Fatal(err)
	}
	var hello edgeMsg
	if err := readEdgeMsg(ctx, conn, &hello); err != nil {
		t.Fatal(err)
	}
	if hello.T != "hello_ok" || hello.ServerTime == "" {
		t.Fatalf("hello 应答 = %+v", hello)
	}
	return conn
}

// waitOnline 轮询 /v1/machines 直到指定机器达到期望的在线状态。
// 连接注销后机器会从列表里消失，对 want=false 来说这也算下线。
func waitOnline(t *testing.T, srv *Server, machine string, want bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, body := do(t, srv, "GET", "/v1/machines", "s3cret")
		for _, it := range body["machines"].([]any) {
			m := it.(map[string]any)
			if m["machine"] == machine {
				if m["online"] == want {
					return m
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等 %s online=%v 超时", machine, want)
	return nil
}

// TestEdgeLiveReportsOnline 校验没有会话数据的机器也会出现在 /v1/machines 且 online。
func TestEdgeLiveReportsOnline(t *testing.T) {
	srv, _ := ingestServer(t)
	fastHeartbeat(srv)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	conn := dialEdge(t, "ws"+strings.TrimPrefix(ts.URL, "http"), "m-empty", "s3cret")
	m := waitOnline(t, srv, "m-empty", true)
	if m["sessions"].(float64) != 0 || m["events"].(float64) != 0 {
		t.Fatalf("空机器计数 = %v", m)
	}
	// 断开后该机器从在线表注销；它没有数据，因此整行消失也算下线。
	conn.Close(websocket.StatusNormalClosure, "bye")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(srv.edges.machines()) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("断开后在线表没清空: %v", srv.edges.machines())
}

// TestEdgeLiveAnswersPing 校验 hub 的 ping 被应答，静默超时后标记离线且不断开连接。
func TestEdgeLiveAnswersPing(t *testing.T) {
	srv, _ := ingestServer(t)
	fastHeartbeat(srv)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	wsurl := "ws" + strings.TrimPrefix(ts.URL, "http")

	// 应答 pong：连接应一直在线。
	conn := dialEdge(t, wsurl, "m-good", "s3cret")
	ctx := context.Background()
	go func() {
		for {
			var m edgeMsg
			if err := readEdgeMsg(ctx, conn, &m); err != nil {
				return
			}
			if m.T == "ping" {
				if err := writeEdgeMsg(ctx, conn, edgeMsg{T: "pong"}); err != nil {
					return
				}
			}
		}
	}()
	time.Sleep(500 * time.Millisecond)
	waitOnline(t, srv, "m-good", true)

	// 不应答 pong：静默超过 edgeTimeout 后标记离线，但连接本身还活着。
	silent := dialEdge(t, wsurl, "m-silent", "s3cret")
	waitOnline(t, srv, "m-silent", true)
	waitOnline(t, srv, "m-silent", false)
	var m edgeMsg
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := readEdgeMsg(readCtx, silent, &m); err != nil {
		t.Fatalf("超时被主动断开: %v", err)
	}
	if m.T != "ping" {
		t.Fatalf("静默连接收到 %+v", m)
	}
}

// TestEdgeLiveRejectsBadHello 校验缺 hello 或 token 错误时握手被拒。
func TestEdgeLiveRejectsBadHello(t *testing.T) {
	srv, _ := ingestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	base := "ws" + strings.TrimPrefix(ts.URL, "http")

	if _, _, err := websocket.Dial(context.Background(), base+"/v1/edge", nil); err == nil {
		t.Fatal("无 token 也握手成功了")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, base+"/v1/edge",
		&websocket.DialOptions{HTTPHeader: map[string][]string{"Authorization": {"Bearer s3cret"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	// 不发 hello 就直接发 ping，服务端应判协议违规并关闭。
	if err := writeEdgeMsg(ctx, conn, edgeMsg{T: "ping"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.Read(ctx); err == nil {
		t.Fatal("缺 hello 的连接没被关闭")
	}
}
