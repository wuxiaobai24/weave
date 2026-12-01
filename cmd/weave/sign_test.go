package main

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wuxiaobai24/weave"
)

// TestArtifactSignRoundTrip 校验签出来的 URL 真能过校验：取到 t 参数、按同一个
// 数据目录派生密钥后 VerifyURL 通过，且 --ttl 决定到期时刻。
func TestArtifactSignRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WEAVE_DATA", dir)
	t.Setenv("WEAVE_DB", "")
	t.Setenv("WEAVE_BASE_URL", "")
	t.Setenv("WEAVE_TOKEN", "")
	st, _, closer, err := openArtifacts(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "signed.html")
	if err := os.WriteFile(src, []byte("<h1>签</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := st.Put(context.Background(), src, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	closer()

	// 不加 --json 时只打印 URL 本身，能直接塞进 $(...)。
	out := strings.TrimSpace(runCmdOutput(t, func() error {
		return artifactSign([]string{strconv.FormatInt(a.ID, 10), "--ttl", "7d"})
	}))
	if strings.Contains(out, "\n") {
		t.Fatalf("非 --json 输出不止一行: %q", out)
	}
	if !strings.HasPrefix(out, defaultHubBase+"/a/"+strconv.FormatInt(a.ID, 10)+"?t=") {
		t.Fatalf("URL = %q", out)
	}
	u, err := url.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	// 签发用的是同一份数据目录里的 token，与 hub 派生出的是同一把密钥。
	key, err := signingKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := weave.VerifyURL(key, u.Query().Get("t"), weave.SignedScopeArtifact, a.ID, time.Now()); err != nil {
		t.Fatalf("签出来的链接通不过校验: %v", err)
	}

	// --json 给出 id / url / expires_at，到期时刻与 --ttl 对得上。
	out = runCmdOutput(t, func() error {
		return artifactSign([]string{strconv.FormatInt(a.ID, 10), "--ttl", "24h", "--json",
			"--hub-base", "https://hub.example/"})
	})
	var got struct {
		ID        int64  `json:"id"`
		URL       string `json:"url"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("输出不是 JSON: %q %v", out, err)
	}
	if got.ID != a.ID || !strings.HasPrefix(got.URL, "https://hub.example/a/") {
		t.Fatalf("--json = %+v", got)
	}
	exp, err := time.Parse(time.RFC3339, got.ExpiresAt)
	if err != nil {
		t.Fatalf("expires_at = %q: %v", got.ExpiresAt, err)
	}
	if d := time.Until(exp); d < 23*time.Hour || d > 25*time.Hour {
		t.Fatalf("距到期还有 %s，期望约 24h", d)
	}

	// 过期后确实被拒：用签名里的 exp 与签发时刻重建一条已经到期的校验。
	tok := strings.SplitN(strings.TrimPrefix(got.URL, "https://hub.example/a/"), "?t=", 2)[1]
	if err := weave.VerifyURL(key, tok, weave.SignedScopeArtifact, a.ID, exp.Add(time.Second)); err == nil {
		t.Fatal("过期后仍然通过校验")
	}
}

// TestArtifactSignRejectsBadInput 校验 id 不存在、id 非法、ttl 超上限都签不出来。
func TestArtifactSignRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WEAVE_DATA", dir)
	t.Setenv("WEAVE_DB", "")
	t.Setenv("WEAVE_TOKEN", "")
	if err := artifactSign([]string{"999999"}); err == nil ||
		!strings.Contains(err.Error(), "不存在") {
		t.Fatalf("不存在的产物: %v", err)
	}
	// 负数会被当成选项名，与 artifact show 一样由 flag 包拦下，这里只测能走到校验的写法。
	for _, bad := range []string{"0", "abc"} {
		if err := artifactSign([]string{bad}); err == nil {
			t.Fatalf("id = %q 应该报错", bad)
		}
	}
	if err := artifactSign([]string{"1", "--ttl", "365d"}); err == nil ||
		!strings.Contains(err.Error(), "最长") {
		t.Fatalf("超上限 ttl: %v", err)
	}
}
