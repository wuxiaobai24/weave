package weave

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// 产物（artifact）库的常量。
const (
	// ArtifactMaxBytes 是单个文件的上限：超过就不收，避免把库灌爆。
	ArtifactMaxBytes = 20 << 20
	// artifactsDirName 是产物落盘的子目录名，位于数据目录之下。
	artifactsDirName = "artifacts"
	// artifactExtMax 是落盘后缀保留的最大字符数。
	artifactExtMax = 8
	// defaultHarness 是 --session last 推断 harness 时的缺省值。
	defaultHarness = "pi"
)

// ErrArtifactNotFound 表示产物 id 不存在。
var ErrArtifactNotFound = errors.New("artifact not found")

// Artifact 是 artifacts 表的一行。SID 为 0 表示没有关联会话。
type Artifact struct {
	ID        int64  `json:"id"`
	SID       int64  `json:"sid,omitempty"`
	Name      string `json:"name"`
	Title     string `json:"title,omitempty"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	CreatedAt string `json:"created_at"`
	CreatedBy string `json:"created_by,omitempty"`
}

// Display 是展示名：title 为空时退回原文件名。
func (a Artifact) Display() string {
	if strings.TrimSpace(a.Title) != "" {
		return a.Title
	}
	return a.Name
}

// artifactMimes 按扩展名判定 MIME；表外的扩展名一律 application/octet-stream。
var artifactMimes = map[string]string{
	".html": "text/html",
	".htm":  "text/html",
	".svg":  "image/svg+xml",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".pdf":  "application/pdf",
	".md":   "text/markdown",
	".json": "application/json",
}

// ArtifactMime 按文件名的扩展名返回 MIME 类型。
func ArtifactMime(name string) string {
	if m, ok := artifactMimes[strings.ToLower(filepath.Ext(name))]; ok {
		return m
	}
	return "application/octet-stream"
}

// ArtifactExt 是落盘时拼在 sha256 后面的后缀：小写，只留字母数字与点，
// 过长的（如 .tar.gz 以外的东西）退回空串。
func ArtifactExt(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" || len(ext) > artifactExtMax {
		return ""
	}
	for _, r := range ext[1:] {
		if r != '.' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return ""
		}
	}
	return ext
}

// ArtifactSize 把字节数化成 412 KB / 1.4 MB 这样的短文本。
func ArtifactSize(n int64) string {
	switch {
	case n < 1024:
		return strconv.FormatInt(n, 10) + " B"
	case n < 1<<20:
		return strconv.FormatInt((n+512)/1024, 10) + " KB"
	case n < 1<<30:
		return trimZero(float64(n)/(1<<20)) + " MB"
	}
	return trimZero(float64(n)/(1<<30)) + " GB"
}

// trimZero 保留一位小数并去掉无意义的 .0。
func trimZero(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0")
}

// ArtifactDir 是产物落盘的根目录：<data>/artifacts。
func ArtifactDir(data string) string {
	return filepath.Join(DataDir(data), artifactsDirName)
}

// ArtifactStore 是产物库的入口：内容寻址落盘 + artifacts 表。
type ArtifactStore struct {
	DB *sql.DB
	// Data 是数据目录，落盘根取其下的 artifacts/。
	Data string
	// Author 是 created_by 的取值，为空时用 agent:<machine>。
	Author string
	Now    func() time.Time
}

func (s *ArtifactStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *ArtifactStore) author() string {
	if s.Author != "" {
		return s.Author
	}
	return "agent:" + MachineID()
}

// FilePath 是某个产物在磁盘上的位置：<data>/artifacts/<sha 前 2 位>/<sha><ext>。
func (s *ArtifactStore) FilePath(a Artifact) string {
	sum := safeSHA(a.SHA256)
	if len(sum) < 2 {
		return ""
	}
	return filepath.Join(ArtifactDir(s.Data), sum[:2], sum+ArtifactExt(a.Name))
}

// safeSHA 只放行 16 进制字符，防止历史脏数据把路径带出 artifacts 目录。
func safeSHA(v string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(v) {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'f' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Put 把一个文件复制进产物库并登记。同一份内容只落一个文件、只有一行记录，
// 重复上传返回同一行的 id。sid 为 0 时存 NULL。
func (s *ArtifactStore) Put(ctx context.Context, src, title string, sid int64) (Artifact, error) {
	f, err := os.Open(src)
	if err != nil {
		return Artifact{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Artifact{}, err
	}
	if !st.Mode().IsRegular() {
		return Artifact{}, fmt.Errorf("%s 不是普通文件", src)
	}
	if st.Size() > ArtifactMaxBytes {
		return Artifact{}, tooLargeErr(st.Size())
	}
	root := ArtifactDir(s.Data)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return Artifact{}, err
	}
	tmp, err := os.CreateTemp(root, ".put-*")
	if err != nil {
		return Artifact{}, err
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		tmp.Close()
		if !keep {
			os.Remove(tmpName)
		}
	}()
	h := sha256.New()
	// 多读一个字节：判定上限时以实际写入的字节数为准，覆盖读的过程中文件变大。
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(f, ArtifactMaxBytes+1))
	if err != nil {
		return Artifact{}, err
	}
	if n > ArtifactMaxBytes {
		return Artifact{}, tooLargeErr(n)
	}
	if err := tmp.Sync(); err != nil {
		return Artifact{}, err
	}
	if err := tmp.Close(); err != nil {
		return Artifact{}, err
	}

	name := filepath.Base(src)
	sum := hex.EncodeToString(h.Sum(nil))
	// 同一份内容已经收过就以已有那一行为准：文件名、后缀、登记时间都沿用第一次的，
	// 换一个扩展名再传也不会多出一份文件。
	switch existing, err := s.bySHA(ctx, sum); {
	case err == nil:
		dst := s.FilePath(existing)
		if _, statErr := os.Stat(dst); statErr == nil {
			os.Remove(tmpName)
			return existing, nil
		}
		// 记录在但文件被删过：把这次的内容补回原位。
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return Artifact{}, err
		}
		if err := os.Rename(tmpName, dst); err != nil {
			return Artifact{}, err
		}
		keep = true
		return existing, nil
	case !errors.Is(err, ErrArtifactNotFound):
		return Artifact{}, err
	}
	dir := filepath.Join(root, sum[:2])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Artifact{}, err
	}
	dst := filepath.Join(dir, sum+ArtifactExt(name))
	if err := os.Rename(tmpName, dst); err != nil {
		return Artifact{}, err
	}
	keep = true

	if _, err := s.DB.ExecContext(ctx, `INSERT INTO artifacts(sid, name, title, mime, size, sha256, created_at, created_by)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(sha256) DO NOTHING`,
		nullableID(sid), name, strings.TrimSpace(title), ArtifactMime(name), n, sum,
		s.now().UTC().Format(tsLayout), s.author()); err != nil {
		// 登记失败也不删刚落到 dst 的文件。同一份内容可能已经有一行指向它（并发上传时
		// 另一方刚落盘并登记完，而这边的 INSERT 因为别的原因报错），删了就会留下一行
		// 指向不存在的文件。文件是内容寻址的，留着最坏也只是多一份未登记的内容，
		// 下次上传同一份内容会直接复用它。
		return Artifact{}, err
	}
	return s.bySHA(ctx, sum)
}

// tooLargeErr 是超过单文件上限时的报错，说清上限。
func tooLargeErr(n int64) error {
	return fmt.Errorf("文件 %s，超过单文件上限 %s（%d 字节）",
		ArtifactSize(n), ArtifactSize(ArtifactMaxBytes), ArtifactMaxBytes)
}

// nullableID 把 0 变成 NULL，其余原样入库。
func nullableID(id int64) any {
	if id > 0 {
		return id
	}
	return nil
}

// artifactCols 是全部查询共用的列，顺序与 scanArtifact 对应。
const artifactCols = `id, COALESCE(sid,0), name, COALESCE(title,''), mime, size,
	COALESCE(sha256,''), created_at, COALESCE(created_by,'')`

// scanArtifact 读一行 artifacts。
func scanArtifact(sc interface{ Scan(...any) error }) (Artifact, error) {
	var a Artifact
	err := sc.Scan(&a.ID, &a.SID, &a.Name, &a.Title, &a.Mime, &a.Size, &a.SHA256, &a.CreatedAt, &a.CreatedBy)
	return a, err
}

// bySHA 按内容哈希取已有的那一行。
func (s *ArtifactStore) bySHA(ctx context.Context, sum string) (Artifact, error) {
	a, err := scanArtifact(s.DB.QueryRowContext(ctx,
		`SELECT `+artifactCols+` FROM artifacts WHERE sha256=?`, sum))
	if errors.Is(err, sql.ErrNoRows) {
		return Artifact{}, ErrArtifactNotFound
	}
	return a, err
}

// ByID 按 id 取一行。
func (s *ArtifactStore) ByID(ctx context.Context, id int64) (Artifact, error) {
	a, err := scanArtifact(s.DB.QueryRowContext(ctx,
		`SELECT `+artifactCols+` FROM artifacts WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Artifact{}, ErrArtifactNotFound
	}
	return a, err
}

