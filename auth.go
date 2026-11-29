package weave

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// UsersFileName 是 token → author 映射表在数据目录下的文件名。
const UsersFileName = "users.tsv"

// DefaultAuthor 是单 token 模式下的兜底署名，也是表里没写 author 时的默认值。
const DefaultAuthor = "human"

// TokenFileName 是单 token 在数据目录下的文件名，只存 32 位 hex 正文。
const TokenFileName = "token"

// usersTemplate 是首次启动写出的用户表模板：全部是注释，不含任何 token。
// 只填注释时 hub 读到的表是空的，鉴权退回单 token 模式。
const usersTemplate = `# weave 用户表：一行一条，<token><TAB><author>
#
# 这个文件有数据行时，hub 只认表里的 token，并按 author 记录写入者；
# 表外的 token 一律 401。文件权限应当是 600。
#
# 例：
#   3f9a1c...c21	hank
#   8d02b7...4be	pi-worker
#
# 只有注释时退回单 token 模式：$WEAVE_TOKEN → $WEAVE_AUTHOR（缺省 human）。
`

// User 是一条 token → author 映射。
type User struct {
	Token  string
	Author string
}

// ParseUsers 解析 users.tsv 的正文。空行与 # 开头的行跳过；
// 缺 token 或缺 author、同一个 token 出现两次的行都报错并指出行号。
func ParseUsers(r io.Reader) ([]User, error) {
	var (
		out  []User
		seen = map[string]bool{}
		n    int
	)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		n++
		line := sc.Text()
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		token, author, ok := strings.Cut(line, "\t")
		token, author = strings.TrimSpace(token), strings.TrimSpace(author)
		if !ok || token == "" || author == "" {
			return nil, fmt.Errorf("第 %d 行应为 <token><TAB><author>，收到 %q", n, line)
		}
		if seen[token] {
			return nil, fmt.Errorf("第 %d 行的 token 与前面的重复", n)
		}
		seen[token] = true
		out = append(out, User{Token: token, Author: author})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// LoadUsers 读 <dir>/users.tsv；文件不存在时把 os.ErrNotExist 原样返回，
// 调用方据此退回单 token 模式。
func LoadUsers(dir string) ([]User, error) {
	f, err := os.Open(filepath.Join(dir, UsersFileName))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseUsers(f)
}

// EnsureUsersTemplate 在 users.tsv 不存在时写出一份 600 权限的模板，
// 返回它的路径与是否新建。已存在时不覆盖，也不改权限。
func EnsureUsersTemplate(dir string) (string, bool, error) {
	p := filepath.Join(dir, UsersFileName)
	switch _, err := os.Stat(p); {
	case err == nil:
		return p, false, nil
	case !errors.Is(err, os.ErrNotExist):
		return p, false, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return p, false, err
	}
	// O_EXCL：两个进程同时启动时只有一个写成功，另一个当作已存在。
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return p, false, nil
		}
		return p, false, err
	}
	defer f.Close()
	if _, err := f.WriteString(usersTemplate); err != nil {
		return p, false, err
	}
	return p, true, nil
}

// EnsureToken 返回 <dir>/token 里的单 token：文件不存在或为空时生成 32 位 hex 写进去（0600），
// 已存在时原样读回不重新生成 —— 重启后 token 不变，也就不会把所有客户端打成 401。
func EnsureToken(dir string) (string, string, bool, error) {
	p := filepath.Join(dir, TokenFileName)
	tok, err := readToken(p)
	if err != nil {
		return "", p, false, err
	}
	if tok != "" {
		return tok, p, false, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", p, false, err
	}
	if tok, err = randomToken(); err != nil {
		return "", p, false, err
	}
	// O_EXCL：两个进程同时启动时只有一个写成功，另一个读它写的那份。
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", p, false, err
		}
		if got, rerr := readToken(p); rerr == nil && got != "" {
			return got, p, false, nil
		}
		return "", p, false, err
	}
	defer f.Close()
	if _, err := f.WriteString(tok); err != nil {
		return "", p, false, err
	}
	return tok, p, true, nil
}

// readToken 读 token 文件并去掉两端空白；文件不存在时返回 ("", nil)。
func readToken(p string) (string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// randomToken 生成 16 字节随机 token，正文是 32 位小写 hex。
func randomToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// tokenUser 按 token 找表里的那一条。比较走常数时间，整表扫完不按命中提前退出。
func (s *Server) tokenUser(token string) (User, bool) {
	var (
		found User
		hit   int
	)
	for _, u := range s.Users {
		if subtle.ConstantTimeCompare([]byte(token), []byte(u.Token)) == 1 && hit == 0 {
			found, hit = u, 1
		}
	}
	return found, hit == 1
}

// authorOfToken 解析一个凭据对应的 author。token 为空或不属于任何用户时返回 false。
func (s *Server) authorOfToken(token string) (string, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	if len(s.Users) > 0 {
		u, ok := s.tokenUser(token)
		if !ok {
			return "", false
		}
		return u.Author, true
	}
	if s.Token == "" || !tokenEqual(token, s.Token) {
		return "", false
	}
	return orDefault(s.Author, DefaultAuthor), true
}

// noAuth 报告鉴权是否关闭：既没有用户表也没有单 token。
func (s *Server) noAuth() bool { return len(s.Users) == 0 && s.Token == "" }

// bearerOf 取 Authorization: Bearer 里的凭据，没有则为空串。
func bearerOf(r *http.Request) string {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, prefix) {
		return ""
	}
	return strings.TrimSpace(h[len(prefix):])
}

// authenticate 是 /v1 的鉴权：只认 Authorization: Bearer，返回该凭据的 author。
func (s *Server) authenticate(r *http.Request) (string, bool) {
	if s.noAuth() {
		return "", true
	}
	return s.authorOfToken(bearerOf(r))
}

// webAuthenticate 是 Web 的鉴权：Bearer 头或 weave_token cookie，返回 author。
// cookie 里存的就是登录时用的 token，author 每次按表现查，改表不用重新登录。
func (s *Server) webAuthenticate(r *http.Request) (string, bool) {
	if s.noAuth() {
		return "", true
	}
	if a, ok := s.authorOfToken(bearerOf(r)); ok {
		return a, true
	}
	c, err := r.Cookie(tokenCookie)
	if err != nil {
		return "", false
	}
	return s.authorOfToken(c.Value)
}

// authorKey 是请求 context 里放 author 的键。
type authorKey struct{}

// withAuthor 把解析出的 author 挂进请求 context；空串表示这次请求没有身份，原样返回。
func withAuthor(r *http.Request, author string) *http.Request {
	if author == "" {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), authorKey{}, author))
}

// AuthorOf 返回这次请求的身份；--no-auth 或公开路径上是空串。
// 写入接口的 author 只能来自这里，不读请求体里的任何 author 字段。
func AuthorOf(r *http.Request) string {
	if r == nil {
		return ""
	}
	a, _ := r.Context().Value(authorKey{}).(string)
	return a
}
