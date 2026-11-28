package weave

import (
	"io"
	"strings"
)

// Adapter 解析一种 harness 的 jsonl，返回会话元信息与事件序列。
type Adapter func(r io.Reader, stem string) (Meta, []Event, error)

// AdapterFor 按 harness 名取解析器，未知 harness 退回通用解析器。
func AdapterFor(harness string) Adapter {
	for _, s := range Sources {
		if s.Harness == harness {
			return s.Adapter
		}
	}
	return adGeneric
}

// stripExt 去掉 .jsonl 后缀，得到 native_id 的兜底值。
func stripExt(stem string) string {
	return strings.TrimSuffix(stem, ".jsonl")
}

// adClaude 解析 ~/.claude/projects/*/*.jsonl。
func adClaude(r io.Reader, stem string) (Meta, []Event, error) {
	meta := Meta{NativeID: stripExt(stem)}
	var evs []Event
	err := iterObjs(r, func(line int, o map[string]any) error {
		if meta.Cwd == "" {
			meta.Cwd = str(o, "cwd")
		}
		switch str(o, "type") {
		case "summary":
			if t := str(o, "summary"); t != "" {
				meta.Title = t
			}
		case "user", "assistant":
			m := objOf(o, "message")
			role := str(m, "role")
			if role == "" {
				role = str(o, "type")
			}
			if meta.Model == "" {
				meta.Model = str(m, "model")
			}
			ts := o["timestamp"]
			switch c := m["content"].(type) {
			case string:
				add(&evs, ts, role, "message", c, "", line)
			case []any:
				for _, x := range c {
					it, ok := x.(map[string]any)
					if !ok {
						continue
					}
					switch str(it, "type") {
					case "text":
						add(&evs, ts, role, "message", str(it, "text"), "", line)
					case "thinking":
						add(&evs, ts, role, "reasoning", str(it, "thinking"), "", line)
					case "tool_use":
						add(&evs, ts, role, "tool_call", flatOrJSON(it["input"]), str(it, "name"), line)
					case "tool_result":
						add(&evs, ts, "tool", "tool_result", flatOrJSON(it["content"]), "", line)
					}
				}
			}
		}
		return nil
	})
	return meta, evs, err
}

// adCodex 解析 ~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl。
func adCodex(r io.Reader, stem string) (Meta, []Event, error) {
	meta := Meta{NativeID: stripExt(stem)}
	var evs []Event
	err := iterObjs(r, func(line int, o map[string]any) error {
		p := objOf(o, "payload")
		ts := o["timestamp"]
		switch str(o, "type") {
		case "session_meta":
			if v := str(p, "id"); v != "" {
				meta.NativeID = v
			}
			meta.Cwd = str(p, "cwd")
			if v := str(p, "model"); v != "" {
				meta.Model = v
			} else {
				meta.Model = str(p, "provider")
			}
		case "response_item":
			role := str(p, "role")
			switch str(p, "type") {
			case "message":
				add(&evs, ts, role, "message", flatText(p["content"], 0), "", line)
			case "function_call":
				add(&evs, ts, "assistant", "tool_call", flatOrJSON(p["arguments"]), str(p, "name"), line)
			case "custom_tool_call":
				add(&evs, ts, "assistant", "tool_call", flatOrJSON(p["input"]), str(p, "name"), line)
			case "function_call_output", "custom_tool_call_output":
				add(&evs, ts, "tool", "tool_result", flatOrJSON(p["output"]), "", line)
			case "reasoning":
				add(&evs, ts, "assistant", "reasoning", flatText(p["summary"], 0), "", line)
			}
		}
		return nil
	})
	return meta, evs, err
}

// adHermes 解析 ~/.hermes/sessions/*.jsonl。
func adHermes(r io.Reader, stem string) (Meta, []Event, error) {
	meta := Meta{NativeID: stripExt(stem)}
	var evs []Event
	err := iterObjs(r, func(line int, o map[string]any) error {
		role := str(o, "role")
		ts := o["timestamp"]
		switch role {
		case "session_meta":
			if v := str(o, "model"); v != "" {
				meta.Model = v
			}
			if v := str(o, "cwd"); v != "" {
				meta.Cwd = v
			}
		case "user", "assistant", "system":
			add(&evs, ts, role, "message", flatOrJSON(o["content"]), "", line)
		case "tool":
			add(&evs, ts, "tool", "tool_result", flatOrJSON(o["content"]), str(o, "name"), line)
		}
		return nil
	})
	return meta, evs, err
}

// adGeneric 解析 omp / pi 同构的 jsonl：按 role + content 抽取。
func adGeneric(r io.Reader, stem string) (Meta, []Event, error) {
	meta := Meta{NativeID: stripExt(stem)}
	var evs []Event
	err := iterObjs(r, func(line int, o map[string]any) error {
		ts := o["timestamp"]
		switch str(o, "type") {
		case "session":
			if v := str(o, "id"); v != "" {
				meta.NativeID = v
			}
			if v := str(o, "cwd"); v != "" {
				meta.Cwd = v
			}
			if v := str(o, "model"); v != "" {
				meta.Model = v
			} else if v := str(o, "modelId"); v != "" {
				meta.Model = v
			}
			return nil
		case "title", "title_change":
			if v := str(o, "title"); v != "" {
				meta.Title = v
			} else if d := objOf(o, "data"); d != nil {
				meta.Title = str(d, "title")
			}
			return nil
		case "model_change":
			if v := str(o, "modelId"); v != "" {
				meta.Model = v
			} else if v := str(o, "model"); v != "" {
				meta.Model = v
			}
			return nil
		}
		m := objOf(o, "message")
		role := str(o, "role")
		var content any = o["content"]
		if m != nil {
			if role == "" {
				role = str(m, "role")
			}
			if c, ok := m["content"]; ok {
				content = c
			}
		}
		if role != "" && content != nil {
			add(&evs, ts, role, "message", flatText(content, 0), "", line)
		}
		return nil
	})
	return meta, evs, err
}

// add 构造事件并追加，空文本自动丢弃。
func add(evs *[]Event, ts any, role, kind, text, tool string, line int) {
	if e, ok := mkEvent(ts, role, kind, text, tool, line); ok {
		*evs = append(*evs, e)
	}
}
