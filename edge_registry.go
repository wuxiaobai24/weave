package weave

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// readMsgTimeout 是读一条控制帧的上限，比 hub 的心跳周期宽裕得多。
const readMsgTimeout = 70 * time.Second

// edgeMsg 是 /v1/edge 上的控制帧。WS 只做注册与保活，文件字节走 HTTP。
type edgeMsg struct {
	T          string `json:"t"`
	Machine    string `json:"machine,omitempty"`
	Version    string `json:"version,omitempty"`
	ServerTime string `json:"server_time,omitempty"`
}

// edgeConn 是一台 edge 的保活状态：连接本身、最后活跃时间与心跳尺度。
type edgeConn struct {
	machine  string
	lastPong time.Time
	timeout  time.Duration
	ping     time.Duration
}

// edgeRegistry 维护 map[machine]conn。零值可用。
type edgeRegistry struct {
	mu    sync.Mutex
	conns map[string]*edgeConn
	// Ping / Timeout 是心跳间隔与判离线的静默上限；零值时用 20s / 40s。
	// 做成字段是为了让测试把时间尺度压到毫秒级而不动全局状态。
	Ping    time.Duration
	Timeout time.Duration
}

// pingInterval 返回心跳间隔。
func (r *edgeRegistry) pingInterval() time.Duration {
	if r.Ping > 0 {
		return r.Ping
	}
	return 20 * time.Second
}

// silentLimit 返回判离线的静默上限。
func (r *edgeRegistry) silentLimit() time.Duration {
	if r.Timeout > 0 {
		return r.Timeout
	}
	return 40 * time.Second
}

// attach 登记一台机器，返回它在本连接上的状态。
func (r *edgeRegistry) attach(machine string, now time.Time) *edgeConn {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conns == nil {
		r.conns = map[string]*edgeConn{}
	}
	c := &edgeConn{machine: machine, lastPong: now,
		timeout: r.silentLimit(), ping: r.pingInterval()}
	r.conns[machine] = c
	return c
}

// detach 注销连接；同一机器已被新连接顶替时不动新连接。
func (r *edgeRegistry) detach(c *edgeConn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.conns[c.machine]; ok && cur == c {
		delete(r.conns, c.machine)
	}
}

// pong 刷新某连接的活跃时间。
func (r *edgeRegistry) pong(c *edgeConn, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c.lastPong = now
}

// online 判断机器是否在线：有连接且最后活动时间在静默上限之内。
func (r *edgeRegistry) online(machine string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.conns[machine]
	return ok && now.Sub(c.lastPong) < c.timeout
}

// machines 返回所有登记过的机器名，按字典序。
func (r *edgeRegistry) machines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.conns))
	for m := range r.conns {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// handleEdge 处理 /v1/edge：升级成 WS，收 hello 后回 hello_ok，
// 之后周期性发 ping 并把收到的 pong 记成活跃。
//
// 不变量：一条 WS 对应 edgeConn 一条记录；同一 machine 重连会顶替旧记录，
// 旧连接关闭时不会误删新记录（detach 比对指针）。
func (s *Server) handleEdge(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// 不设 OriginPatterns：鉴权已由 bearer token 完成，浏览器不是这票的客户端。
		InsecureSkipVerify: true,
	})
	if err != nil {
		s.logf("edge: accept: %v", err)
		return
	}
	defer conn.CloseNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var hello edgeMsg
	if err := readEdgeMsg(ctx, conn, &hello); err != nil || hello.T != "hello" || hello.Machine == "" {
		conn.Close(websocket.StatusPolicyViolation, "hello required")
		return
	}
	now := s.now()
	c := s.edges.attach(hello.Machine, now)
	defer s.edges.detach(c)
	s.logf("edge: %s registered (version %s)", hello.Machine, hello.Version)

	if err := writeEdgeMsg(ctx, conn, edgeMsg{T: "hello_ok",
		ServerTime: now.UTC().Format(time.RFC3339)}); err != nil {
		return
	}

	// 收帧：pong 刷新活跃时间，其余忽略。读循环退出即连接断开。
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			var m edgeMsg
			if err := readEdgeMsg(ctx, conn, &m); err != nil {
				return
			}
			if m.T == "pong" {
				s.edges.pong(c, s.now())
			}
		}
	}()

	tick := time.NewTicker(c.ping)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			s.logf("edge: %s disconnected", hello.Machine)
			return
		case <-tick.C:
			// 超时只标离线，不主动断开：让对端自己按退避重连，避免双方同时重试。
			if !s.edges.online(hello.Machine, s.now()) {
				continue
			}
			if err := writeEdgeMsg(ctx, conn, edgeMsg{T: "ping"}); err != nil {
				return
			}
		}
	}
}

// readEdgeMsg 读一条文本帧并解成 edgeMsg。
func readEdgeMsg(ctx context.Context, conn *websocket.Conn, out *edgeMsg) error {
	// 控制帧是几十字节，超时有上限即可，同时也挡住半死的连接。
	ctx, cancel := context.WithTimeout(ctx, readMsgTimeout)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// writeEdgeMsg 写一条文本帧。
func writeEdgeMsg(ctx context.Context, conn *websocket.Conn, m edgeMsg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, b)
}
