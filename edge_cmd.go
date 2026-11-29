package weave

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// cmd 源的常量。超时与分页大小是运行参数，不随 harness 变化。
const (
	// CmdScanInterval 是 cmd 源缺省的轮询间隔。每轮都要起进程查一次 app 服务，
	// 比 fs 源的 stat 贵三个数量级，所以缺省值比 edgeScanInterval 宽得多。
	CmdScanInterval = 60 * time.Second
	// cmdQuietRounds 是连续无新增时打一次心跳汇总的轮数。
	cmdQuietRounds = 20
	// cmdTimeout 是单条 --list-cmd / --fetch-cmd 的执行上限。
	cmdTimeout = 5 * time.Minute
	// cmdPageLimit 是 {limit} 的取值，也是「这一页是否取满」的判据。
	cmdPageLimit = 100
	// cmdTextLimit 是单条文本存库前保留的字符数。
	cmdTextLimit = 4000
	// cmdMaxPayload 是单个上传载荷的上限，超过就跳过该页而不是拆包。
	cmdMaxPayload = 7500 * 1024
	// cmdStateDirRel 是状态目录相对 --home 的位置。
	cmdStateDirRel = ".weave-edge"
	// cmdTZOffset 是 --list-cmd / --fetch-cmd 里本地时间的时区偏移（+08:00）。
	cmdTZOffset = 8 * 3600
)

// cmdTZ 按 +08:00 解释命令输出的本地时间。
var cmdTZ = time.FixedZone("CST", cmdTZOffset)

// cmdSession 是 --list-cmd 输出里的一条会话。
type cmdSession struct {
	SessionID    string `json:"session_id"`
	Title        string `json:"title"`
	StartedAt    string `json:"started_at"`
	LastActive   string `json:"last_active"`
	MessageCount int    `json:"message_count"`
}

// cmdListOut 是 --list-cmd 的 stdout 契约。
type cmdListOut struct {
	OK   bool `json:"ok"`
	Data struct {
		Sessions []cmdSession `json:"sessions"`
	} `json:"data"`
}

// cmdToolCall 是一条消息里的一次工具调用。
type cmdToolCall struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// cmdToolResult 是一次工具执行结果。
type cmdToolResult struct {
	Success bool   `json:"success"`
	Output  string `json:"output"`
}

// cmdMessage 是 --fetch-cmd 输出里的一条消息。
type cmdMessage struct {
	Role        string          `json:"role"`
	CreatedAt   string          `json:"created_at"`
	Text        string          `json:"text"`
	ToolCalls   []cmdToolCall   `json:"tool_calls"`
	ToolResults []cmdToolResult `json:"tool_results"`
}

// cmdFetchOut 是 --fetch-cmd 的 stdout 契约。
type cmdFetchOut struct {
	OK   bool `json:"ok"`
	Data struct {
		Total    int          `json:"total"`
		Messages []cmdMessage `json:"messages"`
	} `json:"data"`
}

// cmdSessionState 是单个会话的位点：
// msg_total 是已经处理到第几条消息（下次当 {offset}），
// event_seq 是已经用到第几个 seq（新事件从它往后继续）。
type cmdSessionState struct {
	MsgTotal int `json:"msg_total"`
	EventSeq int `json:"event_seq"`
}

// CmdRound 是一轮的统计，供调用方判断是否有增量。
type CmdRound struct {
	Sessions int
	Events   int
}

// EdgeCmd 是采集端的命令源：没有文件系统可读时，靠外部 CLI 出 JSON。
//
// 数据形状：list 出 sessions[]，fetch 按 {offset}/{limit} 出 messages[]；
// 状态是 map[session_id]{msg_total,event_seq}。
// 模块边界：本文件只做「执行命令 → 解析 → 展开事件 → 上传」，不碰 fs 源的位点，
// 也不认识具体 CLI 的语义；harness 名写进会话，由调用方指定。
// 不变量：msg_total 与 event_seq 只在 POST 成功后原子落盘，
// 因此进程随时被杀都只会重传同一页，不会与 hub 已有的 (sid, seq) 撞上。
type EdgeCmd struct {
	Hub      string
	Token    string
	Machine  string
	Harness  string
	Home     string
	ListCmd  string
	FetchCmd string
	Interval time.Duration
	Log      *slog.Logger
	HTTP     *http.Client
	// Out 是汇总行的去处，缺省 os.Stderr。
	Out io.Writer

	statePath string
	ingestURL string
	state     map[string]*cmdSessionState
	// quietRounds 是连续无新增的轮数：汇总行只在有新增时打，
	// 另外每 cmdQuietRounds 轮打一次心跳，让人知道进程还活着。
	quietRounds int
}

