package weave

import (
	"context"
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// artifactsURLPrefix 是产物列表页在 Web 上的路径。
const artifactsURLPrefix = "/artifacts"

// artifactSandboxCSP 给 text/html 与 image/svg+xml 的响应：脚本还能跑（图表要），
// 但文档处于 opaque origin，拿不到 cookie，也调不到 /v1/*。
const artifactSandboxCSP = "sandbox allow-scripts allow-popups allow-forms"

// artifactPath 从 /a/{id} 里取出 id；只认 id，不接受任何路径。
func artifactPath(p string) (int64, bool) {
	rest, ok := strings.CutPrefix(p, "/a/")
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return 0, false
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// artifacts 返回绑定当前库与数据目录的 ArtifactStore。
func (s *Server) artifacts() *ArtifactStore {
	return &ArtifactStore{DB: s.DB, Data: s.Data, Now: s.Now}
}

// artifactView 是产物在页面上的一行。
type artifactView struct {
	ID    int64
	Name  string
	Title string
	Mime  string
	Size  string
	When  string
	By    string
	SID   int64
}

// newArtifactView 把一行 artifacts 摆成页面要的形状。
func newArtifactView(a Artifact) artifactView {
	return artifactView{ID: a.ID, Name: a.Name, Title: a.Display(), Mime: a.Mime,
		Size: ArtifactSize(a.Size), When: fmtTS(a.CreatedAt), By: a.CreatedBy, SID: a.SID}
}

// handleArtifact 输出 /a/{id}：按 mime 返回文件本体，带沙箱 CSP 与 nosniff。
// `?download=1` 改成 attachment，强制下载原件。
// 带 `?t=<签名令牌>` 时不要求登录，鉴权在 serveWeb 的 /a/ 接线处完成。
func (s *Server) handleArtifact(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	as := s.artifacts()
	a, err := as.ByID(ctx, id)
	if err != nil {
		if errors.Is(err, ErrArtifactNotFound) {
			s.renderError(ctx, w, http.StatusNotFound, "产物 "+strconv.FormatInt(id, 10)+" 不存在")
			return
		}
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	if status, msg := s.serveArtifact(w, r, a); status != 0 {
		s.renderError(ctx, w, status, msg)
	}
}

// serveArtifact 是产物字节的输出实现，/a/{id} 与 /v1/artifacts/{id}/content 共用。
// 鉴权由两条路由各自先做完，这里只管取文件、设头、发字节；
// 出错时返回要用的状态码与说明，调用方按自己的错误格式（页面或 JSON 信封）输出。
func (s *Server) serveArtifact(w http.ResponseWriter, r *http.Request, a Artifact) (int, string) {
	f, err := os.Open(s.artifacts().FilePath(a))
	if err != nil {
		return http.StatusNotFound, "产物文件不在磁盘上"
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return http.StatusNotFound, "产物文件不可读"
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", artifactContentType(a.Mime))
	if a.Mime == "text/html" || a.Mime == "image/svg+xml" {
		h.Set("Content-Security-Policy", artifactSandboxCSP)
	}
	disp := "inline"
	if v := r.URL.Query().Get("download"); v != "" && v != "0" {
		disp = "attachment"
	}
	h.Set("Content-Disposition", contentDisposition(disp, a.Name))
	http.ServeContent(w, r, a.Name, st.ModTime(), f)
	return 0, ""
}

// artifactContentType 给文本类补上 charset，二进制原样。
func artifactContentType(m string) string {
	if strings.HasPrefix(m, "text/") || m == "application/json" {
		return m + "; charset=utf-8"
	}
	return m
}

// contentDisposition 拼 Content-Disposition。文件名总会带引号写死一份；
// 含非 ASCII 字符时再补一个 RFC 5987 的 filename* 参数供不支持原样的客户端使用。
func contentDisposition(disp, name string) string {
	var b strings.Builder
	ascii := true
	b.WriteString(disp)
	b.WriteString(`; filename="`)
	for _, r := range name {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			b.WriteByte('_')
			ascii = false
		default:
			if r > 0x7f {
				ascii = false
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	if !ascii {
		if v := mime.FormatMediaType(disp, map[string]string{"filename": name}); v != "" {
			if _, star, ok := strings.Cut(v, "filename*="); ok && star != "" {
				b.WriteString("; filename*=")
				b.WriteString(star)
			}
		}
	}
	return b.String()
}

// artifactsPage 是 /artifacts 的页面数据。
type artifactsPage struct {
	pageCommon
	Rows    []artifactView
	Total   int
	Session int64
	Name    string
}

// handleWebArtifacts 渲染 `/artifacts`：全部产物的列表。
func (s *Server) handleWebArtifacts(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	sid, err := intParam(r, "session", 0, 0)
	if err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, err.Error())
		return
	}
	list, err := s.artifacts().List(ctx, int64(sid), 200)
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	p := artifactsPage{pageCommon: s.common(ctx, r, "产物"), Total: len(list), Session: int64(sid)}
	if sid > 0 {
		p.Name = "会话 #" + strconv.Itoa(sid)
	}
	for _, a := range list {
		p.Rows = append(p.Rows, newArtifactView(a))
	}
	s.render(w, http.StatusOK, webTmplArtifacts, p)
}

// handleArtifactsAPI 输出 /v1/artifacts：[{id,name,title,mime,size,created_at}]。
func (s *Server) handleArtifactsAPI(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("session")
	var sid int64
	if v := strings.TrimSpace(q); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "session must be a positive integer")
			return
		}
		sid = n
	}
	limit, err := limitOf(r, 50)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	list, err := s.artifacts().List(ctx, sid, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := make([]artifactJSON, 0, len(list))
	for _, a := range list {
		out = append(out, toArtifactJSON(a))
	}
	writeJSON(w, out)
}

// artifactJSON 是产物在 API 里的形状。sid / sha256 / created_by 一并带上：
// CLI 的 show 与 ls 走同一个对象，缺了这些字段远程模式就只能显示空白。
type artifactJSON struct {
	ID        int64  `json:"id"`
	SID       int64  `json:"sid,omitempty"`
	Name      string `json:"name"`
	Title     string `json:"title"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	CreatedAt string `json:"created_at"`
	CreatedBy string `json:"created_by,omitempty"`
}

func toArtifactJSON(a Artifact) artifactJSON {
	return artifactJSON{ID: a.ID, SID: a.SID, Name: a.Name, Title: a.Display(), Mime: a.Mime,
		Size: a.Size, SHA256: a.SHA256, CreatedAt: a.CreatedAt, CreatedBy: a.CreatedBy}
}

// artifactCounts 返回这些会话各自的产物数量，供时间线卡片上的 📎 标记使用。
func artifactCounts(ctx context.Context, db *sql.DB, sids []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(sids))
	if len(sids) == 0 {
		return out, nil
	}
	place := strings.TrimSuffix(strings.Repeat("?,", len(sids)), ",")
	args := make([]any, 0, len(sids))
	for _, id := range sids {
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, `SELECT sid, COUNT(*) FROM artifacts
		WHERE sid IN (`+place+`) GROUP BY sid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			sid int64
			n   int
		)
		if err := rows.Scan(&sid, &n); err != nil {
			return nil, err
		}
		out[sid] = n
	}
	return out, rows.Err()
}
