package weave

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// webServer 在临时库里铺会话，并把时钟固定在 2026-01-01，让时间线可复现。
// 返回的第二个值是最新的会话 id，第三个值是含 tool 事件的会话 id。
func webServer(t *testing.T) (*Server, int64, int64) {
	t.Helper()
	srv := testServer(t)
	// 页面内容与鉴权无关，这里按 --no-auth 形态跑，鉴权单独在 TestWebAuth 里测。
	srv.Token = ""
	srv.Now = func() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local) }
	var newest, withTool int64
	if err := srv.DB.QueryRow(`SELECT id FROM sessions ORDER BY started_at DESC, id DESC LIMIT 1`).
		Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if err := srv.DB.QueryRow(`SELECT DISTINCT sid FROM events
		WHERE kind IN ('tool_call','tool_result') ORDER BY sid LIMIT 1`).
		Scan(&withTool); err != nil {
		t.Fatal(err)
	}
	return srv, newest, withTool
}

// get 发一次 GET，返回状态码、响应头与响应体文本。
func get(t *testing.T, srv *Server, target string, mutate func(*http.Request)) (int, http.Header, string) {
	t.Helper()
	req := httptest.NewRequest("GET", target, nil)
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Header(), rec.Body.String()
}

// TestWebTimelineRendersToday 校验 `/` 默认近 3 天、含当天会话条目与窗口切换。
func TestWebTimelineRendersToday(t *testing.T) {
	srv, id, _ := webServer(t)
	code, hdr, body := get(t, srv, "/", nil)
	if code != http.StatusOK {
		t.Fatalf("GET / = %d", code)
	}
	if ct := hdr.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	for _, want := range []string{`class="sess card`, "/s/" + strconv.FormatInt(id, 10),
		`href="/?days=1"`, `href="/?days=3"`, `href="/?days=7"`, `href="/?days=0"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("GET / 缺 %q", want)
		}
	}
	// 默认档位是「近 3 天」。
	if sw := switchBlock(body); strings.Count(sw, `class="on"`) != 1 ||
		!strings.Contains(sw, `class="on" href="/?days=3"`) {
		t.Fatalf("窗口档位没有只高亮近 3 天: %s", sw)
	}
	// 页面不得引用任何外部资源。
	if m := externalRef.FindAllString(body, -1); len(m) > 0 {
		t.Fatalf("页面引用了外部资源: %v", m)
	}
	// 全部档位同样能出条目；窗口内没有活动时只出提示。
	if _, _, body := get(t, srv, "/?days=0", nil); !strings.Contains(body, `class="sess`) {
		t.Fatal("days=0 没有列出会话")
	}
	if _, err := srv.DB.Exec(`UPDATE sessions SET started_at='2000-01-01T00:00:00.000000Z',
		ended_at='2000-01-01T01:00:00.000000Z'`); err != nil {
		t.Fatal(err)
	}
	if _, _, body := get(t, srv, "/?days=1", nil); strings.Contains(body, `class="sess`) {
		t.Fatal("days=1 窗口里不该有 2000 年的会话")
	}
	if code, _, _ := get(t, srv, "/?days=bad", nil); code != http.StatusBadRequest {
		t.Fatalf("非法 days = %d", code)
	}
}

// externalRef 匹配 CDN / 字体类外部引用。
var externalRef = regexp.MustCompile(`https?://(cdn|unpkg|fonts)`)

// TestWebSessionsList 校验会话列表能列出会话、支持 limit 与过滤。
func TestWebSessionsList(t *testing.T) {
	srv, id, _ := webServer(t)
	code, _, body := get(t, srv, "/sessions?limit=1", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /sessions = %d", code)
	}
	if n := strings.Count(body, `class="srow`); n != 1 {
		t.Fatalf("limit=1 渲染了 %d 条", n)
	}
	if !strings.Contains(body, "/s/"+strconv.FormatInt(id, 10)) {
		t.Fatalf("列表缺会话链接")
	}
	_, _, body = get(t, srv, "/sessions?machine=nope", nil)
	if strings.Contains(body, `class="srow`) {
		t.Fatal("machine=nope 仍列出了会话")
	}
	if code, _, _ := get(t, srv, "/sessions?since=7x", nil); code != http.StatusBadRequest {
		t.Fatalf("非法 since = %d", code)
	}
}

