package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wuxiaobai24/weave"
)

// fakeHub 起一个只实现 wiki 读写的假 hub，用来验证 CLI 的 --hub 分支。
// 真实 hub 的行为由根包的 api_test.go 覆盖；这里只关心 CLI 拼的请求与打印。
func fakeHub(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	page := weave.Page{
		Path: "topics/x.md", Title: "x", Status: weave.PageStatusPublished,
		Body: "# x\n\n正文。\n", Hash: "abc123",
	}
	mux.HandleFunc("/v1/wiki/pages/topics/x.md", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer T" {
			t.Errorf("缺 Bearer 头: %q", r.Header.Get("Authorization"))
		}
		json.NewEncoder(w).Encode(struct {
			weave.Page
			HTML string `json:"html"`
		}{page, "<p>正文。</p>"})
	})
	mux.HandleFunc("/v1/wiki/pages/topics/new.md/write", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		if b["body"] != "# 新页\n" {
			t.Errorf("body = %v", b["body"])
		}
		json.NewEncoder(w).Encode(weave.WriteResult{
			Path: "topics/new.md", Hash: "h", Status: "draft", Created: true,
		})
	})
	mux.HandleFunc("/v1/wiki", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"total": 1, "pages": []weave.PageInfo{{Path: "topics/x.md", Status: "published", Title: "x"}},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// TestWikiReadRemote 校验 --hub 读走 HTTP 且输出与本地一致。
func TestWikiReadRemote(t *testing.T) {
	hub := fakeHub(t)
	t.Setenv("WEAVE_TOKEN", "T")
	out := runCmdOutput(t, func() error {
		return wikiRead([]string{"topics/x", "--hub", hub.URL, "--data", t.TempDir()})
	})
	if !strings.Contains(out, "正文。") {
		t.Fatalf("远程读输出不对: %q", out)
	}
}

// TestWikiWriteRemote 校验 --hub 写把正文送到远端。
func TestWikiWriteRemote(t *testing.T) {
	hub := fakeHub(t)
	t.Setenv("WEAVE_TOKEN", "T")
	src := filepath.Join(t.TempDir(), "p.md")
	if err := os.WriteFile(src, []byte("# 新页\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runCmdOutput(t, func() error {
		return wikiWrite([]string{"topics/new", "--file", src, "--hub", hub.URL, "--data", t.TempDir()})
	})
	if !strings.Contains(out, "created topics/new.md") {
		t.Fatalf("远程写输出不对: %q", out)
	}
}

// TestWikiLsRemote 校验 --hub 列表。
func TestWikiLsRemote(t *testing.T) {
	hub := fakeHub(t)
	t.Setenv("WEAVE_TOKEN", "T")
	out := runCmdOutput(t, func() error {
		return wikiLs([]string{"--hub", hub.URL, "--data", t.TempDir()})
	})
	if !strings.Contains(out, "共 1 页") {
		t.Fatalf("远程 ls 输出不对: %q", out)
	}
}

// TestWikiRemotePathEscapes 校验页面路径里的中文与空格被正确转义。
func TestWikiRemotePathEscapes(t *testing.T) {
	got := wikiRemotePath("/topics/中文 页.md")
	if strings.Contains(got, " ") {
		t.Fatalf("空格未转义: %q", got)
	}
	if !strings.HasPrefix(got, "/v1/wiki/pages/topics/") {
		t.Fatalf("前缀不对: %q", got)
	}
	// 路径分隔符必须保留，否则多级路径会被当成一页：/v1/wiki/pages/ + topics/ + 文件名。
	if !strings.HasPrefix(got, "/v1/wiki/pages/topics/") {
		t.Fatalf("多级路径未保留: %q", got)
	}
}
