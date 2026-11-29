package weave

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
)

// csrfMsg 是派生令牌时固定拼在 key 后面的消息。
const csrfMsg = "weave-csrf"

// csrfError 是校验失败时写给浏览器的提示。
const csrfError = "CSRF token 无效，请刷新页面重试"

// CSRFToken 用会话 cookie 值派生表单令牌：base64url(HMAC-SHA256(key, csrfMsg))[:32]。
// 服务端不存任何状态，cookie 一变令牌就跟着变。
func CSRFToken(key string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(csrfMsg))
	s := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if len(s) > 32 {
		return s[:32]
	}
	return s
}

// csrfKey 取派生用的密钥：登录后是 weave_token cookie 的值，登录前 cookie 还没写，用空串。
func csrfKey(r *http.Request) string {
	if r == nil {
		return ""
	}
	c, err := r.Cookie(tokenCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

// CSRFFor 返回本次请求的页面表单该带的隐藏字段值。
func CSRFFor(r *http.Request) string { return CSRFToken(csrfKey(r)) }

// sameOrigin 用 Origin 头判断请求是否来自本站；没有 Origin 的请求（curl / CLI）放行。
// 只比 Host 不比 scheme：线上 hub 常挂在反向代理后面，TLS 在代理处终止。
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// checkCSRF 是全部 Web 写入口的双保险：先看 Origin，再比对表单里的派生令牌。
// 不通过时写 403 并返回 false，调用方直接 return。
func (s *Server) checkCSRF(w http.ResponseWriter, r *http.Request) bool {
	if !sameOrigin(r) {
		http.Error(w, csrfError, http.StatusForbidden)
		return false
	}
	// 这里的 ParseForm 会被下游 handler 复用，不会重复读 body。
	if err := r.ParseForm(); err != nil {
		http.Error(w, csrfError, http.StatusForbidden)
		return false
	}
	if !tokenEqual(strings.TrimSpace(r.PostFormValue("csrf")), CSRFToken(csrfKey(r))) {
		http.Error(w, csrfError, http.StatusForbidden)
		return false
	}
	return true
}