// TestWebSessionDetail 校验详情含元信息、消息与 tool 折叠。
func TestWebSessionDetail(t *testing.T) {
	srv, _, toolID := webServer(t)
	path := "/s/" + strconv.FormatInt(toolID, 10)
	code, _, body := get(t, srv, path, nil)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, code)
	}
	for _, want := range []string{`class="tl-item tl-user" id="e0"`, `class="smeta"`, "testbox",
		"pi", "/proj", `class="tl-item tl-assistant"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("%s 缺 %q", path, want)
		}
	}
	// fixture 里的 toolResult 必须折叠进工具组。
	if !strings.Contains(body, `<details class="tl-tools">`) ||
		!strings.Contains(body, `次工具`) {
		t.Fatalf("%s 里 tool 消息没有折叠", path)
	}
	if code, _, _ := get(t, srv, "/s/999999", nil); code != http.StatusNotFound {
		t.Fatalf("不存在的会话 = %d", code)
	}
}

// TestWebSearchHighlight 校验高亮、转义与缺参行为。
func TestWebSearchHighlight(t *testing.T) {
	srv, _, _ := webServer(t)
	code, _, body := get(t, srv, "/search?q="+url.QueryEscape("超时"), nil)
	if code != http.StatusOK {
		t.Fatalf("GET /search = %d", code)
	}
	if !strings.Contains(body, "<mark>超时</mark>") {
		t.Fatalf("搜索页没有 <mark> 高亮")
	}
	if !strings.Contains(body, `<li class="hit">`) {
		t.Fatalf("搜索页没有命中条目")
	}
	// 无 q 时只出表单，仍然 200。
	if code, _, body := get(t, srv, "/search", nil); code != http.StatusOK ||
		strings.Contains(body, `<mark>`) {
		t.Fatalf("空 q = %d 有 mark=%v", code, strings.Contains(body, `<mark>`))
	}
}

// TestHighlightEscapes 校验高亮不会把原文里的标签带进页面。
func TestHighlightEscapes(t *testing.T) {
	got := string(highlight(`<script>alert(1)</script> 超时`, "超时"))
	if strings.Contains(got, "<script>") {
		t.Fatalf("原文标签未被转义: %s", got)
	}
	if !strings.Contains(got, "&lt;script&gt;") || !strings.Contains(got, "<mark>超时</mark>") {
		t.Fatalf("转义或高亮缺失: %s", got)
	}
	// 命中的词本身也要转义，不能因为命中就原样输出。
	got = string(highlight(`a<b>c`, "<b>"))
	if strings.Contains(got, "<b>") {
		t.Fatalf("命中词未转义: %s", got)
	}
	if got != "a<mark>&lt;b&gt;</mark>c" {
		t.Fatalf("命中词高亮 = %q", got)
	}
	// 大小写不敏感，但保留原文大小写。
	if got := string(highlight("Timeout TIMEOUT", "timeout")); strings.Count(got, "<mark>") != 2 {
		t.Fatalf("大小写不敏感高亮 = %q", got)
	}
	// 多词查询逐词高亮：命中不一定相邻。
	if got := string(highlight("nginx 把 502 报出来", "nginx 502")); strings.Count(got, "<mark>") != 2 {
		t.Fatalf("多词高亮 = %q", got)
	}
}

// TestWebAuth 校验 cookie 登录、302 跳转与开放重定向防护。
func TestWebAuth(t *testing.T) {
	srv := testServer(t)
	if code, hdr, _ := get(t, srv, "/", nil); code != http.StatusFound ||
		hdr.Get("Location") != "/login?next=%2F" {
		t.Fatalf("未登录 GET / = %d %q", code, hdr.Get("Location"))
	}
	// ?token= 有效则写 cookie 并跳回同一地址。
	code, hdr, _ := get(t, srv, "/search?q=x&token=s3cret", nil)
	if code != http.StatusFound || hdr.Get("Location") != "/search?q=x" {
		t.Fatalf("?token= = %d %q", code, hdr.Get("Location"))
	}
	if c := hdr.Get("Set-Cookie"); !strings.Contains(c, "weave_token=s3cret") {
		t.Fatalf("Set-Cookie = %q", c)
	}
	// cookie 有效则放行。
	code, _, _ = get(t, srv, "/", func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: tokenCookie, Value: "s3cret"})
	})
	if code != http.StatusOK {
		t.Fatalf("带 cookie GET / = %d", code)
	}
	// Bearer 同样能在页面上放行，Bearer 逻辑对 /v1 不变。
	if code, _, _ := get(t, srv, "/", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer s3cret")
	}); code != http.StatusOK {
		t.Fatalf("Bearer GET / = %d", code)
	}
	// 登录表单：错 token 401，对的写 cookie 并 303。
	post := func(tok, next string) (int, http.Header) {
		// 登录表单在未登录时渲染，令牌用空串作 key 派生。
		form := withCSRFKey(url.Values{"token": {tok}, "next": {next}}, "")
		req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Header()
	}
	if code, _ := post("wrong", "/"); code != http.StatusUnauthorized {
		t.Fatalf("错 token = %d", code)
	}
	code, hdr = post("s3cret", "/sessions")
	if code != http.StatusSeeOther || hdr.Get("Location") != "/sessions" {
		t.Fatalf("正确 token = %d %q", code, hdr.Get("Location"))
	}
	// next 只接受站内路径。
	for _, bad := range []string{"//evil.example", "http://evil.example/", ""} {
		if _, hdr := post("s3cret", bad); hdr.Get("Location") != "/" {
			t.Fatalf("next=%q 跳到了 %q", bad, hdr.Get("Location"))
		}
	}
}

// TestWebNoAuth 校验 --no-auth（Token 为空）时页面直接可访问。
func TestWebNoAuth(t *testing.T) {
	srv := testServer(t)
	srv.Token = ""
	if code, _, _ := get(t, srv, "/", nil); code != http.StatusOK {
		t.Fatalf("no-auth GET / = %d", code)
	}
}

// TestWebSessionIDParse 校验 /s/{id} 解析。
func TestWebSessionIDParse(t *testing.T) {
	if id, ok := webSessionID("/s/475"); !ok || id != 475 {
		t.Fatalf("webSessionID(/s/475) = %d %v", id, ok)
	}
	for _, p := range []string{"/s", "/s/", "/s/abc", "/s/1/2", "/s/0", "/sessions"} {
		if _, ok := webSessionID(p); ok {
			t.Fatalf("webSessionID(%q) 应失败", p)
		}
	}
}

// TestAPIPathsStayJSON 校验 /v1 路径仍走 JSON + Bearer，没被 Web 层接管。
func TestAPIPathsStayJSON(t *testing.T) {
	srv := testServer(t)
	code, body := do(t, srv, "GET", "/v1/sessions?limit=1", "s3cret")
	if code != http.StatusOK || body["total"] == nil {
		t.Fatalf("/v1/sessions = %d %v", code, body)
	}
	if code, _, _ := get(t, srv, "/v1/sessions", nil); code != http.StatusUnauthorized {
		t.Fatalf("无 Bearer 的 /v1/sessions = %d", code)
	}
}

// TestWebNavHighlight 校验顶栏高亮当前页，且任何一个页面只高亮一项。
func TestWebNavHighlight(t *testing.T) {
	srv, id, _ := webServer(t)
	for path, want := range map[string]string{
		"/":                               `href="/"`,
		"/sessions":                       `href="/sessions"`,
		"/s/" + strconv.FormatInt(id, 10): `href="/sessions"`,
		"/wiki":                           `href="/wiki"`,
		"/reviews":                        `href="/reviews"`,
		"/inbox":                          `href="/inbox"`,
	} {
		code, _, body := get(t, srv, path, nil)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, code)
		}
		if n := strings.Count(navBlock(body), `class="on"`); n != 1 {
			t.Fatalf("%s 高亮了 %d 项", path, n)
		}
		if !strings.Contains(navBlock(body), `class="on" `+want) {
			t.Fatalf("%s 没有高亮 %s", path, want)
		}
	}
}

// switchBlock 取出时间线档位那一块，避开导航里的 class="on"。
func switchBlock(body string) string {
	i := strings.Index(body, `<div class="switch">`)
	if i < 0 {
		return ""
	}
	j := strings.Index(body[i:], "</div>")
	if j < 0 {
		return ""
	}
	return body[i : i+j]
}

// navBlock 取出顶栏 <nav> 里的内容，避开时间线日期切换上的 class="on"。
func navBlock(body string) string {
	i := strings.Index(body, "<nav>")
	if i < 0 {
		return ""
	}
	j := strings.Index(body[i:], "</nav>")
	if j < 0 {
		return ""
	}
	return body[i : i+j]
}

// cssRule 取出样式表里第一条 sel{...} 的声明，避开媒体查询里的同名变体。
func cssRule(css, sel string) string {
	i := strings.Index(css, sel+"{")
	if i < 0 {
		return ""
	}
	j := strings.Index(css[i:], "}")
	if j < 0 {
		return ""
	}
	return css[i : i+j]
}

// TestWebNavNoWrap 校验顶栏导航项不换行、数字角标是绝对定位的小上标。
// t-20 把角标塞进带 padding 的圆角块，412px 下 nav 被撑坏，这里把形状钉住。
func TestWebNavNoWrap(t *testing.T) {
	srv, _, _ := webServer(t)
	srv.Data = t.TempDir()
	if _, err := (&Wiki{Dir: WikiDir(srv.Data), DB: srv.DB, Now: srv.Now}).Write(
		WriteOpts{Path: "topics/w.md", Body: "# w\n\n没有 sources 的正文。\n"}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/wiki"} {
		code, _, body := get(t, srv, path, nil)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, code)
		}
		block := navBlock(body)
		if block == "" {
			t.Fatalf("%s 没有顶栏 nav", path)
		}
		if strings.Contains(block, "<br") {
			t.Fatalf("%s 的 nav 里有 <br>: %q", path, block)
		}
		if !strings.Contains(block, `<span class="badge">1</span>`) {
			t.Fatalf("%s 的 wiki 项没有角标: %q", path, block)
		}
	}
	// 角标不占宽度、不撑高：nav 项相对定位 + nowrap，角标绝对定位 16px。
	if r := cssRule(webCSS, ".top nav a"); !strings.Contains(r, "white-space:nowrap") ||
		!strings.Contains(r, "position:relative") {
		t.Fatalf(".top nav a 缺 nowrap 或 relative: %q", r)
	}
	if r := cssRule(webCSS, ".top nav .badge"); !strings.Contains(r, "position:absolute") ||
		!strings.Contains(r, "width:16px") || !strings.Contains(r, "height:16px") {
		t.Fatalf(".top nav .nb 不是绝对定位的 16px 上标: %q", r)
	}
	// 窄屏放不下时横向滚动，不换行。
	if r := cssRule(webCSS, "@media (max-width:520px)"); !strings.Contains(r, "overflow-x:auto") {
		t.Fatalf("窄屏 nav 没有横向滚动: %q", r)
	}
	if r := cssRule(webCSS, "@media (max-width:760px)"); strings.Contains(r, ".top nav") {
		t.Fatalf("760px 断点仍在改 nav 布局: %q", r)
	}
}

// TestCardTitleClamp 校验卡片标题在页面上不超过 cardTitleRunes+1 个字符，
// 详情页仍保留全文。
func TestCardTitleClamp(t *testing.T) {
	long := strings.Repeat("长", cardTitleRunes+40)
	srv, id, _ := webServer(t)
	if _, err := srv.DB.Exec(`UPDATE sessions SET title=? WHERE id=?`, long, id); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/sessions", "/?days=0"} {
		_, _, body := get(t, srv, path, nil)
		hits := regexp.MustCompile(`class="(?:cname"><a|sname") href="/s/\d+">([^<]*)`).FindAllStringSubmatch(body, -1)
		if len(hits) == 0 {
			t.Fatalf("%s 没有卡片标题", path)
		}
		for _, m := range hits {
			if n := len([]rune(m[1])); n > cardTitleRunes+1 {
				t.Fatalf("%s 有 %d 字符的标题 %q", path, n, m[1])
			}
		}
	}
	// 详情页 h1 用票号规则改写，原文完整留在 title 属性里。
	_, _, body := get(t, srv, "/s/"+strconv.FormatInt(id, 10), nil)
	if !strings.Contains(body, `title="`+long+`"`) {
		t.Fatal("详情页丢了原文标题")
	}
}

