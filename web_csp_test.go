package weave

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// wikiCSPNonceRe 从 CSP 头里取出 script-src 的 nonce。
var wikiCSPNonceRe = regexp.MustCompile(`script-src 'nonce-([A-Za-z0-9_-]+)'`)

// wikiPageWithBody 在临时数据目录里写一页正文并返回服务端。
func wikiPageWithBody(t *testing.T, path, body string) *Server {
	t.Helper()
	srv := testServer(t)
	srv.Token = ""
	srv.Data = t.TempDir()
	w := &Wiki{Dir: WikiDir(srv.Data), DB: srv.DB, Now: srv.Now}
	if _, err := w.Write(WriteOpts{Path: path, Body: body, ForcePublish: true}); err != nil {
		t.Fatal(err)
	}
	return srv
}

// TestWikiPageCSP 校验 wiki 页面带严格 CSP，且页面自带的内联脚本与正文被区别对待。
func TestWikiPageCSP(t *testing.T) {
	srv := wikiPageWithBody(t, "topics/xss.md",
		"# xss\n\n正文一段。\n\n<img src=x onerror=\"fetch('/v1/sessions')\">\n\n"+
			"行内 <script>alert(1)</script> 标签。\n")
	code, hdr, body := get(t, srv, "/wiki/topics/xss.md", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /wiki/topics/xss.md = %d", code)
	}
	csp := hdr.Get("Content-Security-Policy")
	if csp == artifactSandboxCSP {
		t.Fatalf("wiki 页面用了产物的沙箱 CSP: %q", csp)
	}
	for _, want := range []string{"default-src 'none'", "img-src 'self' data:",
		"style-src 'unsafe-inline'", "connect-src 'none'", "form-action 'self'",
		"frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP 缺 %q：%q", want, csp)
		}
	}
	if strings.Contains(csp, "script-src 'unsafe-inline'") {
		t.Fatalf("script-src 带了 'unsafe-inline'：%q", csp)
	}
	m := wikiCSPNonceRe.FindStringSubmatch(csp)
	if m == nil {
		t.Fatalf("CSP 里没有 script-src nonce：%q", csp)
	}
	nonce := m[1]
	// 页面自带的批注脚本带上本次请求的 nonce。
	if !strings.Contains(body, `<script nonce="`+nonce+`">`) {
		t.Fatal("页面自带的 <script> 没带 CSP nonce")
	}
	if n := strings.Count(body, "<script nonce="); n != 1 {
		t.Fatalf("页面上带 nonce 的脚本有 %d 个，期望 1 个", n)
	}
	// 正文里的脚本被转义成文字，一个 <script> 标签也留不下来。
	if strings.Contains(body, "<script>") || strings.Contains(body, "<img src=x") {
		t.Fatal("正文里的 raw HTML 被原样输出了")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("正文里的行内标签没有转义展示")
	}
	if !strings.Contains(body, "&lt;img src=x onerror=") {
		t.Fatal("正文里的 raw HTML 块没有转义展示")
	}
}

// TestWikiPageCSPNoncePerRequest 校验每次请求的 nonce 都不同，一个页面的 nonce 不能拿去放行另一页。
func TestWikiPageCSPNoncePerRequest(t *testing.T) {
	srv := wikiPageWithBody(t, "topics/xss.md", "# xss\n\n正文一段。\n")
	nonceOf := func() string {
		t.Helper()
		_, hdr, _ := get(t, srv, "/wiki/topics/xss.md", nil)
		m := wikiCSPNonceRe.FindStringSubmatch(hdr.Get("Content-Security-Policy"))
		if m == nil {
			t.Fatalf("CSP 里没有 nonce：%q", hdr.Get("Content-Security-Policy"))
		}
		return m[1]
	}
	a, b := nonceOf(), nonceOf()
	if a == b {
		t.Fatalf("两次请求的 nonce 相同：%q", a)
	}
	if len(a) < 16 {
		t.Fatalf("nonce 太短：%q", a)
	}
}

