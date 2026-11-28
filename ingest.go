package weave

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// maxBlock 是单次 ingest 允许的最大字节数。
const maxBlock = 32 << 20

// ingestHeader 是 ingest 需要的请求头。
const (
	hdrMachine = "X-Weave-Machine"
	hdrHarness = "X-Weave-Harness"
	hdrPath    = "X-Weave-Path"
	hdrOffset  = "X-Weave-Offset"
	hdrSize    = "X-Weave-Size"
)

// ingestResp 是成功时的响应体。
type ingestResp struct {
	Offset  int64 `json:"offset"`
	Indexed bool  `json:"indexed"`
}

// needFullResp 告诉 edge 本地记录与服务端不一致，应从 0 重传。
type needFullResp struct {
	NeedFull bool  `json:"need_full"`
	Offset   int64 `json:"offset"`
}

// writeNeedFull 回 409 与 need_full，并在 offset 里给出服务端当前位点便于排查。
func writeNeedFull(w http.ResponseWriter, cur int64) {
	w.WriteHeader(http.StatusConflict)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(needFullResp{NeedFull: true, Offset: cur})
}

// handleIngest 收一段原始字节，追加进 raw 归档并立刻重新索引该会话。
//
// 数据形状：body 是源文件 [offset, size) 这一段原始字节。
// 模块边界：hub 只管字节落盘与解析，会话身份（sid）由解析出的 native_id 决定。
// 不变量：raw 文件的字节序列恒等于 edge 端源文件的完整内容，因此同一段重复上传
// 只会把同一个会话整份重写一遍，events 不会增殖。
func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "ingest requires POST")
		return
	}
	machine := strings.TrimSpace(r.Header.Get(hdrMachine))
	harness := strings.TrimSpace(r.Header.Get(hdrHarness))
	path := strings.TrimSpace(r.Header.Get(hdrPath))
	if u, err := unescapePath(path); err == nil {
		path = u
	}
	offset, offsetOK := int64Header(r, hdrOffset, true)
	size, sizeOK := int64Header(r, hdrSize, true)
	if machine == "" || harness == "" || path == "" || !offsetOK || !sizeOK {
		writeError(w, http.StatusBadRequest, "bad_request",
			"X-Weave-Machine, X-Weave-Harness, X-Weave-Path, X-Weave-Offset and X-Weave-Size are required")
		return
	}
	if offset < 0 || size < 0 || offset > size || size-offset > maxBlock {
		writeError(w, http.StatusBadRequest, "bad_request", "offset/size out of range")
		return
	}

	dest := RawPath(s.Data, machine, harness, path)
	cur, err := fileSize(dest)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// 归档当前保存的是源文件的前 cur 个字节，本次块要从 offset 开始追加。
	// 四种情形，其中只有第三种能无损追加：
	//  1. offset == cur          —— 接着往后追加（首次上传、多次分块的后续块）
	//  2. offset == 0 && cur!=size —— 归档是旧内容（文件变短或换了文件），截断重建
	//  3. offset == 0 && cur==size —— 归档已经是这份完整内容（edge 丢了状态文件），
	//     只需重新解析入库，不再写字节；这一条是幂等的关键，不能回 need_full，
	//     否则两端会互相踢皮球永远不收敛。
	//  4. 其他                    —— 两端位点真不一致，给 409 need_full
	switch {
	case offset == cur:
		// 情形 1，直接追加。
	case offset == 0 && cur != size:
		if err := os.Remove(dest); err != nil && !errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		cur = 0
	case offset == 0:
		// 情形 3：内容已齐，只重解析。
		indexed := s.reindexIngest(machine, harness, dest)
		writeJSON(w, ingestResp{Offset: cur, Indexed: indexed})
		return
	default:
		writeNeedFull(w, cur)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBlock))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "read body: "+err.Error())
		return
	}
	if want := size - offset; int64(len(body)) != want {
		writeError(w, http.StatusBadRequest, "bad_request",
			"body is "+strconv.Itoa(len(body))+" bytes, want "+strconv.FormatInt(want, 10))
		return
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if len(body) > 0 {
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		_, werr := f.Write(body)
		cerr := f.Close()
		if werr != nil {
			writeError(w, http.StatusInternalServerError, "internal", werr.Error())
			return
		}
		if cerr != nil {
			writeError(w, http.StatusInternalServerError, "internal", cerr.Error())
			return
		}
	}

	indexed := false
	if s.Data != "" {
		indexed = s.reindexIngest(machine, harness, dest)
	}
	writeJSON(w, ingestResp{Offset: offset + int64(len(body)), Indexed: indexed})
}

// reindexIngest 解析刚落到 raw 归档的文件并整份覆盖入库。
func (s *Server) reindexIngest(machine, harness, dest string) bool {
	if s.Data == "" {
		return false
	}
	ix := &Indexer{DB: s.DB}
	if _, err := ix.IndexFile(Job{Machine: machine, Harness: harness, Path: dest}); err != nil {
		s.logf("ingest: index %s: %v", dest, err)
		return false
	}
	return true
}

// fileSize 返回文件当前大小，不存在时返回 0。
func fileSize(p string) (int64, error) {
	fi, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	return fi.Size(), nil
}

// int64Header 读整数请求头；required 为真且缺失时 ok 为 false。
func int64Header(r *http.Request, name string, required bool) (int64, bool) {
	v := strings.TrimSpace(r.Header.Get(name))
	if v == "" {
		return 0, !required
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// unescapePath 还原 URL 编码的路径；不是合法编码时原样返回。
func unescapePath(p string) (string, error) {
	if !strings.Contains(p, "%") {
		return p, nil
	}
	dst := make([]byte, 0, len(p))
	src := []byte(p)
	for i := 0; i < len(src); i++ {
		if src[i] != '%' {
			dst = append(dst, src[i])
			continue
		}
		if i+2 >= len(src) {
			return p, errors.New("truncated escape")
		}
		hi, ok1 := unhex(src[i+1])
		lo, ok2 := unhex(src[i+2])
		if !ok1 || !ok2 {
			return p, errors.New("bad escape")
		}
		dst = append(dst, hi<<4|lo)
		i += 2
	}
	return string(dst), nil
}

func unhex(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
