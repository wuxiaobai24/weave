package weave

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"time"
)

// maxText 是单条事件 text 的截断长度（字符数，按 rune 计）。
const maxText = 20000

// Meta 是会话级元信息，来自 jsonl 的头部行。
type Meta struct {
	NativeID string
	Title    string
	Cwd      string
	Model    string
}

// Event 是 events 表的一行；Seq 由入库时按出现顺序编号。
type Event struct {
	Seq  int
	TS   string
	Role string
	Kind string
	Text string
	Tool string
	Line int
}

// tsLayout 固定 6 位小数，保证 ISO 时间字符串的字典序等于时间序。
const tsLayout = "2006-01-02T15:04:05.000000Z07:00"

// iterObjs 逐行解析 JSONL，回调带 1 起始的行号。坏行与空行直接跳过。
func iterObjs(r io.Reader, fn func(line int, obj map[string]any) error) error {
	br := bufio.NewReaderSize(r, 1<<16)
	for n := 1; ; n++ {
		b, err := br.ReadBytes('\n')
		if len(b) > 0 {
			if s := strings.TrimSpace(string(b)); s != "" {
				dec := json.NewDecoder(strings.NewReader(s))
				dec.UseNumber()
				var obj map[string]any
				if derr := dec.Decode(&obj); derr == nil && obj != nil {
					if e := fn(n, obj); e != nil {
						return e
					}
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// str 取字符串字段；数字与布尔按原样转成文本。
func str(o map[string]any, k string) string {
	if o == nil {
		return ""
	}
	switch v := o[k].(type) {
	case string:
		return v
	case json.Number:
		return string(v)
	case bool:
		if v {
			return "true"
		}
		return "false"
	}
	return ""
}

// objOf 取嵌套对象字段，取不到返回 nil。
func objOf(o map[string]any, k string) map[string]any {
	if o == nil {
		return nil
	}
	if m, ok := o[k].(map[string]any); ok {
		return m
	}
	return nil
}

// flatText 把任意 content 结构压平成文本，深度上限 4 层。
func flatText(v any, depth int) string {
	if v == nil || depth > 4 {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return string(t)
	case float64:
		return strings.TrimRight(strings.TrimRight(jsonNumber(t), "0"), ".")
	case bool:
		if t {
			return "true"
		}
		return "false"
	case []any:
		parts := make([]string, 0, len(t))
		for _, x := range t {
			if s := flatText(x, depth+1); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		for _, k := range []string{"text", "content", "output", "message", "summary", "thinking", "input"} {
			x, ok := t[k]
			if !ok {
				continue
			}
			// 布尔/对象字段不是正文：omp 的 thinking 项带 "summary": false 标记。
			switch x.(type) {
			case map[string]any, bool:
				continue
			}
			if s := flatText(x, depth+1); s != "" {
				return s
			}
		}
	}
	return ""
}

// jsonOf 把值序列化成紧凑 JSON；空值返回空串。
func jsonOf(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	s := string(b)
	switch s {
	case "null", "{}", "[]", `""`:
		return ""
	}
	return s
}

// flatOrJSON 先按 flatText 取正文；工具调用的入参没有常见字段时退回紧凑 JSON，
// 保证 tool_call / tool_result 的证据链不因键名不匹配而丢失。
func flatOrJSON(v any) string {
	if s := flatText(v, 0); s != "" {
		return s
	}
	return jsonOf(v)
}

func jsonNumber(f float64) string {
	b, err := json.Marshal(f)
	if err != nil {
		return ""
	}
	return string(b)
}

// tsNorm 把各种时间表示统一成 ISO8601 字符串；数字按秒/毫秒识别。
func tsNorm(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return ""
		}
		return unixTS(f)
	case float64:
		return unixTS(t)
	case string:
		if t == "" {
			return ""
		}
		s := strings.ReplaceAll(t, "Z", "+00:00")
		for _, l := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999"} {
			if d, err := time.Parse(l, s); err == nil {
				return d.UTC().Format(tsLayout)
			}
		}
		return s
	}
	return ""
}

func unixTS(f float64) string {
	if f > 1e11 { // 毫秒
		f /= 1000
	}
	sec := int64(f)
	nsec := int64((f - float64(sec)) * 1e9)
	return time.Unix(sec, nsec).UTC().Format(tsLayout)
}

// roleMap 把 harness 自带的消息类型映射成统一的 role/kind。
var roleMap = map[string][2]string{
	"toolResult":  {"tool", "tool_result"},
	"tool_result": {"tool", "tool_result"},
	"tool":        {"tool", "tool_result"},
	"toolCall":    {"assistant", "tool_call"},
	"tool_call":   {"assistant", "tool_call"},
	"thinking":    {"assistant", "reasoning"},
	"developer":   {"system", "message"},
}

func normRole(role, kind string) (string, string) {
	if rk, ok := roleMap[role]; ok {
		return rk[0], rk[1]
	}
	if role == "" {
		role = "unknown"
	}
	return role, kind
}

// trimText 与参考实现的 str.strip() 对齐：按 Unicode 空白裁剪。
func trimText(s string) string {
	return strings.TrimSpace(s)
}

// cutRunes 按字符数截断，不切断 UTF-8 序列。
func cutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	c := 0
	for i := range s {
		if c == n {
			return s[:i]
		}
		c++
	}
	return s
}

// squeeze 把连续空白压成一个空格。
func squeeze(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// mkEvent 归一化一条事件；空文本返回 false。
func mkEvent(ts any, role, kind, text, tool string, line int) (Event, bool) {
	t := trimText(text)
	if t == "" {
		return Event{}, false
	}
	role, kind = normRole(role, kind)
	return Event{TS: tsNorm(ts), Role: role, Kind: kind, Text: cutRunes(t, maxText), Tool: tool, Line: line}, true
}

// titleSkip 这些开头的用户消息不作为标题。
var titleSkip = []string{"<", "# AGENTS.md"}

// deriveTitle 取第一条像样的用户消息做标题，取不到用文件名。
func deriveTitle(events []Event, stem string) string {
	for _, e := range events {
		if e.Role != "user" || e.Kind != "message" {
			continue
		}
		t := squeeze(e.Text)
		skip := false
		for _, p := range titleSkip {
			if strings.HasPrefix(t, p) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		return cutRunes(t, 90)
	}
	return cutRunes(stem, 40)
}

// fmtTS 把库里的 ISO 时间渲染成本地时间；无法解析就原样截断。
// 这是 Web 侧唯一的输出格式化入口，与 CLI 的 formatTS 保持同一输出格式。
func fmtTS(v string) string {
	if v == "" {
		return ""
	}
	if d, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return d.Local().Format("2006-01-02 15:04")
	}
	if d, err := time.Parse("2006-01-02T15:04:05.999999999", v); err == nil {
		return d.Local().Format("2006-01-02 15:04")
	}
	if len(v) > 16 {
		return strings.ReplaceAll(v[:16], "T", " ")
	}
	return v
}