// TestWebEmbedsNoExternal 校验渲染外层本身不含外部引用。
func TestWebEmbedsNoExternal(t *testing.T) {
	for name, tmpl := range map[string]*template.Template{
		"timeline": webTmplTimeline, "sessions": webTmplSessions,
		"session": webTmplSession, "search": webTmplSearch, "login": webTmplLogin,
		"inbox": webTmplInbox,
	} {
		if strings.Contains(tmpl.Tree.Root.String(), "https://") ||
			strings.Contains(tmpl.Tree.Root.String(), "http://") {
			t.Fatalf("%s 模板里出现了绝对 URL", name)
		}
	}
	if strings.Contains(webCSS, "url(") || strings.Contains(webCSS, "@import") {
		t.Fatal("CSS 里有外部资源引用")
	}
}

// TestWebThemeSelection 校验 data-theme 与配色块按 ?theme= / cookie 选择，
// 且页面上不出现别的主题的色值。
func TestWebThemeSelection(t *testing.T) {
	srv, _, _ := webServer(t)
	cases := []struct{ theme, bg string }{
		{"catppuccin-mocha", "#11111b"},
		{"catppuccin-latte", "#eff1f5"},
		{"tokyo-night", "#16161e"},
		{"nord", "#2e3440"},
		{"gruvbox", "#1d2021"},
		{"solarized-light", "#fdf6e3"},
		{"flexoki-light", "#FFFCF0"},
		{"flexoki-dark", "#100F0F"},
	}
	seen := map[string]bool{}
	for _, c := range cases {
		code, _, body := get(t, srv, "/?theme="+c.theme, nil)
		if code != http.StatusOK {
			t.Fatalf("?theme=%s = %d", c.theme, code)
		}
		if !strings.Contains(body, `data-theme="`+c.theme+`"`) {
			t.Fatalf("?theme=%s 没写进 data-theme", c.theme)
		}
		if !strings.Contains(body, "--bg:"+c.bg) {
			t.Fatalf("?theme=%s 缺少 --bg:%s", c.theme, c.bg)
		}
		if seen[c.bg] {
			t.Fatalf("主题 %s 的 --bg 与别的主题重复", c.theme)
		}
		seen[c.bg] = true
		// 每套主题只产自己那一块，别的主题的底色不该出现在响应里。
		for _, other := range cases {
			if other.theme != c.theme && strings.Contains(body, "--bg:"+other.bg) {
				t.Fatalf("?theme=%s 的响应里混进了 %s 的色值", c.theme, other.theme)
			}
		}
	}
	// 无参数、无 cookie 时是 auto，交给两个媒体查询。
	code, _, body := get(t, srv, "/", nil)
	if code != http.StatusOK || !strings.Contains(body, `data-theme="auto"`) {
		t.Fatalf("默认 GET / = %d", code)
	}
	if !strings.Contains(body, `@media (prefers-color-scheme: dark)`) ||
		!strings.Contains(body, `@media (prefers-color-scheme: light)`) ||
		!strings.Contains(body, "--bg:#11111b") || !strings.Contains(body, "--bg:#FFFCF0") {
		t.Fatal("auto 模式缺少 prefers-color-scheme 的两个变量块")
	}
	// cookie 生效，?theme= 优先于 cookie，非法值退回 auto。
	code, _, body = get(t, srv, "/", func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: themeCookie, Value: "nord"})
	})
	if code != http.StatusOK || !strings.Contains(body, `data-theme="nord"`) {
		t.Fatalf("cookie nord = %d", code)
	}
	_, _, body = get(t, srv, "/?theme=gruvbox", func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: themeCookie, Value: "nord"})
	})
	if !strings.Contains(body, `data-theme="gruvbox"`) {
		t.Fatal("?theme= 没有覆盖 cookie")
	}
	_, _, body = get(t, srv, "/?theme=nope", func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: themeCookie, Value: "nope"})
	})
	if !strings.Contains(body, `data-theme="auto"`) {
		t.Fatal("非法主题名没有退回 auto")
	}
}

