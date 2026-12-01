package weave

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 签名令牌的 scope：令牌里写明它能打开哪一类资源，换一个 scope 同一个 id 就不通用。
//
// 产物走 GET /a/{id}?t=<token>，闸门的审批页走 GET /gate/{id}?t=<token>。
// 闸门若还没实现，接入点就是 serveWeb 里 webAuthenticate 之前的那段：
// 带合法 t 的 /gate/ 请求放行到只读的审批页；页上的「通过 / 批注」是 POST，
// 必须仍然过 checkCSRF 与登录态，签名链接只让人看，不让人拍板。
const (
	SignedScopeArtifact = "a"
	SignedScopeGate     = "g"
)

// signedMsg 是派生签名密钥时固定拼在 token 后面的消息，与 csrfMsg 同一套做法。
const signedMsg = "weave-signed-url"

// SignedMaxTTL 是签名链接的有效期上限：超过它的请求直接拒绝，
// 免得有人签一张几十年不过期的链接，事后换 token 之前都撤不掉。
const SignedMaxTTL = 30 * 24 * time.Hour

// 校验失败的三种情况各自成一种错误，调用方按 errors.Is 分辨，也能原样给人看。
var (
	// ErrSignedExpired 表示链接本身没问题，只是过了有效期。
	ErrSignedExpired = errors.New("链接已过期")
	// ErrSignedBadSig 表示签名对不上：链接被改过，或者签名时用的 token 已经换掉。
	ErrSignedBadSig = errors.New("链接无效：签名不符")
	// ErrSignedFormat 表示令牌不是 <exp>.<scope>.<id>.<sig> 这个形状。
	ErrSignedFormat = errors.New("链接无效：令牌格式不对")
)

// SignedSigningKey 从鉴权凭据派生签名密钥：HMAC-SHA256(token, signedMsg)。
// 不直接拿 token 当密钥，链接里也就不会泄漏 token；反过来 token 一换，
// 全部旧链接立刻失效 —— 这是撤掉一批外发链接的唯一手段，也是想要的行为。
// 凭据为空（noAuth）时返回 nil，签名与校验都不可用。
func SignedSigningKey(token string) []byte {
	if token == "" {
		return nil
	}
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(signedMsg))
	return mac.Sum(nil)
}

// signedCredential 取派生签名密钥用的凭据。取值必须确定、可复现：
// 服务端重启后链接还要能用，所以不能用启动时随机的一次性密钥。
// users.tsv 有映射行时取第一行（文件顺序即表的顺序），其余情形取单 token。
// 换掉这一行 / 这枚 token，就等于一次性作废全部已发出的链接。
func (s *Server) signedCredential() string {
	if len(s.Users) > 0 {
		return s.Users[0].Token
	}
	return s.Token
}

// signedKey 是本次进程的签名密钥；noAuth 时为空，签名路径整体不生效。
func (s *Server) signedKey() []byte { return SignedSigningKey(s.signedCredential()) }

// signedPayload 是参与签名的正文：过期时刻、scope、资源 id 三者绑在一起。
func signedPayload(exp int64, scope string, id int64) string {
	return strconv.FormatInt(exp, 10) + "." + scope + "." + strconv.FormatInt(id, 10)
}

// signedSig 是正文的签名，取 base64url 正文的前 32 字符，与 CSRFToken 同一形状。
func signedSig(key []byte, payload string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	s := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if len(s) > 32 {
		return s[:32]
	}
	return s
}

