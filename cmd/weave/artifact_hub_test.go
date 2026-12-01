package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/wuxiaobai24/weave"
)

// hubStub 是一个内存版 hub：复刻 /v1/artifacts 的增删查与 /a/{id} 的地址，
// 只用于验证 CLI 的远程分支怎么拼请求、怎么读响应。
type hubStub struct {
	t      *testing.T
	token  string
	rows   map[int64]*weave.Artifact
	blobs  map[int64]string
	nextID int64
	// 记下每个请求的方法与路径，供断言。
	log []string
}

// newHubStub 起一个 stub hub，返回它和它的地址。
func newHubStub(t *testing.T, token string) (*hubStub, *httptest.Server) {
	t.Helper()
	h := &hubStub{t: t, token: token, rows: map[int64]*weave.Artifact{}, blobs: map[int64]string{}}
	srv := httptest.NewServer(http.HandlerFunc(h.serve))
	t.Cleanup(srv.Close)
	return h, srv
}

func (h *hubStub) serve(w http.ResponseWriter, r *http.Request) {
	h.log = append(h.log, r.Method+" "+r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer "+h.token {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"code":"unauthorized","message":"missing or invalid bearer token"}}`)
		return
	}
	p := r.URL.Path
	switch {
	case p == "/v1/artifacts" && r.Method == http.MethodPost:
		body := make([]byte, r.ContentLength)
		if _, err := r.Body.Read(body); err != nil && err.Error() != "EOF" {
			h.t.Logf("读 body: %v", err)
		}
		name := r.Header.Get("X-Weave-Artifact-Name")
		var sid int64
		if v := r.Header.Get("X-Weave-Artifact-Session"); v != "" {
			sid, _ = strconv.ParseInt(v, 10, 64)
		}
		for id, row := range h.rows {
			if row.Name == name && h.blobs[id] == string(body) {
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(row)
				return
			}
		}
		h.nextID++
		title := r.Header.Get("X-Weave-Artifact-Title")
		if u, err := url.PathUnescape(title); err == nil {
			title = u
		}
		row := &weave.Artifact{ID: h.nextID, SID: sid, Name: name, Title: title,
			Mime: weave.ArtifactMime(name), Size: int64(len(body)), SHA256: "deadbeef",
			CreatedAt: "2026-01-02T03:04:05.000000Z", CreatedBy: "human"}
		h.rows[row.ID], h.blobs[row.ID] = row, string(body)
		w.Header().Set("Location", "/a/"+strconv.FormatInt(row.ID, 10))
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(row)
	case p == "/v1/artifacts" && r.Method == http.MethodGet:
		out := []weave.Artifact{}
		for _, row := range h.rows {
			out = append(out, *row)
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(p, "/v1/artifacts/") && strings.HasSuffix(p, "/content"):
		id := idOf(h.t, strings.TrimSuffix(strings.TrimPrefix(p, "/v1/artifacts/"), "/content"))
		row, ok := h.rows[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", weave.ArtifactMime(row.Name))
		fmt.Fprint(w, h.blobs[id])
	case strings.HasPrefix(p, "/v1/artifacts/"):
		id := idOf(h.t, strings.TrimPrefix(p, "/v1/artifacts/"))
		row, ok := h.rows[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"code":"not_found","message":"artifact not found"}}`)
			return
		}
		if r.Method == http.MethodDelete {
			delete(h.rows, id)
			fmt.Fprint(w, `{"deleted":true,"id":`+strconv.FormatInt(id, 10)+`}`)
			return
		}
		json.NewEncoder(w).Encode(row)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// idOf 把路径里的 id 解析成整数。
func idOf(t *testing.T, s string) int64 {
	t.Helper()
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatalf("路径里的 id 不是整数: %q", s)
	}
	return id
}

// artifactSrc 造一个待上传的文件。
func artifactSrc(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestArtifactPutRemote 校验配了 hub 地址时 put 走 HTTP，打印 hub 上的 /a/{id}，
// 且带上了 token 与文件名头。
func TestArtifactPutRemote(t *testing.T) {
	data := t.TempDir()
	t.Setenv("WEAVE_DATA", data)
	h, srv := newHubStub(t, "tk-1")
	src := artifactSrc(t, "report.html", "<h1>hi</h1>")
	out := runCmdOutput(t, func() error {
		return artifactPut([]string{src, "--hub", srv.URL, "--token", "tk-1", "--session", "none"})
	})
	if want := srv.URL + "/a/1\n"; out != want {
		t.Fatalf("put 输出 = %q，期望 %q", out, want)
	}
	if len(h.rows) != 1 || h.rows[1].Name != "report.html" {
		t.Fatalf("hub 上的产物 = %+v", h.rows)
	}
	if h.blobs[1] != "<h1>hi</h1>" {
		t.Fatalf("hub 收到的内容 = %q", h.blobs[1])
	}
	// 远程模式下不该在本机库里留记录。
	if _, err := os.Stat(weave.DbPath(data)); err == nil {
		t.Fatal("远程模式不该打开（更不该创建）本机库")
	}
}

// TestArtifactPutRemoteEnv 校验地址与凭据的回退顺序：
// 地址 --hub > $WEAVE_URL > $WEAVE_BASE_URL；token --token > $WEAVE_TOKEN > <data>/token。
func TestArtifactPutRemoteEnv(t *testing.T) {
	data := t.TempDir()
	t.Setenv("WEAVE_DATA", data)
	h, srv := newHubStub(t, "tk-file")
	// 没有 --token 也没有 $WEAVE_TOKEN 时读数据目录下的 token 文件。
	if err := os.WriteFile(filepath.Join(data, weave.TokenFileName), []byte("tk-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WEAVE_BASE_URL", "http://127.0.0.1:1/") // 应被 $WEAVE_URL 压过
	t.Setenv("WEAVE_URL", srv.URL)
	src := artifactSrc(t, "env.html", "<p>env</p>")
	out := runCmdOutput(t, func() error {
		return artifactPut([]string{src, "--session", "none"})
	})
	if !strings.HasPrefix(out, srv.URL) {
		t.Fatalf("put 输出 = %q，期望指向 $WEAVE_URL", out)
	}
	if len(h.rows) != 1 {
		t.Fatalf("hub 上的产物数 = %d", len(h.rows))
	}
	// $WEAVE_TOKEN 压过 token 文件（stub 只认 tk-file，换成别的就会被 401）。
	t.Setenv("WEAVE_TOKEN", "wrong")
	src2 := artifactSrc(t, "env2.html", "<p>env2</p>")
	if err := artifactPut([]string{src2, "--session", "none"}); err == nil {
		t.Fatal("$WEAVE_TOKEN 应被优先使用，stub 会 401")
	}
	t.Setenv("WEAVE_TOKEN", "tk-file")
	runCmdOutput(t, func() error {
		return artifactPut([]string{src2, "--session", "none"})
	})
	// --token 又压过 $WEAVE_TOKEN。
	t.Setenv("WEAVE_TOKEN", "wrong")
	src3 := artifactSrc(t, "env3.html", "<p>env3</p>")
	runCmdOutput(t, func() error {
		return artifactPut([]string{src3, "--hub", srv.URL, "--token", "tk-file", "--session", "none"})
	})
}

// TestArtifactPutRemoteSessionLast 校验远程模式下 --session last 不报错、不关联会话，
// 但 $WEAVE_SESSION_ID 能直接带过去。
func TestArtifactPutRemoteSessionLast(t *testing.T) {
	t.Setenv("WEAVE_DATA", t.TempDir())
	t.Setenv("WEAVE_SESSION_ID", "")
	h, srv := newHubStub(t, "tk")
	src := artifactSrc(t, "last.html", "<p>last</p>")
	out := runCmdOutput(t, func() error {
		return artifactPut([]string{src, "--hub", srv.URL, "--token", "tk", "--json"})
	})
	var got struct {
		SID int64  `json:"sid"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("输出不是 JSON: %q %v", out, err)
	}
	if got.SID != 0 {
		t.Fatalf("推不出会话时 sid = %d，期望 0", got.SID)
	}
	if got.URL != srv.URL+"/a/1" {
		t.Fatalf("url = %q", got.URL)
	}
	if h.rows[1].SID != 0 {
		t.Fatalf("hub 上的 sid = %d", h.rows[1].SID)
	}

	t.Setenv("WEAVE_SESSION_ID", "4242")
	src2 := artifactSrc(t, "last2.html", "<p>last2</p>")
	runCmdOutput(t, func() error {
		return artifactPut([]string{src2, "--hub", srv.URL, "--token", "tk"})
	})
	if h.rows[2].SID != 4242 {
		t.Fatalf("$WEAVE_SESSION_ID 没带过去，sid = %d", h.rows[2].SID)
	}
	// 认不出的会话写法在远程模式下直接报错，而不是静默丢弃。
	src3 := artifactSrc(t, "last3.html", "<p>last3</p>")
	err := artifactPut([]string{src3, "--hub", srv.URL, "--token", "tk", "--session", "some/native/id"})
	if err == nil || !strings.Contains(err.Error(), "正整数") {
		t.Fatalf("认不出的会话应报错，实际 %v", err)
	}
}

// TestArtifactRemoteSubcommands 校验 ls / show / rm 在远程模式下打到正确的端点。
func TestArtifactRemoteSubcommands(t *testing.T) {
	t.Setenv("WEAVE_DATA", t.TempDir())
	h, srv := newHubStub(t, "tk")
	src := artifactSrc(t, "doc.html", "<p>doc</p>")
	runCmdOutput(t, func() error {
		return artifactPut([]string{src, "--hub", srv.URL, "--token", "tk", "--title", "文档", "--session", "none"})
	})

	out := runCmdOutput(t, func() error {
		return artifactLs([]string{"--hub", srv.URL, "--token", "tk", "--json"})
	})
	var list []weave.Artifact
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("ls --json 不是数组: %q %v", out, err)
	}
	if len(list) != 1 || list[0].Title != "文档" {
		t.Fatalf("ls = %+v", list)
	}
	text := runCmdOutput(t, func() error {
		return artifactLs([]string{"--hub", srv.URL, "--token", "tk"})
	})
	if !strings.Contains(text, "hub: "+srv.URL) || !strings.Contains(text, "文档") {
		t.Fatalf("ls 文本输出 = %q", text)
	}

	// show 的 path 列在远程模式下是 content 地址。
	out = runCmdOutput(t, func() error {
		return artifactShow([]string{"1", "--hub", srv.URL, "--token", "tk", "--json"})
	})
	var one struct {
		weave.Artifact
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(out), &one); err != nil {
		t.Fatalf("show --json: %q %v", out, err)
	}
	if want := srv.URL + "/v1/artifacts/1/content"; one.Path != want {
		t.Fatalf("show path = %q，期望 %q", one.Path, want)
	}

	runCmdOutput(t, func() error { return artifactRm([]string{"1", "--hub", srv.URL, "--token", "tk"}) })
	if len(h.rows) != 0 {
		t.Fatalf("rm 之后 hub 上还有 %d 条", len(h.rows))
	}
	var sawDelete bool
	for _, line := range h.log {
		if line == "DELETE /v1/artifacts/1" {
			sawDelete = true
		}
	}
	if !sawDelete {
		t.Fatalf("rm 没发 DELETE: %v", h.log)
	}
}

