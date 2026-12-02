package weave

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// TestCapabilitiesHaveAPI 校验每条登记的能力都真的能在 API 上打到。
//
// 做法不是字符串匹配路由表（那能骗过检查），而是把 pattern 里的 {path}、{id}
// 换成真实值，走一遍完整的 serve 分派。
//
// 难点是区分两种 404：路由根本不认识这个路径，与「路由认识、但页面/对象不存在」。
// 后者是正常的业务结果，前者才是缺口。各 handler 认了路径但找不到动作时
// 回的是 "unknown action"，也要当成缺口。
func TestCapabilitiesHaveAPI(t *testing.T) {
	srv := testServer(t)
	h := srv.Handler()
	for _, c := range capabilities {
		target := fillPattern(c.APIPattern)
		code, msg := rawStatus(t, h, c.APIMethod, target)
		// GET 走的是只读路径，未实现的措辞最准确。
		// 非 GET 会先撞上放行名单，所以先确认放行名单有没有放它进去，
		// 再判断后面的路由与动作 —— 两层缺口分开报，人才知道该改哪一处。
		if c.APIMethod != http.MethodGet && isMethodGate(msg) {
			t.Errorf("%s: %s %s 被「只接受 GET」挡下 —— 没进 serve 的写端点放行名单",
				c.Name, c.APIMethod, c.APIPattern)
			continue
		}
		if isUnimplemented(msg) {
			t.Errorf("%s: %s %s 未实现（%d: %s）",
				c.Name, c.APIMethod, c.APIPattern, code, msg)
			continue
		}
		if code == http.StatusMethodNotAllowed {
			t.Errorf("%s: %s %s 返回 405 —— 路径存在但方法不匹配",
				c.Name, c.APIMethod, c.APIPattern)
		}
	}
}

