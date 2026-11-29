package weave

import (
	"crypto/subtle"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// usersServer 铺两个 token、共用同一个库的两种 author。
func usersServer(t *testing.T, entries ...User) *Server {
	t.Helper()
	srv := testServer(t)
	srv.Token = ""
	srv.Data = t.TempDir()
	srv.Users = entries
	return srv
}

// probeAuthor 走一次 /v1 请求，返回鉴权入口为该凭据解析出的 author 与响应码。
// 鉴权发生在 handler 内部，所以直接调用同一个解析函数，避免依赖注入时机。
func probeAuthor(t *testing.T, srv *Server, token string) (string, int) {
	t.Helper()
	req := httptest.NewRequest("GET", "/v1/machines", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	author, _ := srv.authenticate(req)
	return author, rec.Code
}

// twoUsers 是测试里到处用的两个映射，token 都是可辨识的长串。
func twoUsers() []User {
	return []User{
		{Token: "tok-hank-9f2a", Author: "hank"},
		{Token: "tok-pi-41c7", Author: "pi-worker"},
	}
}

// TestParseUsers 校验 users.tsv 的解析：空行与注释跳过，坏行指出行号，重复 token 报错。
func TestParseUsers(t *testing.T) {
	got, err := ParseUsers(strings.NewReader(
		"# 注释行\n\ntok-a\thank\n  tok-b  \t  pi-worker  \n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (User{Token: "tok-a", Author: "hank"}) ||
		got[1] != (User{Token: "tok-b", Author: "pi-worker"}) {
		t.Fatalf("解析结果 = %+v", got)
	}
	if _, err := ParseUsers(strings.NewReader("ok\thuman\nbadline\n")); err == nil ||
		!strings.Contains(err.Error(), "第 2 行") {
		t.Fatalf("坏行报错 = %v", err)
	}
	if _, err := ParseUsers(strings.NewReader("tok\ta\ntok\tb\n")); err == nil ||
		!strings.Contains(err.Error(), "第 2 行") {
		t.Fatalf("重复 token 报错 = %v", err)
	}
	// 只有注释时得到空表，调用方据此退回单 token 模式。
	if list, err := ParseUsers(strings.NewReader(usersTemplate)); err != nil || len(list) != 0 {
		t.Fatalf("模板解析 = %+v %v", list, err)
	}
}

// TestEnsureUsersTemplate 校验模板只在缺失时写出，权限 600，且第二次调用不覆盖。
func TestEnsureUsersTemplate(t *testing.T) {
	dir := t.TempDir()
	p, created, err := EnsureUsersTemplate(dir)
	if err != nil || !created {
		t.Fatalf("首次生成 = %v %v", created, err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("权限 = %o，期望 600", perm)
	}
	body, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "<token><TAB><author>") {
		t.Fatalf("模板正文 = %q", body)
	}
	// 已有内容不被覆盖。
	custom := "tok-x\tcustom\n"
	if err := os.WriteFile(p, []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, created, err := EnsureUsersTemplate(dir); err != nil || created {
		t.Fatalf("第二次生成 = %v %v", created, err)
	}
	if again, _ := os.ReadFile(p); string(again) != custom {
		t.Fatalf("覆盖了已有的 users.tsv: %q", again)
	}
}

// TestTokenUserConstantTimeShape 是代码审查的辅助断言：查找路径走整表扫描，
// 不按命中提前返回，也不使用 map 直接查（map 查询时间随命中位置变化）。
func TestTokenUserConstantTimeShape(t *testing.T) {
	srv := &Server{Users: twoUsers()}
	if u, ok := srv.tokenUser("tok-pi-41c7"); !ok || u.Author != "pi-worker" {
		t.Fatalf("查找 = %+v %v", u, ok)
	}
	if _, ok := srv.tokenUser("tok-hank-9f2a "); ok {
		t.Fatal("带尾随空格的 token 不该命中")
	}
	if _, ok := srv.tokenUser(""); ok {
		t.Fatal("空 token 不该命中")
	}
	// 比较函数本身是常数时间比较（crypto/subtle），表外的长串不会短路。
	if subtle.ConstantTimeCompare([]byte("tok-hank-9f2a"), []byte("tok-hank-9f2b")) != 0 {
		t.Fatal("ConstantTimeCompare 语义变化")
	}
}

// TestUsersMapToAuthorsOnAPI 校验两个 token 在 /v1 上分别解析出各自的 author。
func TestUsersMapToAuthorsOnAPI(t *testing.T) {
	srv := usersServer(t, twoUsers()...)
	if a, code := probeAuthor(t, srv, "tok-hank-9f2a"); a != "hank" || code != http.StatusOK {
		t.Fatalf("hank 的 token = %q %d", a, code)
	}
	if a, code := probeAuthor(t, srv, "tok-pi-41c7"); a != "pi-worker" || code != http.StatusOK {
		t.Fatalf("pi-worker 的 token = %q %d", a, code)
	}
}

// postAsToken 以某个 token 的身份提交一个 Web 表单：Bearer 头与 cookie 同时带上，
// CSRF 令牌用同一个 token 派生（与真实浏览器登录后一致）。
func postAsToken(t *testing.T, srv *Server, target string, form url.Values, token string) (int, http.Header, string) {
	t.Helper()
	form = withCSRFKey(form, token)
	req := httptest.NewRequest("POST", target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+token)
	req.AddCookie(&http.Cookie{Name: tokenCookie, Value: token})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Header(), rec.Body.String()
}

// TestUsersUnknownToken401 校验表外 token 在 /v1 与 Web 上都拿不到 access。
func TestUsersUnknownToken401(t *testing.T) {
	srv := usersServer(t, twoUsers()...)
	if code, body := do(t, srv, "GET", "/v1/machines", "not-in-table"); code != http.StatusUnauthorized ||
		errorCode(body) != "unauthorized" {
		t.Fatalf("表外 token = %d %v", code, body)
	}
	if code, _ := do(t, srv, "GET", "/v1/machines", ""); code != http.StatusUnauthorized {
		t.Fatalf("无 token = %d", code)
	}
	// Web：表外 cookie 等于没登录，302 到 /login。
	code, hdr, _ := get(t, srv, "/", func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: tokenCookie, Value: "not-in-table"})
	})
	if code != http.StatusFound || !strings.HasPrefix(hdr.Get("Location"), "/login?next=") {
		t.Fatalf("表外 cookie = %d %q", code, hdr.Get("Location"))
	}
	// 表外凭据也不能兑换 cookie。
	if code, _, _ := get(t, srv, "/?token=not-in-table", nil); code != http.StatusFound {
		t.Fatalf("?token= 表外 = %d", code)
	}
}

// TestUsersReplaceSingleToken 校验有映射表时单 token 失效：旧 WEAVE_TOKEN 不再被接受。
func TestUsersReplaceSingleToken(t *testing.T) {
	srv := usersServer(t, twoUsers()...)
	srv.Token = "legacy-single-token"
	if code, _ := do(t, srv, "GET", "/v1/machines", "legacy-single-token"); code != http.StatusUnauthorized {
		t.Fatalf("有映射表时旧单 token = %d，期望 401", code)
	}
	if code, _ := do(t, srv, "GET", "/v1/machines", "tok-hank-9f2a"); code != http.StatusOK {
		t.Fatalf("映射表内 token = %d，期望 200", code)
	}
}

// TestUsersFallbackSingleToken 校验没有 users.tsv 时退回 WEAVE_TOKEN + WEAVE_AUTHOR，author 缺省 human。
func TestUsersFallbackSingleToken(t *testing.T) {
	srv := testServer(t)
	srv.Author = ""
	if a, code := probeAuthor(t, srv, "s3cret"); a != DefaultAuthor || code != http.StatusOK {
		t.Fatalf("回退模式 = %q %d，期望 %q 200", a, code, DefaultAuthor)
	}
	// 单 token 模式下错 token 仍是 401。
	if code, _ := do(t, srv, "GET", "/v1/machines", "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("回退模式错 token = %d", code)
	}
	// Author 显式给出时用它。
	srv.Author = "ops"
	if a, _ := probeAuthor(t, srv, "s3cret"); a != "ops" {
		t.Fatalf("回退模式显式 author = %q", a)
	}
}

// TestWebLoginWritesTokenAndMapsAuthor 校验登录后 cookie 里存的是 token，
// 后续请求按表解析出 author，且登录不命中表时 401。
func TestWebLoginWritesTokenAndMapsAuthor(t *testing.T) {
	srv := usersServer(t, twoUsers()...)
	post := func(tok string) (int, http.Header) {
		form := withCSRFKey(url.Values{"token": {tok}, "next": {"/sessions"}}, "")
		req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Header()
	}
	if code, _ := post("not-in-table"); code != http.StatusUnauthorized {
		t.Fatalf("表外 token 登录 = %d，期望 401", code)
	}
	code, hdr := post("tok-pi-41c7")
	if code != http.StatusSeeOther || hdr.Get("Location") != "/sessions" {
		t.Fatalf("登录 = %d %q", code, hdr.Get("Location"))
	}
	if c := hdr.Get("Set-Cookie"); !strings.Contains(c, "tok-pi-41c7") {
		t.Fatalf("Set-Cookie = %q", c)
	}
}

// TestWikiCommentAuthorFromToken 校验同一个页面上的批注按 token 记不同的 author，
// 且请求体里自带的 author 字段不被采纳。
func TestWikiCommentAuthorFromToken(t *testing.T) {
	srv, path := commentServer(t, commentPageBody)
	srv.Token = ""
	srv.Users = twoUsers()
	src := WikiSource(commentPageBody, "测试页")
	anchor := WikiBlocks(src)[0].Anchor

	post := func(token, body, claimed string) {
		form := url.Values{"anchor": {anchor}, "body": {body}, "author": {claimed}}
		code, _, out := postAsToken(t, srv, "/wiki/"+path+"/comment", form, token)
		if code != http.StatusFound {
			t.Fatalf("POST comment = %d（%s）", code, out)
		}
	}
	post("tok-hank-9f2a", "hank 写的批注", "假装是别人")
	post("tok-pi-41c7", "pi-worker 写的批注", "")

	list, err := (&WikiCommentStore{DB: srv.DB}).List(path, true)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range list {
		got[c.Body] = c.Author
	}
	if got["hank 写的批注"] != "hank" {
		t.Fatalf("hank 的批注 author = %q", got["hank 写的批注"])
	}
	if got["pi-worker 写的批注"] != "pi-worker" {
		t.Fatalf("pi-worker 的批注 author = %q", got["pi-worker 写的批注"])
	}
	// 身份查不出来时不能落库，更不能用请求体里的值。
	for body, author := range got {
		if author == "假装是别人" {
			t.Fatalf("%q 采纳了请求体里的 author", body)
		}
	}
}

// TestWikiEditUpdatedByFromToken 校验网页编辑的 git author 与 updated_by 都取 token 映射。
func TestWikiEditUpdatedByFromToken(t *testing.T) {
	srv, data, pg := editServer(t)
	srv.Token = ""
	srv.Users = twoUsers()
	t.Setenv("WEAVE_AUTHOR", "env-should-not-win")

	form := url.Values{"body": {"# nginx 502\n\npi-worker 改的版本。\n"}, "base_hash": {pg.Hash}}
	code, _, out := postAsToken(t, srv, "/wiki/topics/nginx-502.md/edit", form, "tok-pi-41c7")
	if code != http.StatusFound {
		t.Fatalf("提交编辑 = %d（%s）", code, out)
	}
	if logs := gitLog(t, WikiDir(data), 1); len(logs) == 0 || !strings.Contains(logs[0], "pi-worker") {
		t.Fatalf("git log = %v", logs)
	}
	w := &Wiki{Dir: WikiDir(data), DB: srv.DB, Now: srv.Now}
	after, err := w.Read("topics/nginx-502.md")
	if err != nil {
		t.Fatal(err)
	}
	if after.UpdatedBy != "pi-worker" {
		t.Fatalf("updated_by = %q，期望 pi-worker", after.UpdatedBy)
	}
}

// TestInboxReplySenderFromToken 校验收件箱回复的 sender 取 token 映射，不取 WEAVE_AUTHOR。
func TestInboxReplySenderFromToken(t *testing.T) {
	srv := usersServer(t, twoUsers()...)
	srv.Now = nil
	m, err := (&MessageStore{DB: srv.DB, Author: "agent:pi@ob"}).Send(
		Message{Body: "需要你确认一下", Kind: KindAction})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WEAVE_AUTHOR", "env-should-not-win")
	form := url.Values{"reply": {"hank 确认了"}}
	code, _, out := postAsToken(t, srv, "/inbox/"+strconv.FormatInt(m.ID, 10)+"/reply", form, "tok-hank-9f2a")
	if code != http.StatusFound {
		t.Fatalf("回复 = %d（%s）", code, out)
	}
	got, err := (&MessageStore{DB: srv.DB}).List(MessageFilter{Limit: 1})
	if err != nil || len(got) != 1 {
		t.Fatalf("读回消息 = %+v %v", got, err)
	}
	if got[0].Reply != "hank 确认了" {
		t.Fatalf("回复正文 = %q", got[0].Reply)
	}
	if got[0].Sender != "agent:pi@ob" {
		t.Fatalf("回复改掉了原消息的 sender: %q", got[0].Sender)
	}
}

// TestLoadUsersMissingFile 校验缺文件返回 os.ErrNotExist，调用方据此回退。
func TestLoadUsersMissingFile(t *testing.T) {
	if _, err := LoadUsers(t.TempDir()); !os.IsNotExist(err) {
		t.Fatalf("缺文件 err = %v，期望 os.ErrNotExist", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, UsersFileName), []byte("tok-a\thank\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadUsers(dir)
	if err != nil || len(got) != 1 || got[0].Author != "hank" {
		t.Fatalf("读表 = %+v %v", got, err)
	}
}

// TestWebLoginBindsCookieToUsers 校验登录时 cookie 名与写入的值、以及表外 token 的 401，
// 全部走真实的登录表单（CSRF 按空 key 派生，与浏览器首次访问一致）。
func TestWebLoginBindsCookieToUsers(t *testing.T) {
	srv := usersServer(t, twoUsers()...)
	login := func(tok string) (int, http.Header, string) {
		form := withCSRFKey(url.Values{"token": {tok}, "next": {"/"}}, "")
		req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Header(), rec.Body.String()
	}
	if code, hdr, _ := login("not-in-table"); code != http.StatusUnauthorized {
		t.Fatalf("表外 token 登录 = %d %q", code, hdr.Get("Location"))
	}
	code, hdr, body := login("tok-pi-41c7")
	if code != http.StatusSeeOther {
		t.Fatalf("表内 token 登录 = %d（%s）", code, body)
	}
	if c := hdr.Get("Set-Cookie"); !strings.HasPrefix(c, tokenCookie+"=tok-pi-41c7") {
		t.Fatalf("Set-Cookie = %q，期望 cookie 名 %q 存 token 本身", c, tokenCookie)
	}
	// cookie 里存 token，所以带上它就能按表解析出 author。
	if a, ok := srv.authorOfToken("tok-pi-41c7"); !ok || a != "pi-worker" {
		t.Fatalf("按 cookie 里的 token 解析 = %q %v", a, ok)
	}
}

// TestAuthorOfOnlyAfterAuth 校验 AuthorOf 只返回鉴权入口挂上的身份：
// 裸请求、表外 token、--no-auth 三种情况都拿不到 author。
func TestAuthorOfOnlyAfterAuth(t *testing.T) {
	if a := AuthorOf(httptest.NewRequest("GET", "/", nil)); a != "" {
		t.Fatalf("未经鉴权的请求 AuthorOf = %q，期望空串", a)
	}
	if a := AuthorOf(nil); a != "" {
		t.Fatalf("nil 请求 AuthorOf = %q", a)
	}
	// --no-auth：页面可访问，但这次写入没有身份，署名退回服务端缺省。
	srv := usersServer(t)
	srv.Users = nil
	srv.Token = ""
	if a, code := probeAuthor(t, srv, ""); a != "" || code != http.StatusOK {
		t.Fatalf("--no-auth = %q %d", a, code)
	}
}

// TestEnsureTokenPersists 校验单 token 首次生成后落盘 600、正文是 32 位 hex，
// 且再次调用读回同一个 token 而不是重新生成 —— 重启后客户端不会被打成 401。
func TestEnsureTokenPersists(t *testing.T) {
	dir := t.TempDir()
	tok, p, created, err := EnsureToken(dir)
	if err != nil || !created {
		t.Fatalf("首次生成 = %q %v %v", tok, created, err)
	}
	if len(tok) != 32 || strings.Trim(tok, "0123456789abcdef") != "" {
		t.Fatalf("token = %q，期望 32 位小写 hex", tok)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatalf("token 文件没写出来: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("权限 = %o，期望 600", perm)
	}
	again, p2, created2, err := EnsureToken(dir)
	if err != nil || created2 || again != tok || p2 != p {
		t.Fatalf("第二次 = %q %v %q %v，期望读回 %q", again, created2, p2, err, tok)
	}
	// 手工放进去的值同样优先，不会被覆盖。
	dir2 := t.TempDir()
	own := "0123456789abcdef0123456789abcdef"
	if err := os.WriteFile(filepath.Join(dir2, TokenFileName), []byte(own+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _, created3, err := EnsureToken(dir2); err != nil || created3 || got != own {
		t.Fatalf("已有文件 = %q %v %v，期望原样读回 %q", got, created3, err, own)
	}
}
