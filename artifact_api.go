package weave

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 产物上传用的请求头。风格与 /v1/ingest 的 X-Weave-* 一致：body 就是文件字节，
// 元信息全部走头，因此不需要 multipart 解析，也没有额外的编码开销。
const (
	hdrArtifactName    = "X-Weave-Artifact-Name"
	hdrArtifactTitle   = "X-Weave-Artifact-Title"
	hdrArtifactSession = "X-Weave-Artifact-Session"
)

// handleArtifactUpload 收一个产物：POST /v1/artifacts，body 是原始字节。
// 同内容重复上传返回同一行的 id 与 200（首次是 201）。
//
// 署名只取 context 里的 author：上传者的身份由凭据决定，与这台机器的 hostname 无关，
// 所以这里不用 MachineID() 兜底；--no-auth 时 context 里没有 author，入库为空。
// 这里不用 HandlerTimeout：一个 20MB 的上传不该被那 10 秒卡死，进度交给 http.Server 的超时。
func (s *Server) handleArtifactUpload(w http.ResponseWriter, r *http.Request) {
	name, err := artifactUploadName(r.Header.Get(hdrArtifactName))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	var sid int64
	if v := strings.TrimSpace(r.Header.Get(hdrArtifactSession)); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "bad_request", hdrArtifactSession+" must be a positive integer")
			return
		}
		sid = n
	}
	root := ArtifactDir(s.Data)
	if err := os.MkdirAll(root, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// ArtifactStore.Put 的文件名取自源文件的 basename，所以临时文件本身就得叫产物的名字：
	// 每次上传独占一个临时目录，避免并发同名上传互相覆盖。
	upDir, err := os.MkdirTemp(root, ".upload-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	defer os.RemoveAll(upDir)
	src := filepath.Join(upDir, name)
	f, err := os.Create(src)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// 边写边算 sha256：用来判断这次是不是新建的（Put 内部会再算一次，重复解析是 20MB 的代价，
	// 换来的是 Put 不用为「告诉调用方是否新建」改签名）。
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), http.MaxBytesReader(w, r.Body, ArtifactMaxBytes))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large",
				fmt.Sprintf("上传内容超过单文件上限 %s（%d 字节）",
					ArtifactSize(ArtifactMaxBytes), ArtifactMaxBytes))
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", "读请求体失败: "+err.Error())
		return
	}
	as := s.artifacts()
	as.Author = AuthorOf(r)
	sum := hex.EncodeToString(h.Sum(nil))
	created := false
	if _, err := as.bySHA(r.Context(), sum); errors.Is(err, ErrArtifactNotFound) {
		created = true
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	a, err := as.Put(r.Context(), src, artifactUploadTitle(r.Header.Get(hdrArtifactTitle)), sid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// 上传是写请求，可能比 HandlerTimeout 的那个常量慢，所以这里只用请求本身的 context。
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	w.Header().Set("Location", "/a/"+strconv.FormatInt(a.ID, 10))
	w.WriteHeader(status)
	writeJSON(w, toArtifactJSON(a))
}

// artifactUploadName 校验上传时给的文件名，缺省用 file。
// 这个名字有两个去处：落盘后缀（ArtifactExt 还会再过滤一次）与 Content-Disposition 头。
// 后者的转义已经挡住引号与换行，但脏名字仍会污染响应头，所以在进库之前就只放行纯文件名。
//
// 校验放在 HTTP 边界而不是 ArtifactStore.Put 里：本地 CLI 的名字来自真实的文件路径，
// 已经过 filepath.Base 净化，库里层再加一道只会让边界问题在库里层显形。
func artifactUploadName(raw string) (string, error) {
	// 请求头只能带 ASCII，非 ASCII 文件名按 /v1/ingest 的做法是 URL 编码过来的。
	if u, err := url.PathUnescape(strings.TrimSpace(raw)); err == nil {
		raw = u
	}
	name := strings.TrimSpace(raw)
	if name == "" {
		return "file", nil
	}
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return "", fmt.Errorf("%s 只能是纯文件名，不能含路径分隔符或上跳: %q", hdrArtifactName, raw)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%s 含控制字符: %q", hdrArtifactName, raw)
		}
	}
	if len(name) > 255 {
		return "", fmt.Errorf("%s 过长（%d 字节，上限 255）", hdrArtifactName, len(name))
	}
	return name, nil
}

// artifactUploadTitle 还原标题。与文件名同理，非 ASCII 字符是 URL 编码过来的；
// 解不开就当作原样文本（纯 ASCII 标题本来就不需要编码）。
func artifactUploadTitle(raw string) string {
	t := strings.TrimSpace(raw)
	if t == "" {
		return ""
	}
	if u, err := url.PathUnescape(t); err == nil {
		return u
	}
	return t
}

// artifactAPIPath 从 /v1/artifacts/{id}[/content|/sign] 里取出 id 与子路径。
// 列表端点 /v1/artifacts 与 /v1/artifacts/ 都不匹配，交给原来的列表分支。
func artifactAPIPath(p string) (int64, string, bool) {
	rest, ok := strings.CutPrefix(p, "/v1/artifacts/")
	if !ok || rest == "" {
		return 0, "", false
	}
	head, sub, nested := strings.Cut(rest, "/")
	if nested && strings.Contains(sub, "/") {
		return 0, "", false
	}
	if sub != "" && sub != "content" && sub != "sign" {
		return 0, "", false
	}
	id, err := strconv.ParseInt(head, 10, 64)
	if err != nil || id <= 0 {
		return 0, "", false
	}
	return id, sub, true
}

