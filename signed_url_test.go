package weave

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// signedTestKey 是测试用的签名密钥：从固定 token 派生，跨用例可复现。
func signedTestKey() []byte { return SignedSigningKey("s3cret") }

// signedTestNow 是测试里固定的签发时刻。
func signedTestNow() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }

// TestSignedSigningKeyDerivation 校验签名密钥不泄漏 token，且 token 一换密钥就换。
func TestSignedSigningKeyDerivation(t *testing.T) {
	key := signedTestKey()
	if len(key) != 32 {
		t.Fatalf("签名密钥长度 = %d，期望 32 字节 HMAC-SHA256 摘要", len(key))
	}
	if strings.Contains(string(key), "s3cret") {
		t.Fatal("签名密钥里出现了 token 明文")
	}
	if got := SignedSigningKey("s3cret"); string(got) != string(key) {
		t.Fatal("同一个 token 派生出的密钥不稳定")
	}
	if got := SignedSigningKey("other"); string(got) == string(key) {
		t.Fatal("换 token 后派生的密钥没变")
	}
	if got := SignedSigningKey(""); got != nil {
		t.Fatal("空 token 应该没有签名密钥")
	}
}

// TestSignURLLeavesTokenOut 校验令牌里不含 token 明文，且形状是 <exp>.<scope>.<id>.<sig>。
func TestSignURLLeavesTokenOut(t *testing.T) {
	tok, exp, err := SignURL(signedTestKey(), SignedScopeArtifact, 12, time.Hour, signedTestNow())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tok, "s3cret") {
		t.Fatalf("令牌里出现了 token 明文: %q", tok)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 4 {
		t.Fatalf("令牌段数 = %d，期望 4（%q）", len(parts), tok)
	}
	if parts[0] != "1767272400" { // 2026-01-01T13:00:00Z
		t.Fatalf("exp 段 = %q", parts[0])
	}
	if parts[1] != SignedScopeArtifact || parts[2] != "12" {
		t.Fatalf("scope/id 段 = %q/%q", parts[1], parts[2])
	}
	if len(parts[3]) != 32 {
		t.Fatalf("签名段长度 = %d，期望 32", len(parts[3]))
	}
	if want := signedTestNow().Add(time.Hour); !exp.Equal(want) {
		t.Fatalf("exp = %s，期望 %s", exp, want)
	}
}

