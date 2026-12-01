package weave

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
)

// cspNonceKey 是请求 context 里放 CSP nonce 的键。
type cspNonceKey struct{}

// newCSPNonce 生成一次请求专用的 nonce：16 字节随机数的 base64url 形态，不带 padding。
// 页面自己的内联脚本靠它认人，正文里夹带的脚本拿不到这个值，浏览器就不执行。
func newCSPNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// 取不到随机数时给空串：script-src 里的 'nonce-' 不匹配任何脚本，
		// 页面脚本跟着不执行，比放行正文里的脚本安全。
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// withCSPNonce 把 nonce 挂进请求 context，pageCommon 渲染时取出写进 <script nonce>。
func withCSPNonce(r *http.Request, nonce string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), cspNonceKey{}, nonce))
}

// cspNonceOf 取本次请求的 CSP nonce，未经 serveWeb 的请求（/v1、CLI）为空串。
func cspNonceOf(r *http.Request) string {
	if r == nil {
		return ""
	}
	n, _ := r.Context().Value(cspNonceKey{}).(string)
	return n
}

// wikiCSP 是 wiki 页面的 CSP：脚本只认本次请求的 nonce，其余一律不给。
//
// 页面正文是 agent 写入的 markdown，渲染阶段已经把 raw HTML 转义掉（见 wiki_render.go），
// 这里是第二道：即使清洗漏了什么，<script>、onerror 这类内联事件与 javascript: 地址
// 也执行不了。
//
// style-src 必须带 'unsafe-inline'：页面样式是内联 <style>，wiki 历史页还有 style=""
// 属性；img-src 允许本站与 data: 是为了正文里的图片与图表；connect-src 取 'none'
// 挡住任何 fetch/XHR 外发；form-action 只放行本站，批注与编辑表单照常提交。
func wikiCSP(nonce string) string {
	return "default-src 'none'; img-src 'self' data:; script-src 'nonce-" + nonce +
		"'; style-src 'unsafe-inline'; connect-src 'none'; form-action 'self';" +
		" base-uri 'none'; frame-ancestors 'none'"
}
