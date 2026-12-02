package weave

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

// edge 的时序常量。扫描间隔与退避区间来自 t-03 契约。
const (
	// edgeScanInterval 是 fs 源的缺省扫描间隔：stat 很便宜，2 秒一轮够用。
	edgeScanInterval = 2 * time.Second
	edgeBackoffMin   = time.Second
	edgeBackoffMax   = 60 * time.Second
	// edgeDialTimeout 是单次 WS 握手的上限。
	edgeDialTimeout = 10 * time.Second
	// edgeStateRel 是状态文件相对 --home 的位置。
	edgeStateRel = ".weave/edge-state.json"
	// rawRootRel 是 hub 归档区相对 --home 的位置。edge 不能把自己的归档当源，
	// 否则多台 edge 共用一个假 HOME 时会变成自产自销的循环。
	rawRootRel = ".weave/raw"
)

// errNeedFull 表示 hub 的归档与本地记录不一致，需要从 0 重传。
var errNeedFull = errors.New("hub need full resend")

// EdgeFile 是扫描到的一个会话文件及其身份。
type EdgeFile struct {
	Path    string
	Harness string
	Inode   int64
	Size    int64
	MTime   int64
}

// ScanEdge 枚举 $HOME 下 5 种 harness 的会话文件，按路径排序。
// 每个源递归扫描：omp/pi 的 sessions/<dir>/<session-id>/*.jsonl 这类深一层结构也要采到。
// <home>/.weave/raw 是 hub 的归档区，不是本机会话，扫到就要排除。
func ScanEdge(home string) ([]EdgeFile, error) {
	raw := filepath.Join(home, rawRootRel) + string(os.PathSeparator)
	var out []EdgeFile
	for _, s := range Sources {
		for _, p := range SourcePaths(filepath.Join(home, s.Root)) {
			if strings.HasPrefix(p, raw) {
				continue
			}
			fi, err := os.Stat(p)
			if err != nil || fi.IsDir() {
				continue
			}
			out = append(out, EdgeFile{Path: p, Harness: s.Harness, Inode: inodeOf(fi), Size: fi.Size(), MTime: fi.ModTime().UnixNano()})
		}
	}
	return out, nil
}

// inodeOf 取文件 inode，用于识别「同一路径换了文件」。
func inodeOf(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int64(st.Ino)
	}
	return 0
}

// edgeFileState 是单个文件的已上传位点。
type edgeFileState struct {
	Inode  int64 `json:"inode"`
	Size   int64 `json:"size"`
	Offset int64 `json:"offset"`
	MTime  int64 `json:"mtime,omitempty"`
}

// edgeState 是 <home>/.weave/edge-state.json 的形状。
type edgeState struct {
	Machine string                    `json:"machine"`
	Hub     string                    `json:"hub,omitempty"`
	Files   map[string]*edgeFileState `json:"files"`
	// Projects 是项目白名单的持久化位置：--project 首次给一次就够，之后可省略。
	Projects []string `json:"projects,omitempty"`
}

// ingestResponse 是 hub 对一段上传的答复。
type ingestResponse struct {
	Offset   int64 `json:"offset"`
	NeedFull bool  `json:"need_full"`
}

// Edge 是采集端的运行体：WS 保活 + 按位点增量上传。
//
// 数据形状：每个会话文件一行位点 (inode, size, offset)，offset 恒等于已上传字节数。
// 模块边界：edge 只把字节切段发给 hub，解析与入库全在 hub；edge 不读库。
// 不变量：任一段上传成功后才推进 offset，因此进程随时被杀都只会重传，不会漏传。
type Edge struct {
	Hub      string
	Token    string
	Machine  string
	Home     string
	Interval time.Duration
	Log      *slog.Logger
	HTTP     *http.Client
	Resync   bool // 忽略已保存的上传位点，从头同步

	state     edgeState
	projects  ProjectWhitelist
	cwdMemo   *cwdMemo
	ingestURL string
	statePath string
	// saveMu 让收尾时的保存与主循环的保存不会互相覆盖。
	saveMu sync.Mutex
}

// SetProjects 用 --project 的值替换白名单并立刻写进状态文件。
// 必须在 init 之后调用：loadState 会把状态里的旧值读回来，先设会被它覆盖。
func (e *Edge) SetProjects(paths []string) {
	e.state.Projects = ParseProjectPaths(e.Home, paths)
	e.projects = ParseProjectPaths(e.Home, e.state.Projects)
	e.saveState()
}

// Init 是 init 的公开形式，给需要在 Run 之前改采集配置的调用方用。
func (e *Edge) Init() error {
	return e.init()
}

// Run 启动保活与上传两个循环，直到 ctx 取消。返回前会把状态落盘。
func (e *Edge) Run(ctx context.Context) error {
	if err := e.init(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); e.keepAlive(ctx) }()
	go func() { defer wg.Done(); e.syncLoop(ctx) }()
	wg.Wait()
	e.saveState()
	return nil
}