// List 按创建时间倒序返回产物；sid 为 0 表示不限，limit 上限 500。
func (s *ArtifactStore) List(ctx context.Context, sid int64, limit int) ([]Artifact, error) {
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 500)
	q := `SELECT ` + artifactCols + ` FROM artifacts`
	args := []any{}
	if sid > 0 {
		q += ` WHERE sid=?`
		args = append(args, sid)
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Remove 删掉一行以及它在磁盘上的那份文件。
func (s *ArtifactStore) Remove(ctx context.Context, id int64) error {
	a, err := s.ByID(ctx, id)
	if err != nil {
		return err
	}
	if err := s.RemoveRecord(ctx, id); err != nil {
		return err
	}
	if err := os.Remove(s.FilePath(a)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// RemoveRecord 只删 artifacts 表里的那一行，磁盘上的文件留着。
// hub 的 DELETE /v1/artifacts/{id} 走这一条：内容寻址的文件被删掉之后，
// 别处再上传同一份内容还得从零写一遍，留着它既省一次写入也不会让读取出错
// （读取只认表里的行，没有行就没有入口）。
func (s *ArtifactStore) RemoveRecord(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM artifacts WHERE id=?`, id)
	return err
}

// ArtifactSession 解析 --session 的取值。显式 id / 原始文件片段照旧；
// last 走「$WEAVE_SESSION_ID → 本机本 harness 最近会话」，两者都拿不到返回 0（存 NULL）且不报错；
// none 显式不关联；空串与 auto 是早期写法，沿用环境变量推断。
// 只有显式给了认不出的会话才报错。
func ArtifactSession(ctx context.Context, db *sql.DB, ref string, getenv func(string) string) (int64, error) {
	ref = strings.TrimSpace(ref)
	switch ref {
	case "last":
		return artifactSessionLast(ctx, db, getenv), nil
	case "", "auto":
		return artifactSessionFromEnv(ctx, db, getenv), nil
	case "none":
		// 显式不关联：不做任何推断，直接存 NULL。
		return 0, nil
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		if id <= 0 {
			return 0, fmt.Errorf("会话 id 必须是正整数，收到 %q", ref)
		}
		if !sessionExists(ctx, db, id) {
			return 0, fmt.Errorf("会话 %d 不存在", id)
		}
		return id, nil
	}
	if id, ok := lookupSessionRef(ctx, db, ref); ok {
		return id, nil
	}
	return 0, fmt.Errorf("认不出会话 %q", ref)
}

// artifactSessionLast 是 --session last 的推断链：$WEAVE_SESSION_ID 里的数字直接用，
// 否则取本机本 harness 最近活跃（按 coalesce(ended_at,started_at)）的会话，都没有则 0。
func artifactSessionLast(ctx context.Context, db *sql.DB, getenv func(string) string) int64 {
	sessionEnv, harnessEnv := "", ""
	if getenv != nil {
		sessionEnv = strings.TrimSpace(getenv("WEAVE_SESSION_ID"))
		harnessEnv = strings.TrimSpace(getenv("WEAVE_HARNESS"))
	}
	if sessionEnv != "" {
		if id, err := strconv.ParseInt(sessionEnv, 10, 64); err == nil && id > 0 {
			return id
		}
		return 0
	}
	if harnessEnv == "" {
		harnessEnv = defaultHarness
	}
	var id int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM sessions WHERE machine=? AND harness=?
		ORDER BY COALESCE(ended_at,started_at) DESC LIMIT 1`, MachineID(), harnessEnv).Scan(&id); err != nil {
		return 0
	}
	return id
}

// artifactSessionFromEnv 依次看 $WEAVE_SESSION、$PI_SESSION_FILE、$HC_SESSION，
// 认不出就返回 0。任何一步失败都不影响取材，只是不关联会话。
func artifactSessionFromEnv(ctx context.Context, db *sql.DB, getenv func(string) string) int64 {
	if getenv == nil {
		return 0
	}
	for _, key := range []string{"WEAVE_SESSION", "PI_SESSION_FILE", "HC_SESSION"} {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			if id, ok := lookupSessionRef(ctx, db, v); ok {
				return id
			}
		}
	}
	return 0
}

// lookupSessionRef 把 id / sid / 原始文件路径 / 路径片段 认成会话 id。
func lookupSessionRef(ctx context.Context, db *sql.DB, ref string) (int64, bool) {
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil && id > 0 {
		return id, sessionExists(ctx, db, id)
	}
	var id int64
	for _, q := range []string{
		`SELECT id FROM sessions WHERE sid=? LIMIT 1`,
		`SELECT id FROM sessions WHERE src_path=? LIMIT 1`,
		`SELECT id FROM sessions WHERE src_path LIKE '%'||?||'%' LIMIT 1`,
	} {
		err := db.QueryRowContext(ctx, q, ref).Scan(&id)
		if err == nil {
			return id, true
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, false
		}
	}
	return 0, false
}

// sessionExists 判断会话 id 是否存在。
func sessionExists(ctx context.Context, db *sql.DB, id int64) bool {
	var one int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM sessions WHERE id=?`, id).Scan(&one)
	return err == nil
}
