package weave

// capability.go 定义「一项能力」以及它在三个入口上的照应关系。
//
// 这里解决的是「新加的能力会不会漏掉某个入口」这个问题 —— 靠人记纪律总会漏，
// 所以把关系写成数据，再用测试盯住：
//
//   - 每一项能力都必须在 API 上有对应的路由（api_method + api_pattern）；
//   - CLI 有对应命令的（cli 非空），那行命令必须真的在 cmd/weave/help.go 的
//     cmdUsages 里，而且说明文字与这里一致；
//   - Web 有对应页面的（web 非空），那页必须能渲染出 200。
//
// 新增能力时先在下面写一行，再补实现。测试会先失败，逼着把三处都补齐 ——
// 这比在三个地方各写一遍、再指望 review 时想起来要可靠。

// Capability 是一项能力的登记项。
//   - name：稳定标识，测试报错时用它定位；
//   - store：这项能力落在哪个 store 上（Wiki / GateStore / ...），供反射兜底检查用；
//   - api_method / api_pattern：API 入口。pattern 里的 {path}、{id} 是占位符；
//   - cli：CLI 子命令名，空表示这项能力只有 API（例如批量重建）；
//   - web：对应的页面地址前缀，空表示没有专属页面。
type Capability struct {
	Name  string
	Store string
	// StoreMethod 是这项能力落在 store 上的方法名。写死它是为了让
	// 「store 新增方法有没有开 API」能精确比对，不靠命名推测。
	StoreMethod string
	APIMethod   string
	APIPattern  string
	CLI         string
	Web         string
}