// RunOnce 只扫一轮就返回，供 --once 配合 cron/systemd 使用。
// 返回本轮成功上传的文件数。
func (e *Edge) RunOnce(ctx context.Context) (int, error) {
	if err := e.init(); err != nil {
		return 0, err
	}
	n, err := e.scanOnce(ctx)
	e.saveState()
	return n, err
}

// init 补齐缺省值、算出采集地址、载入状态。
func (e *Edge) init() error {
	if e.Hub == "" {
		return errors.New("hub 地址不能为空")
	}
	if e.Machine == "" {
		e.Machine = MachineID()
	}
	if e.Home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		e.Home = h
	}
	if e.Interval <= 0 {
		e.Interval = edgeScanInterval
	}
	if e.Log == nil {
		e.Log = slog.New(slog.DiscardHandler)
	}
	if e.HTTP == nil {
		e.HTTP = &http.Client{Timeout: 60 * time.Second}
	}
	u, err := ingestURL(e.Hub)
	if err != nil {
		return err
	}
	e.ingestURL = u
	e.statePath = filepath.Join(e.Home, edgeStateRel)
	if err := e.loadState(); err != nil {
		return err
	}
	e.projects = ParseProjectPaths(e.Home, e.state.Projects)
	return nil
}

// ingestURL 由 hub 地址推出 HTTP 采集地址，edgeWSURL 推出 WS 保活地址。
// 命令行给的 --hub 通常是 ws://host:port（也就是 hub 的根），
// 所以这里统一接上 /v1/ingest 与 /v1/edge，不要求用户填写完整端点。
func ingestURL(hub string) (string, error) {
	return endpointURL(hub, "http", "https", "/v1/ingest")
}

func edgeWSURL(hub string) string {
	if u, err := endpointURL(hub, "ws", "wss", "/v1/edge"); err == nil {
		return u
	}
	return hub
}

func endpointURL(hub, plainScheme, secureScheme, path string) (string, error) {
	u, err := url.Parse(hub)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "ws", "http":
		u.Scheme = plainScheme
	case "wss", "https":
		u.Scheme = secureScheme
	default:
		return "", fmt.Errorf("hub 地址应以 ws:// 或 wss:// 开头，收到 %q", hub)
	}
	u.Path = path
	u.RawQuery = ""
	return u.String(), nil
}

// loadState 读状态文件；不存在时得到空状态。
func (e *Edge) loadState() error {
	e.state = edgeState{Machine: e.Machine, Hub: e.ingestURL, Files: map[string]*edgeFileState{}}
	if e.Resync {
		return nil
	}
	b, err := os.ReadFile(e.statePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &e.state); err != nil {
		return fmt.Errorf("解析 %s: %w", e.statePath, err)
	}
	if e.state.Files == nil || (e.state.Machine != "" && e.state.Machine != e.Machine) ||
		(e.state.Hub != "" && e.state.Hub != e.ingestURL) {
		e.state.Files = map[string]*edgeFileState{}
	}
	e.state.Machine, e.state.Hub = e.Machine, e.ingestURL
	return nil
}

// saveState 原子写出状态文件：先写临时文件再 rename。
func (e *Edge) saveState() {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	e.state.Machine = e.Machine
	b, err := json.Marshal(e.state)
	if err != nil {
		e.Log.Warn("状态序列化失败", "err", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(e.statePath), 0o755); err != nil {
		e.Log.Warn("状态目录创建失败", "err", err)
		return
	}
	tmp := e.statePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		e.Log.Warn("状态写入失败", "err", err)
		return
	}
	if err := os.Rename(tmp, e.statePath); err != nil {
		e.Log.Warn("状态替换失败", "err", err)
	}
}