// init 补齐缺省值、算出采集地址、载入状态。
func (c *EdgeCmd) init() error {
	if c.Hub == "" {
		return errors.New("hub 地址不能为空")
	}
	if strings.TrimSpace(c.Harness) == "" {
		return errors.New("cmd 源必须给出 harness")
	}
	if strings.TrimSpace(c.ListCmd) == "" {
		return errors.New("cmd 源必须给出 list-cmd")
	}
	if strings.TrimSpace(c.FetchCmd) == "" {
		return errors.New("cmd 源必须给出 fetch-cmd")
	}
	if c.Machine == "" {
		c.Machine = MachineID()
	}
	if c.Home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		c.Home = h
	}
	if c.Interval <= 0 {
		c.Interval = CmdScanInterval
	}
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	if c.Out == nil {
		c.Out = os.Stderr
	}
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 5 * time.Minute}
	}
	u, err := ingestURL(c.Hub)
	if err != nil {
		return err
	}
	c.ingestURL = u
	c.statePath = filepath.Join(c.Home, cmdStateDirRel, "cmd-"+c.Harness+".json")
	return c.loadState()
}

// Run 常驻：每 Interval 跑一轮，出错只记日志。
func (c *EdgeCmd) Run(ctx context.Context) error {
	if err := c.init(); err != nil {
		return err
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		if _, err := c.runRound(ctx); err != nil {
			c.Log.Warn("cmd 源本轮出错，稍后重试", "err", err, "retry_in", c.Interval.String())
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(c.Interval):
		}
	}
}

// RunOnce 跑一轮就返回。list 阶段失败才返回错误；单会话失败记日志后跳过。
func (c *EdgeCmd) RunOnce(ctx context.Context) (CmdRound, error) {
	if err := c.init(); err != nil {
		return CmdRound{}, err
	}
	return c.runRound(ctx)
}

// runRound 取一次会话列表，逐会话补齐增量，最后打一行汇总。
func (c *EdgeCmd) runRound(ctx context.Context) (CmdRound, error) {
	var r CmdRound
	out, err := runShell(ctx, c.ListCmd)
	if err != nil {
		return r, fmt.Errorf("list 阶段: %w", err)
	}
	var list cmdListOut
	if err := json.Unmarshal(out, &list); err != nil {
		return r, fmt.Errorf("list 阶段: 输出不是合法 JSON: %w", err)
	}
	if !list.OK {
		return r, errors.New("list 阶段: 命令返回 ok=false")
	}
	for _, s := range list.Data.Sessions {
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		if strings.TrimSpace(s.SessionID) == "" {
			continue
		}
		r.Sessions++
		n, err := c.syncSession(ctx, s)
		r.Events += n
		if err != nil {
			// 单条命令失败不该拖住其他会话，记下来继续。
			c.Log.Warn("跳过会话", "sid", s.SessionID, "err", err)
		}
	}
	if r.Events > 0 {
		c.quietRounds = 0
		fmt.Fprintf(c.Out, "cmd 源：%d 个会话，新增 %d 事件\n", r.Sessions, r.Events)
	} else if c.quietRounds++; c.quietRounds%cmdQuietRounds == 0 {
		fmt.Fprintf(c.Out, "cmd 源：%d 个会话，新增 0 事件（已连续 %d 轮无变化）\n",
			r.Sessions, c.quietRounds)
	}
	return r, nil
}

// syncSession 把一个会话从 msg_total 补齐到最新，返回本轮插入的事件数。
func (c *EdgeCmd) syncSession(ctx context.Context, s cmdSession) (int, error) {
	st := c.state[s.SessionID]
	if st == nil {
		st = &cmdSessionState{}
		c.state[s.SessionID] = st
	}
	inserted := 0
	for {
		messages, total, err := c.fetchPage(ctx, s.SessionID, st.MsgTotal)
		if err != nil {
			return inserted, err
		}
		if len(messages) == 0 {
			break
		}
		events := cmdExpandEvents(messages, st.EventSeq)
		got, err := c.uploadPage(ctx, s, events)
		if err != nil {
			return inserted, err
		}
		st.MsgTotal += len(messages)
		st.EventSeq += len(events)
		inserted += got
		c.Log.Debug("会话增量", "sid", s.SessionID, "offset", st.MsgTotal,
			"new_events", len(events), "inserted", got)
		if err := c.saveState(); err != nil {
			return inserted, err
		}
		if len(messages) < cmdPageLimit {
			break
		}
		if total > 0 && st.MsgTotal >= total {
			break
		}
	}
	return inserted, nil
}

// fetchPage 执行一次 --fetch-cmd，返回这一页消息与会话总消息数。
func (c *EdgeCmd) fetchPage(ctx context.Context, sid string, offset int) ([]cmdMessage, int, error) {
	line := cmdFill(c.FetchCmd, sid, offset, cmdPageLimit)
	out, err := runShell(ctx, line)
	if err != nil {
		return nil, 0, fmt.Errorf("fetch 阶段: %w", err)
	}
	var page cmdFetchOut
	if err := json.Unmarshal(out, &page); err != nil {
		return nil, 0, fmt.Errorf("fetch 阶段: 输出不是合法 JSON: %w", err)
	}
	if !page.OK {
		return nil, 0, errors.New("fetch 阶段: 命令返回 ok=false")
	}
	return page.Data.Messages, page.Data.Total, nil
}