// isUnimplemented 判断响应是不是「这个路径/动作没实现」。
// 路由层与各 handler 措辞不同，这里集中认一遍。
func isUnimplemented(msg string) bool {
	for _, s := range []string{"no such endpoint", "unknown action"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// isMethodGate 判断响应是不是被 serve 的「只接受 GET」挡住。
func isMethodGate(msg string) bool {
	return strings.Contains(msg, "only GET is supported")
}

// TestCapabilitiesNamesUnique 校验 name 不重复，否则报错时定位不到。
func TestCapabilitiesNamesUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range capabilities {
		if c.Name == "" {
			t.Fatal("有一条能力没有 name")
		}
		if seen[c.Name] {
			t.Fatalf("能力名重复: %s", c.Name)
		}
		seen[c.Name] = true
	}
}

// TestCapabilitiesStoresExist 校验 store 字段指向真实类型。
// Session 是例外：会话不是 store 类型，查询直接落在 SQL 上（hub.go / query.go），
// 所以它不参与 store 那种「新增方法要不要开 API」的反向检查。
func TestCapabilitiesStoresExist(t *testing.T) {
	for _, c := range capabilities {
		if c.Store == "" {
			t.Errorf("%s 没写 store", c.Name)
			continue
		}
		if c.Store == "Session" {
			continue
		}
		if _, ok := storeType(c.Store); !ok {
			t.Errorf("%s: store %q 不是已知的 store 类型", c.Name, c.Store)
		}
	}
}

// TestStoreMethodsHaveCapability 是兜底闸门：store 层新增的公开方法，
// 要么在能力表里有登记，要么写进 allow 说明为什么只走内部路径。
//
// 这条测试的价值在于「加功能时不需要记得改它」—— 不记得就会失败。
// allow 里的每一条都要写清原因，否则下一个人不知道该不该开 API。
func TestStoreMethodsHaveCapability(t *testing.T) {
	// 有意不开 API 的方法，逐条写明原因。
	allow := map[string]string{
		// 内部工具：把 sources 绑上内容指纹，写入路径内部调用。
		"Wiki.EventFingerprint": "内部查询：按 sid+seq 取内容指纹",
		"Wiki.WithFingerprints": "内部工具：把 sources 绑上指纹",
		// 只读辅助：已经包含在某个读端点的响应里，单独开一条没有语义。
		"Wiki.Backlinks":        "包含在 wiki.read 的 backlinks 字段里",
		"Wiki.CountDrafts":      "导航角标计数，已包含在 wiki.list",
		"Wiki.Confirmed":        "包含在 wiki.read 的 confirmed_at/confirmed_by 字段里",
		"WikiCommentStore.ByID": "包含在 wiki.comment.list 里",
		"GateStore.Body":        "包含在 gate.read 里",
		"GateStore.Comments":    "包含在 gate.read 的 comments 字段里",
		// 由别的动作顺带完成，不需要单独入口。
		"GateStore.Expire": "由 gate.wait 与 gate.list 顺带触发",
		"GateStore.Get":    "Show 的一半，不开只含元信息的端点",
		// 列表的派生视图：同一份数据换个分组，客户端自己能筛。
		"MessageStore.Count":       "总数已在 /v1/messages 的 total 字段里",
		"MessageStore.CountUnread": "未读数客户端按 unread 筛；角标是 Web 专属",
		"MessageStore.Inbox":       "按 kind 与已读分组的视图，客户端自己分",
		// 实现细节。
		"ArtifactStore.FilePath": "内部：产物落盘路径",
		// API 的删除有意只删记录、不清盘：内容寻址的文件留着，别处再传同一份内容不必重写。
		"ArtifactStore.Remove": "见 artifact.delete 的注释：只删记录，不删文件",
	}

	for _, st := range []string{"Wiki", "WikiCommentStore", "ReviewStore", "GateStore", "MessageStore", "ArtifactStore"} {
		typ, ok := storeType(st)
		if !ok {
			continue
		}
		for _, m := range exportedMethods(typ) {
			key := st + "." + m
			if coveredByCapability(st, m) || allow[key] != "" {
				continue
			}
			t.Errorf("store 方法 %s 既没有对应的 API 能力，也没在 allow 里说明原因。\n"+
				"要么在 capability.go 里加一行，要么在本测试的 allow 里写清为什么不开 API。", key)
		}
	}
}

// TestCapabilityCLIShape 校验能力表里的 CLI 名是「组 子命令」或单个子命令。
// 与 cmdUsages 的逐一比对在 cmd/weave 包做（那边能看到 cmdUsages）。
func TestCapabilityCLIShape(t *testing.T) {
	for _, c := range capabilities {
		if c.CLI == "" {
			continue
		}
		if strings.TrimSpace(c.CLI) != c.CLI {
			t.Errorf("%s: CLI 名有多余空白 %q", c.Name, c.CLI)
		}
		// 允许「wiki comment add」这种三段式：组 / 子命令 / 动作。
		if n := len(strings.Fields(c.CLI)); n > 3 {
			t.Errorf("%s: CLI 名 %q 层级过深", c.Name, c.CLI)
		}
	}
}

// fillPattern 把占位符换成能打到真实路由的值。
// 值不要求内容存在：这里只关心「路径归谁」，不关心查到了什么。
func fillPattern(p string) string {
	return strings.NewReplacer(
		"{path}", "topics/probe.md",
		"{id}", "1",
	).Replace(p)
}

// rawStatus 发一个请求，返回状态码与错误信封里的 message。
// 带 Bearer 头，避免被 401 挡在路由之前。
func rawStatus(t *testing.T, h http.Handler, method, target string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer s3cret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body.Error.Message
}

// coveredByCapability 判断某个 store 方法是否已被某条能力覆盖。
// 用能力表里写死的 StoreMethod 比对，不做命名推测。
func coveredByCapability(store, method string) bool {
	for _, c := range capabilities {
		if c.Store == store && c.StoreMethod == method {
			return true
		}
	}
	return false
}

// storeType 按名字取 store 的反射类型。
func storeType(name string) (reflect.Type, bool) {
	switch name {
	case "Wiki":
		return reflect.TypeOf(Wiki{}), true
	case "WikiCommentStore":
		return reflect.TypeOf(WikiCommentStore{}), true
	case "ReviewStore":
		return reflect.TypeOf(ReviewStore{}), true
	case "GateStore":
		return reflect.TypeOf(GateStore{}), true
	case "MessageStore":
		return reflect.TypeOf(MessageStore{}), true
	case "ArtifactStore":
		return reflect.TypeOf(ArtifactStore{}), true
	}
	return nil, false
}

// exportedMethods 列出类型的导出方法名。
func exportedMethods(t reflect.Type) []string {
	var out []string
	seen := map[string]bool{}
	for _, rt := range []reflect.Type{t, reflect.PointerTo(t)} {
		for i := 0; i < rt.NumMethod(); i++ {
			m := rt.Method(i)
			if !m.IsExported() || seen[m.Name] {
				continue
			}
			seen[m.Name] = true
			out = append(out, m.Name)
		}
	}
	return out
}