// SignURL 给 scope 下的某个 id 签一个到期时刻为 now+ttl 的令牌。
// ttl 非正或超过 SignedMaxTTL 时报错：有效期由签发方决定，但不能无限长。
func SignURL(key []byte, scope string, id int64, ttl time.Duration, now time.Time) (string, time.Time, error) {
	if len(key) == 0 {
		return "", time.Time{}, errors.New("hub 没有配置鉴权凭据，无法签发签名链接")
	}
	if scope == "" {
		return "", time.Time{}, errors.New("scope 不能为空")
	}
	if id <= 0 {
		return "", time.Time{}, fmt.Errorf("id 必须是正整数，收到 %d", id)
	}
	if ttl <= 0 {
		return "", time.Time{}, fmt.Errorf("有效期必须是正数，收到 %s", ttl)
	}
	if ttl > SignedMaxTTL {
		return "", time.Time{}, fmt.Errorf("有效期最长 %s，收到 %s", SignedMaxTTL, ttl)
	}
	exp := now.Add(ttl)
	payload := signedPayload(exp.Unix(), scope, id)
	return payload + "." + signedSig(key, payload), exp, nil
}

// VerifyURL 校验令牌属于 scope 下的这个 id 且没过期。
// 顺序是「形状 → 签名 → 时间」：先确认形状与签名，过期与否的判断才可信。
func VerifyURL(key []byte, token, scope string, id int64, now time.Time) error {
	if len(key) == 0 {
		return errors.New("hub 没有配置鉴权凭据，签名链接不可用")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] == "" || parts[3] == "" {
		return ErrSignedFormat
	}
	expUnix, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return ErrSignedFormat
	}
	gotID, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return ErrSignedFormat
	}
	payload := signedPayload(expUnix, parts[1], gotID)
	if !hmac.Equal([]byte(signedSig(key, payload)), []byte(parts[3])) {
		return ErrSignedBadSig
	}
	// 签名可信之后再比 scope 与 id：篡改这两项同样会让上面的签名对不上，
	// 这里兜住的是「签名合法但不是给你用的」那种链接。
	if parts[1] != scope {
		return fmt.Errorf("链接是给 %q 用的，不能打开 %q", parts[1], scope)
	}
	if gotID != id {
		return fmt.Errorf("链接是给 %d 用的，不能打开 %d", gotID, id)
	}
	if !now.Before(time.Unix(expUnix, 0)) {
		return ErrSignedExpired
	}
	return nil
}

// signedToken 取请求里的 t 参数。令牌是 base64url 正文，不含 + 与 /，
// 经过 HTTP 传输也不会被当成空格，所以这里只剪空白。
func signedToken(r *http.Request) string {
	return strings.TrimSpace(r.URL.Query().Get("t"))
}

// signedArtifactAllowed 报告这次 /a/{id} 请求是否凭签名链接放行。
// 返回 ok 为真表示「等同一个已登录的只读访问」。
// 签名只覆盖 GET/HEAD：写入口一律不看 t 参数，能力链接不能变成身份。
func (s *Server) signedArtifactAllowed(r *http.Request, id int64) (bool, string) {
	tok := signedToken(r)
	if tok == "" {
		return false, ""
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false, "签名链接只能查看，不能写入"
	}
	if s.noAuth() {
		// 本地不鉴权时签名没有意义，但带 t 的链接也不该报错，按正常访问处理。
		return true, ""
	}
	switch err := VerifyURL(s.signedKey(), tok, SignedScopeArtifact, id, s.now()); {
	case err == nil:
		return true, ""
	case errors.Is(err, ErrSignedExpired):
		return false, "签名链接已过期，请让 hub 重新签发"
	default:
		return false, "签名链接无效，请确认链接完整或让 hub 重新签发"
	}
}

// artifactAccessible 是 /a/{id} 的鉴权判断：已登录放行，否则看签名链接。
// 返回可判别的拒绝理由，空串表示放行。
func (s *Server) artifactAccessible(r *http.Request, id int64) (bool, string) {
	if s.noAuth() {
		return true, ""
	}
	if _, ok := s.webAuthenticate(r); ok {
		return true, ""
	}
	if signedToken(r) != "" {
		return s.signedArtifactAllowed(r, id)
	}
	return false, "需要登录或用签名链接访问"
}