// syncLoop 每 Interval 扫一遍；出错按 1s→60s 退避，位点不丢。
func (e *Edge) syncLoop(ctx context.Context) {
	backoff := edgeBackoffMin
	for {
		if ctx.Err() != nil {
			return
		}
		n, err := e.scanOnce(ctx)
		var wait time.Duration
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			e.Log.Warn("上传出错，稍后重试", "err", err, "retry_in", backoff.String())
			wait = backoff
			backoff = nextBackoff(backoff)
		default:
			if n > 0 {
				e.Log.Debug("上传完成", "files", n)
			}
			backoff = edgeBackoffMin
			wait = e.Interval
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// scanOnce 扫一遍全部会话文件，返回本轮成功上传的文件数。
func (e *Edge) scanOnce(ctx context.Context) (int, error) {
	files, err := ScanEdge(e.Home)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if !e.Allow(f.Path, f.Harness) {
			continue
		}
		ok, err := e.syncFile(ctx, f)
		if err != nil {
			// 读不动单个文件不该拖住其他机器上的会话，记下来继续。
			if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) {
				e.Log.Warn("跳过文件", "path", f.Path, "err", err)
				continue
			}
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// syncFile 把单个文件补齐到最新，返回是否发生了上传。
func (e *Edge) syncFile(ctx context.Context, f EdgeFile) (bool, error) {
	st := e.state.Files[f.Path]
	if st == nil || st.Inode != f.Inode || f.Size < st.Offset ||
		(f.Size == st.Size && st.MTime != 0 && st.MTime != f.MTime) {
		// 新文件、inode 替换、缩短或等长改写时，从头同步。
		st = &edgeFileState{Inode: f.Inode, Size: 0, Offset: 0}
		e.state.Files[f.Path] = st
	}
	st.Size, st.MTime = f.Size, f.MTime
	if f.Size <= st.Offset {
		return false, nil
	}
	e.Log.Debug("开始上传", "path", f.Path, "offset", st.Offset, "size", f.Size)
	uploaded := false
	resends := 0
	for st.Offset < f.Size {
		end := st.Offset + min(int64(maxBlock), f.Size-st.Offset)
		next, err := e.upload(ctx, f, st.Offset, end)
		if errors.Is(err, errNeedFull) {
			if resends++; resends > 2 {
				return uploaded, fmt.Errorf("%s: hub 连续要求重传", f.Path)
			}
			e.Log.Info("hub 要求重传，位点归零", "path", f.Path)
			st.Offset = 0
			continue
		}
		if err != nil {
			return uploaded, err
		}
		st.Offset = next
		uploaded = true
		e.saveState()
	}
	return uploaded, nil
}

// upload 上传 [offset,size) 一段，返回 hub 确认后的新 offset。
func (e *Edge) upload(ctx context.Context, f EdgeFile, offset, size int64) (int64, error) {
	fh, err := os.Open(f.Path)
	if err != nil {
		return offset, err
	}
	defer fh.Close()
	if _, err := fh.Seek(offset, io.SeekStart); err != nil {
		return offset, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.ingestURL,
		io.LimitReader(fh, size-offset))
	if err != nil {
		return offset, err
	}
	req.ContentLength = size - offset
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(hdrMachine, e.Machine)
	req.Header.Set(hdrHarness, f.Harness)
	req.Header.Set(hdrPath, url.PathEscape(f.Path))
	req.Header.Set(hdrOffset, fmt.Sprint(offset))
	req.Header.Set(hdrSize, fmt.Sprint(size))
	req.Header.Set(hdrTotalSize, fmt.Sprint(f.Size))
	if e.Token != "" {
		req.Header.Set("Authorization", "Bearer "+e.Token)
	}
	resp, err := e.HTTP.Do(req)
	if err != nil {
		return offset, fmt.Errorf("上传 %s: %w", f.Path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return offset, err
	}
	if resp.StatusCode == http.StatusConflict {
		return offset, errNeedFull
	}
	if resp.StatusCode != http.StatusOK {
		return offset, fmt.Errorf("上传 %s: %s: %s", f.Path, resp.Status, squeeze(string(body)))
	}
	var r ingestResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return offset, fmt.Errorf("上传 %s: 响应不是 JSON: %s", f.Path, squeeze(string(body)))
	}
	if r.NeedFull {
		return offset, errNeedFull
	}
	if r.Offset != size {
		return offset, fmt.Errorf("上传 %s: hub 确认位点 %d，期望 %d", f.Path, r.Offset, size)
	}
	return r.Offset, nil
}

// keepAlive 维持一条 WS：断了按 1s→60s 退避重连，连上后重新 hello。
func (e *Edge) keepAlive(ctx context.Context) {
	backoff := edgeBackoffMin
	for {
		if ctx.Err() != nil {
			return
		}
		connected, err := e.runConn(ctx)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = edgeBackoffMin
		}
		e.Log.Warn("与 hub 的连接结束，准备重连", "err", err, "retry_in", backoff.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = nextBackoff(backoff)
	}
}

// runConn 跑一条 WS 直到它断开；connected 表示握手并 hello 成功过。
func (e *Edge) runConn(ctx context.Context) (bool, error) {
	dctx, cancel := context.WithTimeout(ctx, edgeDialTimeout)
	defer cancel()
	opts := &websocket.DialOptions{}
	if e.Token != "" {
		opts.HTTPHeader = http.Header{"Authorization": {"Bearer " + e.Token}}
	}
	conn, _, err := websocket.Dial(dctx, edgeWSURL(e.Hub), opts)
	if err != nil {
		return false, err
	}
	defer conn.CloseNow()

	if err := writeEdgeMsg(ctx, conn, edgeMsg{T: "hello", Machine: e.Machine, Version: Version}); err != nil {
		return false, err
	}
	var hello edgeMsg
	if err := readEdgeMsg(ctx, conn, &hello); err != nil {
		return false, err
	}
	if hello.T != "hello_ok" {
		return false, fmt.Errorf("hub 回了 %q，期望 hello_ok", hello.T)
	}
	e.Log.Info("已连上 hub", "hub", e.Hub, "machine", e.Machine, "server_time", hello.ServerTime)

	for {
		var m edgeMsg
		if err := readEdgeMsg(ctx, conn, &m); err != nil {
			return true, err
		}
		if m.T == "ping" {
			if err := writeEdgeMsg(ctx, conn, edgeMsg{T: "pong"}); err != nil {
				return true, err
			}
		}
	}
}

// nextBackoff 翻倍到 60s 为止。
func nextBackoff(d time.Duration) time.Duration {
	if d >= edgeBackoffMax/2 {
		return edgeBackoffMax
	}
	return d * 2
}
