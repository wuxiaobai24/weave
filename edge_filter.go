package weave

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ProjectWhitelist 是「只上传这些项目下的会话」这条隐私边界。
// 空白名单表示不过滤；一旦给出，落不进任何前缀的会话都不出网。
// 过滤完全发生在边缘：hub 侧不知道白名单的存在，被拦下的字节根本没离开本机。
type ProjectWhitelist []string

const (
	// cwdHeadBytes 是找 cwd 的读取上限。多数 harness 的头几条记录就带 cwd，
	// 不必为了过滤把长会话整份解析一遍。
	cwdHeadBytes = 64 << 10
	// cwdHeadLines 用行数兜底，避免单行超长时永远读不到第二条记录。
	cwdHeadLines = 200
)

// ParseProjectPaths 展开 ~、转绝对路径并归一，空项直接丢掉。
// 相对路径按给出的当前工作目录展开，之后就一直按绝对路径比对。
func ParseProjectPaths(home string, paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		switch {
		case p == "~":
			p = home
		case strings.HasPrefix(p, "~/"):
			p = filepath.Join(home, p[2:])
		}
		if a, err := filepath.Abs(p); err == nil {
			p = a
		}
		out = append(out, filepath.Clean(p))
	}
	return out
}

// Contains 判断 cwd 是否落在某个项目根下。空白名单表示不过滤，任何 cwd 都算命中。
// 前缀必须带上分隔符：/code/app 不能吃掉 /code/application。
func (w ProjectWhitelist) Contains(cwd string) bool {
	if len(w) == 0 {
		return true
	}
	cwd = filepath.Clean(cwd)
	for _, p := range w {
		prefix := p
		if !strings.HasSuffix(prefix, string(os.PathSeparator)) {
			prefix += string(os.PathSeparator)
		}
		if cwd == p || strings.HasPrefix(cwd, prefix) {
			return true
		}
	}
	return false
}

// cwdMemo 缓存「文件 → cwd」的解析结果，避免每轮扫描都重读文件头。
// 空串表示解析过但没得到 cwd，同样算已缓存。
type cwdMemo struct {
	mu     sync.Mutex
	values map[string]string
}

func (m *cwdMemo) get(path string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.values[path]
	return v, ok
}

func (m *cwdMemo) set(path, cwd string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.values == nil {
		m.values = map[string]string{}
	}
	m.values[path] = cwd
}

// Allow 决定某个会话文件该不该上传。
// 白名单为空直接放行；否则解析出 cwd 再比对，解析不出来就拦下：
// 这是隐私边界，解不出归属就是不确定，不确定就不出网。
// 拦下的会话只在第一次遇到时打一行日志，长跑时不会刷屏。
func (e *Edge) Allow(path, harness string) bool {
	if len(e.projects) == 0 {
		return true
	}
	if e.cwdMemo == nil {
		e.cwdMemo = &cwdMemo{}
	}
	if cwd, ok := e.cwdMemo.get(path); ok {
		return cwd != "" && e.projects.Contains(cwd)
	}
	cwd := readCwdHead(path, harness)
	e.cwdMemo.set(path, cwd)
	if cwd == "" {
		e.Log.Warn("会话里找不到 cwd，按白名单边界不上传", "path", path, "harness", harness)
		return false
	}
	if !e.projects.Contains(cwd) {
		e.Log.Debug("cwd 不在白名单里，跳过", "path", path, "cwd", cwd)
		return false
	}
	return true
}

// readCwdHead 只读文件头部找 cwd。
// 先按各 harness 的已知形状取精确字段，整份头部都取不到时退一步：
// 头部任一行带 cwd 就用它——search_subagent 之类的子会话把 cwd 只写在
// 外层容器记录里，精确形状对不上。
func readCwdHead(path, harness string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	sc := bufio.NewScanner(io.LimitReader(f, cwdHeadBytes))
	sc.Buffer(make([]byte, 0, 1<<16), cwdHeadBytes)
	var fallback string
	for n := 0; n < cwdHeadLines && sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		var o map[string]any
		if err := dec.Decode(&o); err != nil || o == nil {
			continue
		}
		if v := probeCwd(o, harness); v != "" {
			return v
		}
		if fallback == "" {
			fallback = deepCwd(o, 0)
		}
	}
	return fallback
}

// deepCwd 在对象里递归找 cwd，深度上限 4 层。
// search_subagent 这类子会话把 cwd 包在 payload 里，只看顶层会漏。
func deepCwd(v any, depth int) string {
	if depth > 4 {
		return ""
	}
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	if s := str(m, "cwd"); s != "" {
		return s
	}
	for _, x := range m {
		if s := deepCwd(x, depth+1); s != "" {
			return s
		}
	}
	return ""
}

// probeCwd 按 harness 的头部记录形状取 cwd，取不到返回空串。
func probeCwd(o map[string]any, harness string) string {
	switch harness {
	case "claude":
		return str(o, "cwd")
	case "codex":
		if str(o, "type") == "session_meta" {
			return str(objOf(o, "payload"), "cwd")
		}
	case "hermes":
		if str(o, "role") == "session_meta" {
			return str(o, "cwd")
		}
	default:
		// omp / pi 与归档区里的未知 harness 都用 session 头。
		if str(o, "type") == "session" {
			return str(o, "cwd")
		}
	}
	return ""
}