// TestWikiIndexNoCSP 校验 wiki 列表页不起 CSP：列表页正文里没有 agent 写的 HTML，
// 而它的脚本依赖内联，跟着 wiki 正文页一起收紧会把列表页的确认框弄哑。
func TestWikiIndexNoCSP(t *testing.T) {
	srv, _ := wikiWebServer(t)
	code, hdr, body := get(t, srv, "/wiki", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /wiki = %d", code)
	}
	if csp := hdr.Get("Content-Security-Policy"); csp != "" {
		t.Fatalf("/wiki 不该带 CSP，实际 %q", csp)
	}
	if !strings.Contains(body, "confirm(") {
		t.Fatal("/wiki 的内联脚本被弄丢了")
	}
}

// TestRenderEscapesRawHTML 校验渲染阶段既不输出 raw HTML 标签，也不像默认渲染器那样
// 把整块内容连文字一起丢掉。
func TestRenderEscapesRawHTML(t *testing.T) {
	out := string(renderWikiTitle("# T\n\n<div style=\"padding:10px\"><b>raw div</b>：红框在这里。</div>\n\n"+
		"行内 <script>alert(1)</script> 标签。\n", "T"))
	for _, bad := range []string{"<script>", "<img", "<div style=", "<b>raw div</b>"} {
		if strings.Contains(out, bad) {
			t.Fatalf("渲染结果里有未转义的 %q：%s", bad, out)
		}
	}
	if strings.Contains(out, "raw HTML omitted") {
		t.Fatalf("整块内容被丢掉了：%s", out)
	}
	for _, want := range []string{"raw div", "红框在这里。", "&lt;script&gt;alert(1)&lt;/script&gt;"} {
		if !strings.Contains(out, want) {
			t.Fatalf("渲染结果丢了 %q：%s", want, out)
		}
	}
	// GFM 表格与 chart 围栏不受影响。
	out = string(renderWiki("| a | b |\n|---|---|\n| 1 | 2 |\n\n```chart\n" +
		`{"type":"bar","labels":["a"],"values":[1]}` + "\n```\n"))
	if !strings.Contains(out, `<table data-a="`) || !strings.Contains(out, `class="chart"`) {
		t.Fatalf("表格或 chart 围栏坏了：%s", out)
	}
}

// TestTokenCookieSecure 校验 cookie 的 Secure 只在实际走 https 时加：
// 本地裸 http（README 里的 weave serve --addr 127.0.0.1:18080）加上会让登录失效。
func TestTokenCookieSecure(t *testing.T) {
	srv := testServer(t)
	login := func(mutate func(*http.Request)) string {
		t.Helper()
		form := withCSRFKey(url.Values{"token": {"s3cret"}, "next": {"/"}}, "")
		req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if mutate != nil {
			mutate(req)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("登录 = %d（%s）", rec.Code, rec.Body.String())
		}
		return rec.Header().Get("Set-Cookie")
	}
	// 裸 http：不带 Secure。
	if c := login(nil); strings.Contains(c, "Secure") {
		t.Fatalf("http 登录的 cookie 带了 Secure：%q", c)
	}
	// TLS 连接：带 Secure。
	if c := login(func(r *http.Request) { r.TLS = &tls.ConnectionState{} }); !strings.Contains(c, "Secure") {
		t.Fatalf("https 登录的 cookie 没带 Secure：%q", c)
	}
	// 反向代理终止 TLS：同样带 Secure。
	if c := login(func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }); !strings.Contains(c, "Secure") {
		t.Fatalf("代理转发的 https 登录没带 Secure：%q", c)
	}
	// 代理声明的是 http：不加，否则本地起在代理后面也同样登不上。
	if c := login(func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "http") }); strings.Contains(c, "Secure") {
		t.Fatalf("代理转发的 http 登录带了 Secure：%q", c)
	}
}

// TestTokenCookieSecureViaQuery 校验 ?token= 登录写 cookie 的那条路同样按 https 加 Secure。
func TestTokenCookieSecureViaQuery(t *testing.T) {
	srv := testServer(t)
	_, hdr, _ := get(t, srv, "/?token=s3cret", nil)
	if c := hdr.Get("Set-Cookie"); strings.Contains(c, "Secure") {
		t.Fatalf("http 上 ?token= 写的 cookie 带了 Secure：%q", c)
	}
	_, hdr, _ = get(t, srv, "/?token=s3cret", func(r *http.Request) { r.TLS = &tls.ConnectionState{} })
	if c := hdr.Get("Set-Cookie"); !strings.Contains(c, "Secure") {
		t.Fatalf("https 上 ?token= 写的 cookie 没带 Secure：%q", c)
	}
}
