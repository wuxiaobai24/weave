package weave

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// withCSRFValues 往表单里补上当前请求该带的令牌。
// 测试里的客户端按「已登录」形态跑：带 weave_token cookie，令牌就用它的值派生。
func withCSRFValues(srv *Server, form url.Values) url.Values {
	key := ""
	if srv.Token != "" {
		key = srv.Token
	}
	return withCSRFKey(form, key)
}

// withCSRFKey 用给定 key 派生令牌并塞进表单，登录前用空串。
func withCSRFKey(form url.Values, key string) url.Values {
	if form == nil {
		form = url.Values{}
	}
	form.Set("csrf", CSRFToken(key))
	return form
}

// withCSRF 返回补好令牌的表单，形态与 withCSRFValues 相同，供带 mutate 的辅助函数串联。
func withCSRF(srv *Server, form url.Values, _ func(*http.Request)) url.Values {
	return withCSRFValues(srv, form)
}

// postRaw 发一次原样表单 POST：不补令牌、可自定义 Origin，用来验证 CSRF 拦得住。
func postRaw(t *testing.T, srv *Server, target string, form url.Values, origin string) (int, http.Header, string) {
	t.Helper()
	req := httptest.NewRequest("POST", target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Header(), rec.Body.String()
}

// TestCSRFRejectsForeignOrigin 校验 Origin 不同源时 403，即使令牌正确。
func TestCSRFRejectsForeignOrigin(t *testing.T) {
	srv, _, _ := webServer(t)
	form := withCSRFValues(srv, url.Values{"theme": {"nord"}})
	code, _, body := postRaw(t, srv, settingsThemePath, form, "http://evil.com")
	if code != http.StatusForbidden {
		t.Fatalf("evil Origin = %d，期望 403", code)
	}
	if !strings.Contains(body, "CSRF token 无效") {
		t.Fatalf("403 body = %q", strings.TrimSpace(body))
	}
	// 同源的 Origin 放行。
	code, _, _ = postRaw(t, srv, settingsThemePath, form, "http://example.com")
	if code != http.StatusFound {
		t.Fatalf("同源 Origin = %d，期望 302", code)
	}
}

// TestCSRFRejectsMissingToken 校验不带令牌时 403，无论有没有 Origin。
func TestCSRFRejectsMissingToken(t *testing.T) {
	srv, _, _ := webServer(t)
	for _, origin := range []string{"", "http://evil.com"} {
		code, _, body := postRaw(t, srv, settingsThemePath, url.Values{"theme": {"nord"}}, origin)
		if code != http.StatusForbidden {
			t.Fatalf("origin=%q 无令牌 = %d，期望 403", origin, code)
		}
		if !strings.Contains(body, "CSRF token 无效") {
			t.Fatalf("origin=%q 403 body = %q", origin, strings.TrimSpace(body))
		}
	}
	// 令牌错但格式对同样拒绝。
	code, _, _ := postRaw(t, srv, settingsThemePath,
		url.Values{"theme": {"nord"}, "csrf": {"0123456789abcdef0123456789abcdef"}}, "")
	if code != http.StatusForbidden {
		t.Fatalf("错令牌 = %d，期望 403", code)
	}
}

// TestCSRFAcceptsValidToken 校验带正确令牌的写请求正常走完。
func TestCSRFAcceptsValidToken(t *testing.T) {
	srv, _, _ := webServer(t)
	code, hdr, _ := postRaw(t, srv, settingsThemePath,
		withCSRFValues(srv, url.Values{"theme": {"nord"}}), "http://example.com")
	if code != http.StatusFound || hdr.Get("Location") != "/settings" {
		t.Fatalf("带令牌 = %d %q", code, hdr.Get("Location"))
	}
	// 页面必须把令牌注入到表单里。
	_, _, body := get(t, srv, "/settings", nil)
	if !strings.Contains(body, `name="csrf" value="`+CSRFToken(srv.Token)+`"`) {
		t.Fatal("设置页没有注入 csrf 隐藏字段")
	}
}

// TestCSRFLeavesGetAlone 校验 GET/HEAD 不受 CSRF 影响。
func TestCSRFLeavesGetAlone(t *testing.T) {
	srv, _, _ := webServer(t)
	for _, target := range []string{"/", "/settings", "/wiki", "/inbox", "/reviews"} {
		code, _, _ := get(t, srv, target, func(r *http.Request) {
			r.Header.Set("Origin", "http://evil.com")
		})
		if code != http.StatusOK {
			t.Fatalf("GET %s 带 evil Origin = %d，期望 200", target, code)
		}
	}
}

// TestCSRFTokenDerivation 校验派生规则：HMAC-SHA256 + base64url，取前 32 字符，空 key 也稳定。
func TestCSRFTokenDerivation(t *testing.T) {
	if got := CSRFToken(""); len(got) != 32 {
		t.Fatalf("空 key 令牌长度 = %d", len(got))
	}
	if CSRFToken("") != CSRFToken("") {
		t.Fatal("空 key 令牌不稳定")
	}
	if CSRFToken("a") == CSRFToken("b") {
		t.Fatal("不同 key 派生出同一令牌")
	}
	if got := CSRFToken("s3cret"); got != CSRFToken("s3cret") || len(got) != 32 {
		t.Fatalf("令牌 = %q", got)
	}
	// 令牌字符集必须是 base64url（不含 + / =），否则写进 HTML 属性会被转义。
	for _, c := range CSRFToken("s3cret") {
		if !strings.ContainsRune("-_0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz", c) {
			t.Fatalf("令牌含 base64url 之外的字符 %q", c)
		}
	}
}
