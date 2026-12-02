package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/wuxiaobai24/weave"
)

// TestCheckLoopbackAddrRejectsNonLoopback 校验非 loopback 地址一律拒绝。
// 空 host 的 ":18080" 等于绑所有网卡，必须和 0.0.0.0 一样被拦下。
func TestCheckLoopbackAddrRejectsNonLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "192.168.1.1:8080", ":18080", "[::]:18080"} {
		err := checkLoopbackAddr(addr)
		if err == nil {
			t.Fatalf("checkLoopbackAddr(%q) 应拒绝", addr)
		}
		if !strings.Contains(err.Error(), "weave serve") {
			t.Fatalf("checkLoopbackAddr(%q) 的提示应指向 weave serve: %v", addr, err)
		}
	}
}

// TestCheckLoopbackAddrAcceptsLoopback 校验 loopback 的三种写法都被接受。
func TestCheckLoopbackAddrAcceptsLoopback(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "localhost:0", "[::1]:0"} {
		if err := checkLoopbackAddr(addr); err != nil {
			t.Fatalf("checkLoopbackAddr(%q) = %v，应接受", addr, err)
		}
	}
}

// TestLocalServerIgnoresEnvToken 校验本机模式强制无鉴权：
// 即使环境里有 WEAVE_TOKEN / WEAVE_AUTHOR，Server 的 Token 与 Users 仍然是空的，
// 这正是 noAuth() 成立的条件。
func TestLocalServerIgnoresEnvToken(t *testing.T) {
	t.Setenv("WEAVE_TOKEN", "should-be-ignored")
	t.Setenv("WEAVE_AUTHOR", "someone")
	dir := t.TempDir()
	db, err := weave.Open(weave.DbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := newLocalServer(db, dir)
	if srv.Token != "" || len(srv.Users) != 0 {
		t.Fatalf("weave local 不该带凭据: token=%q users=%d", srv.Token, len(srv.Users))
	}
	if srv.Author != "" {
		t.Fatalf("weave local 不该读 WEAVE_AUTHOR，实际 %q", srv.Author)
	}
}

// TestLocalGetRootWithoutToken 起一个真实监听的服务实例，确认 GET / 不带 Authorization
// 也不带 cookie 就能拿到页面。
func TestLocalGetRootWithoutToken(t *testing.T) {
	t.Setenv("WEAVE_TOKEN", "should-be-ignored")
	url, stop := startLocalForTest(t, t.TempDir())
	defer stop()
	code, body := getWithoutCreds(t, url+"/")
	if code != http.StatusOK {
		t.Fatalf("GET / 状态码 = %d，想要 200", code)
	}
	if !strings.Contains(body, "weave") || !strings.Contains(body, "时间线") {
		t.Fatalf("GET / 返回的不是时间线页面:\n%s", firstN(body, 300))
	}
}

// TestLocalV1NeedsNoToken 校验 /v1 在无鉴权模式下同样放行。
func TestLocalV1NeedsNoToken(t *testing.T) {
	url, stop := startLocalForTest(t, t.TempDir())
	defer stop()
	if code, body := getWithoutCreds(t, url+"/v1/health"); code != http.StatusOK {
		t.Fatalf("GET /v1/health 状态码 = %d（%s）", code, firstN(body, 200))
	}
}

// startLocalForTest 起一个真实的 local 实例（随机端口），返回 URL 与关闭函数。
func startLocalForTest(t *testing.T, dir string) (string, func()) {
	t.Helper()
	db, err := weave.Open(weave.DbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	srv := newHTTPServer(newLocalServer(db, dir).Handler())
	go func() { _ = srv.Serve(ln) }()
	// 等它真的能应答，避免拿到 URL 立刻打过去碰到 connection refused。
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, derr := net.DialTimeout("tcp", ln.Addr().String(), 200*time.Millisecond)
		if derr == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			srv.Close()
			db.Close()
			t.Fatalf("服务没起来: %v", derr)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "http://" + ln.Addr().String(), func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		db.Close()
	}
}

// getWithoutCreds 用裸 http 客户端打一次，不带 Authorization 也不带 cookie。
func getWithoutCreds(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

// firstN 截前 n 个字节，用于失败时的提示。
func firstN(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