// isArtifactAPIPath 报告路径是否指向某一条产物（用于放行 DELETE 与 sign）。
func isArtifactAPIPath(p string) bool {
	_, _, ok := artifactAPIPath(p)
	return ok
}

// isArtifactAPISign 报告路径是否是签名端点（POST 需要放行）。
func isArtifactAPISign(p string) bool {
	_, sub, ok := artifactAPIPath(p)
	return ok && sub == "sign"
}

// artifactSignBody 是给产物签链接的请求体。
type artifactSignBody struct {
	// TTLSeconds 是有效期，缺省 7 天；上限由 SignedMaxTTL 兜住。
	TTLSeconds int64 `json:"ttl_seconds"`
}

// handleArtifactSign 给一条产物签到期自动作废的链接：POST /v1/artifacts/{id}/sign。
// 密钥由本进程的鉴权凭据派生，与 /a/{id}?t= 的校验同源，所以只能在 hub 上签。
func (s *Server) handleArtifactSign(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "sign 只接受 POST")
		return
	}
	var b artifactSignBody
	if r.ContentLength > 0 && !decodeJSON(w, r, &b) {
		return
	}
	if _, err := s.artifacts().ByID(ctx, id); err != nil {
		writeArtifactLookupError(w, id, err)
		return
	}
	span := 7 * 24 * time.Hour
	if b.TTLSeconds > 0 {
		span = time.Duration(b.TTLSeconds) * time.Second
	}
	if span > SignedMaxTTL {
		writeError(w, http.StatusBadRequest, "bad_request",
			fmt.Sprintf("ttl 最长 %s", SignedMaxTTL))
		return
	}
	key := s.signedKey()
	if len(key) == 0 {
		// --no-auth 下没有可派生的凭据，签出来的链接无法校验。
		writeError(w, http.StatusBadRequest, "bad_request", "服务未启用鉴权，无法签发链接")
		return
	}
	tok, exp, err := SignURL(key, SignedScopeArtifact, id, span, s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, struct {
		ID        int64  `json:"id"`
		URL       string `json:"url"`
		ExpiresAt string `json:"expires_at"`
	}{id, "/a/" + strconv.FormatInt(id, 10) + "?t=" + tok, exp.UTC().Format(time.RFC3339)})
}

// handleArtifactAPIRoute 把 /v1/artifacts/{id}[/content] 的三种组合分开。
// 路径已经在 artifactAPIPath 里解析并限定了形状，这里只按方法与子路径分发。
func (s *Server) handleArtifactAPIRoute(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64, sub string) {
	switch {
	case r.Method == http.MethodDelete && sub == "":
		s.handleArtifactDelete(ctx, w, r, id)
	case r.Method == http.MethodPost && sub == "sign":
		s.handleArtifactSign(ctx, w, r, id)
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		if sub == "content" {
			s.handleArtifactContent(ctx, w, r, id)
			return
		}
		s.handleArtifactAPI(ctx, w, r, id)
	default:
		writeError(w, http.StatusMethodNotAllowed, "bad_request", r.Method+" is not supported on "+r.URL.Path)
	}
}

// handleArtifactAPI 输出 /v1/artifacts/{id}：单条产物的元信息。
func (s *Server) handleArtifactAPI(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	a, err := s.artifacts().ByID(ctx, id)
	if err != nil {
		writeArtifactLookupError(w, id, err)
		return
	}
	writeJSON(w, toArtifactJSON(a))
}

// handleArtifactContent 输出 /v1/artifacts/{id}/content：文件本体。
// 与 Web 的 /a/{id} 是同一份输出实现，区别只在这里认 Bearer token、错误用 JSON 信封。
func (s *Server) handleArtifactContent(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	a, err := s.artifacts().ByID(ctx, id)
	if err != nil {
		writeArtifactLookupError(w, id, err)
		return
	}
	if status, msg := s.serveArtifact(w, r, a); status != 0 {
		code := "internal"
		if status == http.StatusNotFound {
			code = "not_found"
		}
		writeError(w, status, code, msg)
	}
}

// handleArtifactDelete 删掉一条产物（DELETE /v1/artifacts/{id}）。
// 只删记录，磁盘上那份文件留着：内容寻址的文件删了之后，别处再上传同一份内容
// 还得从零写一遍，留着既省一次写入也不会让读取出错（读取只认表里的行）。
func (s *Server) handleArtifactDelete(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	as := s.artifacts()
	if _, err := as.ByID(ctx, id); err != nil {
		writeArtifactLookupError(w, id, err)
		return
	}
	if err := as.RemoveRecord(ctx, id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, struct {
		Deleted bool  `json:"deleted"`
		ID      int64 `json:"id"`
	}{true, id})
}

// writeArtifactLookupError 把 ByID 的两种失败翻成 /v1 的错误信封。
func writeArtifactLookupError(w http.ResponseWriter, id int64, err error) {
	if errors.Is(err, ErrArtifactNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "artifact "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	writeError(w, http.StatusInternalServerError, "internal", err.Error())
}
