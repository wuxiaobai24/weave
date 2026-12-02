package weave

import (
	"bytes"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// maxBlock 是单次 ingest 允许的最大字节数。
const maxBlock = 32 << 20
const rawTempPrefix = ".ingest-"

// ingestHeader 是 ingest 需要的请求头。
const (
	hdrMachine   = "X-Weave-Machine"
	hdrHarness   = "X-Weave-Harness"
	hdrPath      = "X-Weave-Path"
	hdrOffset    = "X-Weave-Offset"
	hdrSize      = "X-Weave-Size"
	hdrTotalSize = "X-Weave-Total-Size"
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

// handleIngest 归档 [offset, size) 的原始字节，并在收到完整文件时更新索引。
// 旧客户端未发送总大小时，每个请求都代表当前文件的末尾。
func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "ingest requires POST")
		return
	}
	if s.Data == "" {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "raw archive directory is not configured")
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
	total := size
	chunked := r.Header.Get(hdrTotalSize) != ""
	if chunked {
		var ok bool
		total, ok = int64Header(r, hdrTotalSize, true)
		if !ok || total < size {
			writeError(w, http.StatusBadRequest, "bad_request", "X-Weave-Total-Size must be an integer >= X-Weave-Size")
			return
		}
	}
	if machine == "" || harness == "" || path == "" || !offsetOK || !sizeOK {
		writeError(w, http.StatusBadRequest, "bad_request",
			"X-Weave-Machine, X-Weave-Harness, X-Weave-Path, X-Weave-Offset and X-Weave-Size are required")
		return
	}
	if offset < 0 || size < offset || size-offset > maxBlock || (size == offset && size < total) {
		writeError(w, http.StatusBadRequest, "bad_request", "offset/size out of range")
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
	dest := RawPath(s.Data, machine, harness, path)
	lock := &s.ingestLocks[crc32.ChecksumIEEE([]byte(dest))%uint32(len(s.ingestLocks))]
	lock.Lock()
	defer lock.Unlock()
	cur, err := fileSize(dest)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	switch {
	case offset == 0:
		err = replaceRawBlock(dest, body)
	case offset == cur:
		err = appendRawBlock(dest, offset, body)
	case chunked && size <= cur && cur <= total:
		// Acknowledgement may have been lost after writing this block.
		var match bool
		match, err = matchesRawBlock(dest, offset, body)
		if err == nil && !match {
			writeNeedFull(w, cur)
			return
		}
	default:
		writeNeedFull(w, cur)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	indexed := size == total
	if indexed {
		ix := &Indexer{DB: s.DB}
		_, err := ix.IndexFile(Job{Machine: machine, Harness: harness, Path: dest})
		if err != nil {
			s.logf("ingest: index %s: %v", dest, err)
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	writeJSON(w, ingestResp{Offset: size, Indexed: indexed})
}

func replaceRawBlock(dest string, body []byte) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, rawTempPrefix+"*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(body)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), dest)
}

func appendRawBlock(dest string, offset int64, body []byte) error {
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	if _, err = f.Write(body); err != nil {
		err = errors.Join(err, f.Truncate(offset))
	}
	return errors.Join(err, f.Close())
}

func matchesRawBlock(dest string, offset int64, body []byte) (bool, error) {
	f, err := os.Open(dest)
	if err != nil {
		return false, err
	}
	defer f.Close()
	stored := make([]byte, len(body))
	if _, err := f.ReadAt(stored, offset); err != nil {
		return false, err
	}
	return bytes.Equal(stored, body), nil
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