// TestVerifyURL 表驱动覆盖正常、过期、伪造、scope 与 id 不符、格式残缺。
func TestVerifyURL(t *testing.T) {
	key := signedTestKey()
	now := signedTestNow()
	good, _, err := SignURL(key, SignedScopeArtifact, 12, 24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	gate, _, err := SignURL(key, SignedScopeGate, 12, 24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	otherID, _, err := SignURL(key, SignedScopeArtifact, 13, 24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := SignURL(key, SignedScopeArtifact, 12, time.Hour, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// 改一位签名：把最后一个字符换掉。
	flip := []byte(good)
	if flip[len(flip)-1] == 'A' {
		flip[len(flip)-1] = 'B'
	} else {
		flip[len(flip)-1] = 'A'
	}
	// 改 id 但不重签：签名段自然对不上。
	tamperedID := strings.Split(good, ".")
	tamperedID[2] = "13"

	cases := []struct {
		name  string
		token string
		scope string
		id    int64
		want  error
		ok    bool
	}{
		{name: "正常", token: good, scope: SignedScopeArtifact, id: 12, ok: true},
		{name: "过期", token: old, scope: SignedScopeArtifact, id: 12, want: ErrSignedExpired},
		{name: "签名伪造", token: string(flip), scope: SignedScopeArtifact, id: 12, want: ErrSignedBadSig},
		{name: "scope 不符", token: gate, scope: SignedScopeArtifact, id: 12},
		{name: "id 不符", token: otherID, scope: SignedScopeArtifact, id: 12},
		{name: "改了 id", token: strings.Join(tamperedID, "."), scope: SignedScopeArtifact, id: 13, want: ErrSignedBadSig},
		{name: "空令牌", token: "", scope: SignedScopeArtifact, id: 12, want: ErrSignedFormat},
		{name: "段数不足", token: "1767268800.a.12", scope: SignedScopeArtifact, id: 12, want: ErrSignedFormat},
		{name: "段数过多", token: good + ".x", scope: SignedScopeArtifact, id: 12, want: ErrSignedFormat},
		{name: "exp 非数字", token: "abc.a.12." + strings.Split(good, ".")[3], scope: SignedScopeArtifact, id: 12, want: ErrSignedFormat},
		{name: "id 非数字", token: "1767268800.a.x." + strings.Split(good, ".")[3], scope: SignedScopeArtifact, id: 12, want: ErrSignedFormat},
		{name: "空段", token: ".." + "", scope: SignedScopeArtifact, id: 12, want: ErrSignedFormat},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := VerifyURL(key, c.token, c.scope, c.id, now)
			switch {
			case c.ok && err != nil:
				t.Fatalf("期望通过，得到 %v", err)
			case c.ok:
				return
			case err == nil:
				t.Fatal("期望拒绝，却通过了")
			case c.want != nil && !errors.Is(err, c.want):
				t.Fatalf("错误 = %v，期望 %v", err, c.want)
			}
			// 拒绝时给人看的理由必须说得清是哪种情况。
			if c.want == nil && strings.TrimSpace(err.Error()) == "" {
				t.Fatal("拒绝时没有给出理由")
			}
		})
	}
	// scope / id 不符的提示要指出是哪一项对不上。
	if err := VerifyURL(key, gate, SignedScopeArtifact, 12, now); err == nil ||
		!strings.Contains(err.Error(), "g") {
		t.Fatalf("scope 不符的提示没说清: %v", err)
	}
	if err := VerifyURL(key, otherID, SignedScopeArtifact, 12, now); err == nil ||
		!strings.Contains(err.Error(), "13") {
		t.Fatalf("id 不符的提示没说清: %v", err)
	}
}

// TestSignURLRejectsBadTTL 校验有效期必须为正且不超过上限。
func TestSignURLRejectsBadTTL(t *testing.T) {
	key := signedTestKey()
	now := signedTestNow()
	for _, ttl := range []time.Duration{0, -time.Hour, -(24 * time.Hour)} {
		if _, _, err := SignURL(key, SignedScopeArtifact, 12, ttl, now); err == nil {
			t.Fatalf("ttl = %s 应该被拒绝", ttl)
		}
	}
	// 上限本身可用，多一秒就不行。
	if _, _, err := SignURL(key, SignedScopeArtifact, 12, SignedMaxTTL, now); err != nil {
		t.Fatalf("30 天的 ttl 应该被接受: %v", err)
	}
	if _, _, err := SignURL(key, SignedScopeArtifact, 12, SignedMaxTTL+time.Second, now); err == nil {
		t.Fatal("超过上限的 ttl 应该被拒绝")
	}
}

// TestSignURLRejectsBadInput 校验无密钥、空 scope、非正 id 都签不出来。
func TestSignURLRejectsBadInput(t *testing.T) {
	now := signedTestNow()
	if _, _, err := SignURL(nil, SignedScopeArtifact, 12, time.Hour, now); err == nil {
		t.Fatal("没有密钥时应该报错")
	}
	if _, _, err := SignURL(signedTestKey(), "", 12, time.Hour, now); err == nil {
		t.Fatal("空 scope 应该报错")
	}
	for _, id := range []int64{0, -1} {
		if _, _, err := SignURL(signedTestKey(), SignedScopeArtifact, id, time.Hour, now); err == nil {
			t.Fatalf("id = %d 应该报错", id)
		}
	}
	// 没有密钥时校验也必须拒绝：noAuth 下不该靠签名放行任何东西。
	if err := VerifyURL(nil, "1.a.1.x", SignedScopeArtifact, 1, now); err == nil {
		t.Fatal("没有密钥时校验应该报错")
	}
}

// TestSignedCredential 校验凭据来源确定：用户表优先取第一行，否则用单 token。
func TestSignedCredential(t *testing.T) {
	srv := &Server{Token: "single"}
	if got := srv.signedCredential(); got != "single" {
		t.Fatalf("单 token 模式下取到 %q", got)
	}
	srv.Users = twoUsers()
	if got := srv.signedCredential(); got != srv.Users[0].Token {
		t.Fatalf("用户表模式下取到 %q，期望第一行", got)
	}
	// 同一台 hub 反复取到同一把密钥，重启后旧链接仍然有效。
	if string(srv.signedKey()) != string(srv.signedKey()) {
		t.Fatal("签名密钥不稳定")
	}
	if (&Server{}).signedKey() != nil {
		t.Fatal("noAuth 时不该有签名密钥")
	}
}

// signedArtifactServer 铺一条产物，并返回带鉴权的 Server（Token 非空）与时钟。
// 签名路径只在有鉴权时才有意义，所以这里不用 artifactServer 的 noAuth 形态。
func signedArtifactServer(t *testing.T) (*Server, Artifact, time.Time) {
	t.Helper()
	srv := testServer(t)
	srv.Data = t.TempDir()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	srv.Now = func() time.Time { return now }
	a, _ := putFile(t, srv, "signed.html", "<h1>签名链接</h1>")
	return srv, a, now
}

// TestSignedArtifactRoute 校验 /a/{id}?t= 的接线：合法签名免登录、过期与伪造 403，
// 手改 id 打不开别的产物，download=1 同样可用，写入口不受影响。
func TestSignedArtifactRoute(t *testing.T) {
	srv, a, now := signedArtifactServer(t)
	key := srv.signedKey()
	tok, _, err := SignURL(key, SignedScopeArtifact, a.ID, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	path := "/a/" + strconv.FormatInt(a.ID, 10)

	// 不带 t 也没有 cookie：仍然跳登录页，签名分支不能把整条路由改成公开的。
	if code, hdr, _ := get(t, srv, path, nil); code != http.StatusFound ||
		!strings.Contains(hdr.Get("Location"), "/login") {
		t.Fatalf("不带签名链接的 /a/ = %d %q", code, hdr.Get("Location"))
	}

	// 合法签名：拿到内容本体与沙箱 CSP。
	code, hdr, body := get(t, srv, path+"?t="+tok, nil)
	if code != http.StatusOK {
		t.Fatalf("合法签名 = %d（%s）", code, strings.TrimSpace(body))
	}
	if !strings.Contains(body, "签名链接") {
		t.Fatalf("响应体 = %q", body)
	}
	if csp := hdr.Get("Content-Security-Policy"); csp != artifactSandboxCSP {
		t.Fatalf("CSP = %q", csp)
	}
	if hdr.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("缺 nosniff")
	}

	// download=1 照旧可用，不额外放宽什么。
	if code, hdr, _ := get(t, srv, path+"?download=1&t="+tok, nil); code != http.StatusOK ||
		!strings.HasPrefix(hdr.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download=1 签名 = %d %q", code, hdr.Get("Content-Disposition"))
	}

	// 过期：403，且理由说得清是过期。
	old, _, err := SignURL(key, SignedScopeArtifact, a.ID, time.Hour, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	code, _, body = get(t, srv, path+"?t="+old, nil)
	if code != http.StatusForbidden || !strings.Contains(body, "过期") {
		t.Fatalf("过期签名 = %d（%s）", code, strings.TrimSpace(body))
	}

	// 伪造：403，理由是不合法。
	code, _, body = get(t, srv, path+"?t="+tok[:len(tok)-1]+"A", nil)
	if code != http.StatusForbidden || strings.Contains(body, "过期") {
		t.Fatalf("伪造签名 = %d（%s）", code, strings.TrimSpace(body))
	}

	// 拿这条产物的签名去开另一条产物：id 绑在签名里，打不开。
	other, _ := putFile(t, srv, "other.html", "<h1>别的</h1>")
	if code, _, _ := get(t, srv, "/a/"+strconv.FormatInt(other.ID, 10)+"?t="+tok, nil); code != http.StatusForbidden {
		t.Fatalf("换 id 用同一条签名 = %d，期望 403", code)
	}

	// 已登录的人带 t 也照旧放行：hub 自己的页面挂的下载链接带的是 cookie，不带 t。
	if code, _, body := get(t, srv, path+"?t="+tok, func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: tokenCookie, Value: srv.Token})
	}); code != http.StatusOK {
		t.Fatalf("已登录 + 有效签名 = %d（%s）", code, strings.TrimSpace(body))
	}
	// 已登录时 t 无效不该被拦：签名只是无登录态时的一条旁路。
	if code, _, body := get(t, srv, path+"?t=bad", func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: tokenCookie, Value: srv.Token})
	}); code != http.StatusOK {
		t.Fatalf("已登录 + 无效签名 = %d（%s）", code, strings.TrimSpace(body))
	}

	// 写入口不看 t：POST /a/{id} 仍然 405。
	req := httptest.NewRequest("POST", path+"?t="+tok, strings.NewReader("x=1"))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /a/ 带签名 = %d，期望 405", rec.Code)
	}
}

// TestSignedArtifactRouteNoAuth 校验本地不鉴权时带 t 的链接照常打开。
func TestSignedArtifactRouteNoAuth(t *testing.T) {
	srv := artifactServer(t)
	a, _ := putFile(t, srv, "local.html", "<h1>本地</h1>")
	tok, _, err := SignURL(SignedSigningKey("whatever"), SignedScopeArtifact, a.ID, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if code, _, body := get(t, srv, "/a/"+strconv.FormatInt(a.ID, 10)+"?t="+tok, nil); code != http.StatusOK {
		t.Fatalf("noAuth 下带 t = %d（%s）", code, strings.TrimSpace(body))
	}
}