// TestArtifactLocalUnchanged 校验没配 hub 地址时仍然走本机库，行为与改之前一致。
func TestArtifactLocalUnchanged(t *testing.T) {
	data := t.TempDir()
	t.Setenv("WEAVE_DATA", data)
	t.Setenv("WEAVE_URL", "")
	t.Setenv("WEAVE_BASE_URL", "")
	src := artifactSrc(t, "local.html", "<p>local</p>")
	out := runCmdOutput(t, func() error {
		return artifactPut([]string{src, "--session", "none"})
	})
	if want := defaultHubBase + "/a/1\n"; out != want {
		t.Fatalf("本地模式输出 = %q，期望 %q", out, want)
	}
	if _, err := os.Stat(weave.DbPath(data)); err != nil {
		t.Fatalf("本地模式应当写出了库: %v", err)
	}
	code := runCmdOutput(t, func() error { return artifactLs([]string{"--json"}) })
	var list []weave.Artifact
	if err := json.Unmarshal([]byte(code), &list); err != nil || len(list) != 1 {
		t.Fatalf("本地 ls = %q %v", code, err)
	}
	// 本地的 rm 会把磁盘文件一起删掉，这是既有行为。
	a := list[0]
	file := (&weave.ArtifactStore{DB: nil, Data: data}).FilePath(a)
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("本地产物文件不在 %q: %v", file, err)
	}
	runCmdOutput(t, func() error { return artifactRm([]string{"1"}) })
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("本地 rm 应当删掉磁盘文件，实际 %v", err)
	}
}

// TestNormalizeHubBase 校验地址归一：补 scheme、换掉 ws、去尾斜杠。
func TestNormalizeHubBase(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:18080":         "http://127.0.0.1:18080",
		"http://hub.local/":       "http://hub.local",
		"https://hub.local":       "https://hub.local",
		"ws://hub.local:9000/":    "http://hub.local:9000",
		"wss://hub.local:9000/x/": "https://hub.local:9000/x",
	} {
		if got := normalizeHubBase(in); got != want {
			t.Fatalf("normalizeHubBase(%q) = %q，期望 %q", in, got, want)
		}
	}
}