// capabilities 是全部能力的单一真相源。
//
// 写这一张表的目的不是覆盖 HTTP 路由表（那是 serve.go 的职责），而是把
// 「一项业务能力」在 API / CLI / Web 三处的落点摆在一起，让空缺一眼可见。
var capabilities = []Capability{
	// —— 会话与检索 ——
	{Name: "session.list", Store: "Session", StoreMethod: "List", APIMethod: "GET", APIPattern: "/v1/sessions", CLI: "sessions", Web: "/sessions"},
	{Name: "session.read", Store: "Session", StoreMethod: "Show", APIMethod: "GET", APIPattern: "/v1/sessions/{id}", CLI: "show", Web: "/s/"},
	{Name: "session.search", Store: "Session", StoreMethod: "Search", APIMethod: "GET", APIPattern: "/v1/search", CLI: "search", Web: "/search"},
	{Name: "session.timeline", Store: "Session", StoreMethod: "Timeline", APIMethod: "GET", APIPattern: "/v1/timeline", Web: "/"},
	{Name: "session.machines", Store: "Session", StoreMethod: "Machines", APIMethod: "GET", APIPattern: "/v1/machines", Web: "/sessions"},

	// —— wiki 页面 ——
	{Name: "wiki.list", Store: "Wiki", StoreMethod: "List", APIMethod: "GET", APIPattern: "/v1/wiki", CLI: "wiki ls", Web: "/wiki"},
	{Name: "wiki.read", Store: "Wiki", StoreMethod: "Read", APIMethod: "GET", APIPattern: "/v1/wiki/pages/{path}", CLI: "wiki read", Web: "/wiki/"},
	{Name: "wiki.write", Store: "Wiki", StoreMethod: "Write", APIMethod: "POST", APIPattern: "/v1/wiki/pages/{path}/write", CLI: "wiki write", Web: "/wiki/"},
	{Name: "wiki.patch", Store: "Wiki", StoreMethod: "Patch", APIMethod: "POST", APIPattern: "/v1/wiki/pages/{path}/patch", CLI: "wiki patch", Web: "/wiki/"},
	{Name: "wiki.rename", Store: "Wiki", StoreMethod: "Rename", APIMethod: "POST", APIPattern: "/v1/wiki/pages/{path}/rename", CLI: "wiki rename", Web: "/wiki/"},
	{Name: "wiki.publish", Store: "Wiki", StoreMethod: "Publish", APIMethod: "POST", APIPattern: "/v1/wiki/pages/{path}/publish", CLI: "wiki publish", Web: "/wiki/"},
	{Name: "wiki.publish_all", Store: "Wiki", StoreMethod: "PublishPrefix", APIMethod: "POST", APIPattern: "/v1/wiki/publish", CLI: "wiki publish"},
	{Name: "wiki.confirm", Store: "Wiki", StoreMethod: "Confirm", APIMethod: "POST", APIPattern: "/v1/wiki/pages/{path}/confirm", CLI: "wiki confirm"},
	{Name: "wiki.delete", Store: "Wiki", StoreMethod: "Delete", APIMethod: "DELETE", APIPattern: "/v1/wiki/pages/{path}", CLI: "wiki delete"},
	{Name: "wiki.rebuild", Store: "Wiki", StoreMethod: "Rebuild", APIMethod: "POST", APIPattern: "/v1/wiki/rebuild", CLI: "wiki rebuild"},
	{Name: "wiki.lint", Store: "Wiki", StoreMethod: "Lint", APIMethod: "GET", APIPattern: "/v1/wiki/lint", CLI: "wiki lint"},
	{Name: "wiki.links", Store: "Wiki", StoreMethod: "Read", APIMethod: "GET", APIPattern: "/v1/wiki/pages/{path}/links", CLI: "wiki links", Web: "/wiki/"},

	// —— 页面批注 ——
	{Name: "wiki.comment.add", Store: "WikiCommentStore", StoreMethod: "Add", APIMethod: "POST", APIPattern: "/v1/wiki/comments", CLI: "wiki comment add", Web: "/wiki/"},
	{Name: "wiki.comment.list", Store: "WikiCommentStore", StoreMethod: "List", APIMethod: "GET", APIPattern: "/v1/wiki/pages/{path}/comments", CLI: "wiki comments"},
	{Name: "wiki.comment.reply", Store: "WikiCommentStore", StoreMethod: "Add", APIMethod: "POST", APIPattern: "/v1/wiki/comments/{id}/reply", CLI: "wiki comment reply"},
	{Name: "wiki.comment.resolve", Store: "WikiCommentStore", StoreMethod: "Resolve", APIMethod: "POST", APIPattern: "/v1/wiki/comments/resolve", CLI: "wiki comment resolve", Web: "/wiki/"},

	// —— 评审 ——
	{Name: "review.list", Store: "ReviewStore", StoreMethod: "List", APIMethod: "GET", APIPattern: "/v1/reviews", CLI: "review ls", Web: "/reviews"},
	{Name: "review.read", Store: "ReviewStore", StoreMethod: "Show", APIMethod: "GET", APIPattern: "/v1/reviews/{id}", CLI: "review show", Web: "/review/"},
	{Name: "review.open", Store: "ReviewStore", StoreMethod: "Open", APIMethod: "POST", APIPattern: "/v1/reviews", CLI: "review open"},
	{Name: "review.comment.add", Store: "ReviewStore", StoreMethod: "AddComment", APIMethod: "POST", APIPattern: "/v1/reviews/{id}/comment", CLI: "review comment add", Web: "/review/"},
	{Name: "review.submit", Store: "ReviewStore", StoreMethod: "Submit", APIMethod: "POST", APIPattern: "/v1/reviews/{id}/submit", CLI: "review submit", Web: "/review/"},
	{Name: "review.reply", Store: "ReviewStore", StoreMethod: "Reply", APIMethod: "POST", APIPattern: "/v1/reviews/{id}/reply", CLI: "review reply"},
	{Name: "review.done", Store: "ReviewStore", StoreMethod: "Done", APIMethod: "POST", APIPattern: "/v1/reviews/{id}/done", CLI: "review done"},

	// —— 闸门 ——
	{Name: "gate.list", Store: "GateStore", StoreMethod: "List", APIMethod: "GET", APIPattern: "/v1/gates", CLI: "gate ls", Web: "/gates"},
	{Name: "gate.read", Store: "GateStore", StoreMethod: "Show", APIMethod: "GET", APIPattern: "/v1/gates/{id}", CLI: "gate show", Web: "/gate/"},
	{Name: "gate.open", Store: "GateStore", StoreMethod: "Open", APIMethod: "POST", APIPattern: "/v1/gates", CLI: "gate open"},
	{Name: "gate.decide", Store: "GateStore", StoreMethod: "Decide", APIMethod: "POST", APIPattern: "/v1/gates/{id}/decide", CLI: "gate decide", Web: "/gate/"},
	{Name: "gate.comment", Store: "GateStore", StoreMethod: "AddComment", APIMethod: "POST", APIPattern: "/v1/gates/{id}/comment", CLI: "gate comment", Web: "/gate/"},
	{Name: "gate.wait", Store: "GateStore", StoreMethod: "Show", APIMethod: "GET", APIPattern: "/v1/gates/{id}/wait", CLI: "gate wait", Web: "/gate/"},

	// —— 消息 ——
	{Name: "message.list", Store: "MessageStore", StoreMethod: "List", APIMethod: "GET", APIPattern: "/v1/messages", CLI: "msg ls", Web: "/inbox"},
	{Name: "message.send", Store: "MessageStore", StoreMethod: "Send", APIMethod: "POST", APIPattern: "/v1/messages", CLI: "send"},
	{Name: "message.read", Store: "MessageStore", StoreMethod: "Read", APIMethod: "POST", APIPattern: "/v1/messages/read", CLI: "msg read", Web: "/inbox"},
	{Name: "message.reply", Store: "MessageStore", StoreMethod: "Reply", APIMethod: "POST", APIPattern: "/v1/messages/reply", CLI: "msg reply", Web: "/inbox"},

	// —— 产物 ——
	{Name: "artifact.list", Store: "ArtifactStore", StoreMethod: "List", APIMethod: "GET", APIPattern: "/v1/artifacts", CLI: "artifact ls", Web: "/artifacts"},
	{Name: "artifact.read", Store: "ArtifactStore", StoreMethod: "ByID", APIMethod: "GET", APIPattern: "/v1/artifacts/{id}", CLI: "artifact show", Web: "/a/"},
	{Name: "artifact.put", Store: "ArtifactStore", StoreMethod: "Put", APIMethod: "POST", APIPattern: "/v1/artifacts", CLI: "artifact put"},
	{Name: "artifact.delete", Store: "ArtifactStore", StoreMethod: "RemoveRecord", APIMethod: "DELETE", APIPattern: "/v1/artifacts/{id}", CLI: "artifact rm"},
	{Name: "artifact.sign", Store: "ArtifactStore", StoreMethod: "ByID", APIMethod: "POST", APIPattern: "/v1/artifacts/{id}/sign", CLI: "artifact sign"},
}

// Capabilities 返回能力表的副本，供 CLI 与测试读取。
// 返回副本是为了让调用方改不动真相源。
func Capabilities() []Capability {
	out := make([]Capability, len(capabilities))
	copy(out, capabilities)
	return out
}
