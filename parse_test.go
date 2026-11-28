package weave

import (
	"strings"
	"testing"
)

const piSample = `{"type":"session","version":3,"id":"abc123","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/proj"}
{"type":"model_change","modelId":"m-1"}
{"type":"title","title":"排查超时"}
{"type":"message","timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"请求超时的排查"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:02.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"先看日志"},{"type":"toolCall","name":"bash","arguments":{"command":"ls"}}]}}
{"type":"message","timestamp":"2026-01-01T00:00:03.000Z","message":{"role":"toolResult","content":[{"type":"text","text":"proxy_read_timeout=60"}]}}
{"type":"custom","customType":"x","data":{}}
`

const claudeSample = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-01-01T00:00:00.000Z","sessionId":"s-1"}
{"type":"summary","summary":"会话标题"}
{"type":"user","timestamp":"2026-01-01T00:00:01.000Z","cwd":"/proj","message":{"role":"user","model":"m-2","content":"帮我看看"}}
{"type":"assistant","timestamp":"2026-01-01T00:00:02.000Z","message":{"role":"assistant","content":[{"type":"text","text":"好的"},{"type":"tool_use","name":"Bash","input":{"command":"pwd"}}]}}
{"type":"assistant","timestamp":"2026-01-01T00:00:03.000Z","message":{"role":"assistant","content":[{"type":"tool_result","content":[{"type":"text","text":"/proj"}]}]}}
`

const codexSample = `{"timestamp":"2026-01-01T00:00:00.000Z","type":"session_meta","payload":{"id":"sess-9","cwd":"/proj","model":"gpt-x"}}
{"timestamp":"2026-01-01T00:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"代理超时了"}]}}
{"timestamp":"2026-01-01T00:00:02.000Z","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"ls -la"}}
{"timestamp":"2026-01-01T00:00:03.000Z","type":"response_item","payload":{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"total 0"}]}}
{"timestamp":"2026-01-01T00:00:04.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total":1}}}
`

const hermesSample = `{"role": "session_meta", "model": "gpt-5.4", "timestamp": "2026-01-01T00:00:00.000000"}
{"role": "user", "content": "读一下配置", "timestamp": "2026-01-01T00:00:01.000000"}
{"role": "tool", "content": "exit_code=0", "name": "bash", "timestamp": "2026-01-01T00:00:02.000000"}
{"role": "assistant", "content": "配置正常", "timestamp": "2026-01-01T00:00:03.000000"}
`

// TestAdapters 逐个 harness 校验字段映射。
func TestAdapters(t *testing.T) {
	cases := []struct {
		name  string
		ad    Adapter
		src   string
		stem  string
		meta  Meta
		count int
		first Event
	}{
		{"pi", adGeneric, piSample, "2026-01-01T00-00-00-000Z_abc123", Meta{NativeID: "abc123", Title: "排查超时", Cwd: "/proj", Model: "m-1"}, 3,
			Event{Role: "user", Kind: "message", Text: "请求超时的排查", Line: 4}},
		{"claude", adClaude, claudeSample, "s-1", Meta{NativeID: "s-1", Title: "会话标题", Cwd: "/proj", Model: "m-2"}, 4,
			Event{Role: "user", Kind: "message", Text: "帮我看看", Line: 3}},
		{"codex", adCodex, codexSample, "rollout-2026", Meta{NativeID: "sess-9", Cwd: "/proj", Model: "gpt-x"}, 3,
			Event{Role: "user", Kind: "message", Text: "代理超时了", Line: 2}},
		{"hermes", adHermes, hermesSample, "h1.jsonl", Meta{NativeID: "h1", Model: "gpt-5.4"}, 3,
			Event{Role: "user", Kind: "message", Text: "读一下配置", Line: 2}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			meta, evs, err := c.ad(strings.NewReader(c.src), c.stem)
			if err != nil {
				t.Fatal(err)
			}
			if meta != c.meta {
				t.Fatalf("meta = %+v, want %+v", meta, c.meta)
			}
			if len(evs) != c.count {
				t.Fatalf("events = %d (%+v), want %d", len(evs), evs, c.count)
			}
			got := evs[0]
			if got.Role != c.first.Role || got.Kind != c.first.Kind ||
				got.Text != c.first.Text || got.Line != c.first.Line {
				t.Fatalf("first event = %+v, want %+v", got, c.first)
			}
		})
	}
}

// TestAdapterRounds 校验各适配器的 role/kind 与 tool 字段。
func TestAdapterRounds(t *testing.T) {
	_, evs, err := adCodex(strings.NewReader(codexSample), "r")
	if err != nil {
		t.Fatal(err)
	}
	if evs[1].Kind != "tool_call" || evs[1].Tool != "exec" || evs[1].Text != "ls -la" {
		t.Fatalf("codex tool_call = %+v", evs[1])
	}
	if evs[2].Role != "tool" || evs[2].Kind != "tool_result" || evs[2].Text != "total 0" {
		t.Fatalf("codex tool_result = %+v", evs[2])
	}
	_, cevs, _ := adClaude(strings.NewReader(claudeSample), "s-1")
	if cevs[2].Kind != "tool_call" || cevs[2].Tool != "Bash" || cevs[2].Text != `{"command":"pwd"}` {
		t.Fatalf("claude tool_call = %+v", cevs[2])
	}
	if cevs[3].Role != "tool" || cevs[3].Kind != "tool_result" || cevs[3].Text != "/proj" {
		t.Fatalf("claude tool_result = %+v", cevs[3])
	}
	_, pevs, _ := adGeneric(strings.NewReader(piSample), "p")
	// omp/pi 与参考实现一致：一条 message 行压平成一条 kind=message 事件。
	if pevs[1].Kind != "message" || pevs[1].Text != "先看日志" {
		t.Fatalf("pi message = %+v", pevs[1])
	}
	if pevs[2].Role != "tool" || pevs[2].Kind != "tool_result" {
		t.Fatalf("pi tool_result = %+v", pevs[2])
	}
}

// TestMetaTruncation 校验 20000 字符截断按 rune 计。
func TestMetaTruncation(t *testing.T) {
	long := strings.Repeat("超", maxText+50)
	e, ok := mkEvent("2026-01-01T00:00:00.000Z", "user", "message", "  "+long+"  ", "", 1)
	if !ok {
		t.Fatal("event dropped")
	}
	if n := len([]rune(e.Text)); n != maxText {
		t.Fatalf("text runes = %d, want %d", n, maxText)
	}
	if _, ok := mkEvent(nil, "user", "message", "   ", "", 1); ok {
		t.Fatal("blank event should be dropped")
	}
}

// TestTSNorm 校验时间归一化后字典序等于时间序。
func TestTSNorm(t *testing.T) {
	a := tsNorm("2026-01-01T00:00:00.000Z")
	b := tsNorm("2026-01-01T08:00:00.000+08:00")
	if a != b {
		t.Fatalf("%q != %q", a, b)
	}
	if c := tsNorm("2026-01-02T00:00:00.000Z"); c <= a {
		t.Fatalf("%q should sort after %q", c, a)
	}
	if got := tsNorm(float64(1767225600)); !strings.HasPrefix(got, "2026-01-01T00:00:00") {
		t.Fatalf("unix ts = %q", got)
	}
}

// TestSnippet 校验摘要围绕命中位置截取。
func TestSnippet(t *testing.T) {
	text := strings.Repeat("前", 200) + "请求超时" + strings.Repeat("后", 200)
	s := Snippet(text, "超时", 10)
	if !strings.Contains(s, "请求超时") {
		t.Fatalf("snippet lost the hit: %q", s)
	}
	if !strings.HasPrefix(s, "…") || !strings.HasSuffix(s, "…") {
		t.Fatalf("snippet missing ellipsis: %q", s)
	}
	if got := Snippet("abc", "zzz", 5); got != "abc" {
		t.Fatalf("miss snippet = %q", got)
	}
}

// TestFtsQuery 校验引号转义，避免用户输入被当成 FTS 语法。
func TestFtsQuery(t *testing.T) {
	if got := ftsQuery(`a"b`); got != `"a""b"` {
		t.Fatalf("ftsQuery = %q", got)
	}
}