// uploadPage 把一页事件推给 hub，返回 hub 确认的新插入事件数。
func (c *EdgeCmd) uploadPage(ctx context.Context, s cmdSession, events []ingestEventIn) (int, error) {
	req := ingestSessionReq{
		Machine:   c.Machine,
		Harness:   c.Harness,
		SID:       s.SessionID,
		Title:     s.Title,
		StartedAt: cmdTS(s.StartedAt),
		EndedAt:   cmdTS(s.LastActive),
		Events:    events,
	}
	body, err := json.Marshal(req)
	if err != nil {
		return 0, err
	}
	if len(body) > cmdMaxPayload {
		c.Log.Warn("载荷过大，跳过该页", "sid", s.SessionID, "bytes", len(body), "limit", cmdMaxPayload)
		return 0, nil
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.ingestURL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		hreq.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(hreq)
	if err != nil {
		return 0, fmt.Errorf("上传 %s: %w", s.SessionID, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("上传 %s: %s: %s", s.SessionID, resp.Status, squeeze(string(raw)))
	}
	var out ingestSessionResp
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, fmt.Errorf("上传 %s: 响应不是 JSON: %s", s.SessionID, squeeze(string(raw)))
	}
	return out.Inserted, nil
}

// cmdExpandEvents 把一页消息展开成事件：每条消息 1 个 message 事件，
// 每个 tool_call 一个 tool_call 事件，每个 tool_result 一个 tool_result 事件。
// seq 从 start 之后连续分配。
func cmdExpandEvents(msgs []cmdMessage, start int) []ingestEventIn {
	seq := start
	out := make([]ingestEventIn, 0, len(msgs))
	for _, m := range msgs {
		ts := cmdTS(m.CreatedAt)
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = "unknown"
		}
		seq++
		out = append(out, ingestEventIn{
			Seq: seq, TS: ts, Role: role, Kind: "message",
			Text: cmdClampText(m.Text),
		})
		for _, tc := range m.ToolCalls {
			seq++
			out = append(out, ingestEventIn{
				Seq: seq, TS: ts, Role: "assistant", Kind: "tool_call",
				Tool: strings.TrimSpace(tc.Name), Text: cmdClampText(string(tc.Input)),
			})
		}
		for _, tr := range m.ToolResults {
			seq++
			out = append(out, ingestEventIn{
				Seq: seq, TS: ts, Role: "tool", Kind: "tool_result",
				Text: cmdClampText(tr.Output),
			})
		}
	}
	return out
}

// cmdClampText 截断到 cmdTextLimit 字符，并注明原文长度。
func cmdClampText(s string) string {
	n := utf8.RuneCountInString(s)
	if n <= cmdTextLimit {
		return s
	}
	return cutRunes(s, cmdTextLimit) + fmt.Sprintf("…（已截断，原文 %d 字符）", n)
}

// cmdTS 把命令输出的本地时间（+08:00，无时区标记）转成 UTC 的 ISO8601。
// 认不出来的原样返回，交给 hub 的 tsNorm 处理。
func cmdTS(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for _, l := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", time.RFC3339} {
		if d, err := time.ParseInLocation(l, s, cmdTZ); err == nil {
			return d.UTC().Format(tsLayout)
		}
	}
	return s
}

// cmdFill 替换 fetch 命令里的占位符。
func cmdFill(tmpl, sid string, offset, limit int) string {
	return strings.NewReplacer(
		"{sid}", sid,
		"{offset}", strconv.Itoa(offset),
		"{limit}", strconv.Itoa(limit),
	).Replace(tmpl)
}

// runShell 用 sh -c 执行一条命令，带 5 分钟超时；非 0 退出码与超时都算错误。
func runShell(ctx context.Context, line string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", line)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("超过 %s 未结束", cmdTimeout)
		}
		msg := squeeze(cutRunes(stderr.String(), 300))
		if msg == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", err, msg)
	}
	return stdout.Bytes(), nil
}

// loadState 读状态文件；不存在或内容损坏时从空状态开始，不阻断本轮。
func (c *EdgeCmd) loadState() error {
	c.state = map[string]*cmdSessionState{}
	b, err := os.ReadFile(c.statePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var st map[string]*cmdSessionState
	if err := json.Unmarshal(b, &st); err != nil {
		c.Log.Warn("状态文件损坏，从零开始", "path", c.statePath, "err", err)
		return nil
	}
	for k, v := range st {
		if v == nil {
			continue
		}
		c.state[k] = v
	}
	return nil
}

// saveState 原子写出状态文件：先写临时文件再 rename。
func (c *EdgeCmd) saveState() error {
	b, err := json.Marshal(c.state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.statePath), 0o755); err != nil {
		return err
	}
	tmp := c.statePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, c.statePath)
}