// TestWebThemeSettingsPage 校验 /settings 列出 9 个选项并标记当前主题，
// POST 合法值写 cookie 后 302，非法值 400。
func TestWebThemeSettingsPage(t *testing.T) {
	srv, _, _ := webServer(t)
	code, _, body := get(t, srv, "/settings", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /settings = %d", code)
	}
	if n := strings.Count(body, "data-theme-opt="); n != len(themes)+1 {
		t.Fatalf("设置页选项数 = %d，期望 %d", n, len(themes)+1)
	}
	for _, th := range themes {
		if !strings.Contains(body, `data-theme-opt="`+th.Name+`"`) {
			t.Fatalf("设置页缺 %s", th.Name)
		}
	}
	if !strings.Contains(body, `data-theme-opt="auto" class="on"`) {
		t.Fatal("默认主题不是 auto")
	}
	post := func(form url.Values) (int, http.Header, string) {
		form = withCSRFValues(srv, form)
		req := httptest.NewRequest("POST", settingsThemePath, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Header(), rec.Body.String()
	}
	code, hdr, _ := post(url.Values{"theme": {"tokyo-night"}})
	if code != http.StatusFound || hdr.Get("Location") != "/settings" {
		t.Fatalf("POST 合法主题 = %d %q", code, hdr.Get("Location"))
	}
	c := hdr.Get("Set-Cookie")
	for _, want := range []string{themeCookie + "=tokyo-night", "Max-Age=2592000", "SameSite=Lax"} {
		if !strings.Contains(c, want) {
			t.Fatalf("Set-Cookie %q 缺 %q", c, want)
		}
	}
	if strings.Contains(strings.ToLower(c), "httponly") {
		t.Fatalf("Set-Cookie %q 不该带 HttpOnly", c)
	}
	if code, _, _ := post(url.Values{"theme": {"no-such-theme"}}); code != http.StatusBadRequest {
		t.Fatalf("POST 非法主题 = %d", code)
	}
	// 登录页也要带主题。
	code, _, body = get(t, srv, "/login?theme=nord", nil)
	if code != http.StatusOK || !strings.Contains(body, `data-theme="nord"`) {
		t.Fatalf("GET /login = %d", code)
	}
}

// TestWebThemeCSSNoExternal 校验主题变量块同样不含外部引用。
func TestWebThemeCSSNoExternal(t *testing.T) {
	for _, name := range append([]string{themeAuto}, themeNames()...) {
		css := themeCSS(name)
		if strings.Contains(css, "url(") || strings.Contains(css, "@import") || strings.Contains(css, "http") {
			t.Fatalf("%s 的主题 CSS 有外部资源引用", name)
		}
	}
}
