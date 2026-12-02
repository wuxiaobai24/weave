package weave

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 闸门的两个 Web 路径：列表页与单条详情页。
const (
	gatesURLPrefix = "/gates"
	gateURLPrefix  = "/gate"
)

// 闸门详情页上的两个写入口后缀。
const (
	gateDecideSuffix  = "/decide"
	gateCommentSuffix = "/comment"
)

// gatePath 解析 /gate/{id}、/gate/{id}/decide、/gate/{id}/comment。
func gatePath(p string) (id int64, action string, ok bool) {
	if p != gateURLPrefix && !strings.HasPrefix(p, gateURLPrefix+"/") {
		return 0, "", false
	}
	rest := strings.Trim(strings.TrimPrefix(p, gateURLPrefix), "/")
	if rest == "" {
		return 0, "", false
	}
	ids, action, _ := strings.Cut(rest, "/")
	n, err := strconv.ParseInt(ids, 10, 64)
	if err != nil || n <= 0 {
		return 0, "", false
	}
	switch action {
	case "", "decide", "comment":
		return n, action, true
	}
	return 0, "", false
}

// isGateAction 判断 POST 是否打在闸门的两个写入口上。
func isGateAction(p string) bool {
	_, action, ok := gatePath(p)
	return ok && action != ""
}

// gates 返回绑定当前库的 GateStore。Author 留空：Web 上的决定与批注只认请求身份。
func (s *Server) gates() *GateStore {
	return &GateStore{DB: s.DB, Now: s.Now}
}

// gateStatusLabel 把状态翻成页面上给人看的两个汉字。
func gateStatusLabel(status string) string {
	switch status {
	case GatePending:
		return "待决定"
	case GateApproved:
		return "通过"
	case GateAnnotated:
		return "留了批注"
	case GateDismissed:
		return "驳回"
	case GateExpired:
		return "已过期"
	}
	return status
}

// validGateStatus 判断查询参数里的状态是否认得。
func validGateStatus(status string) bool {
	switch status {
	case GatePending, GateApproved, GateAnnotated, GateDismissed, GateExpired:
		return true
	}
	return false
}

// gateWait 把时长压成「12 分钟」这样的短文本，页面用它显示这条闸门等人等了多久。
func gateWait(d time.Duration) string {
	switch {
	case d < 0:
		return "0 分钟"
	case d < time.Minute:
		return "不到 1 分钟"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " 分钟"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + " 小时"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + " 天"
}

// gateWaitedOf 算一条闸门在人手里待了多久：已决的算到决定那一刻，没决的算到现在。
func gateWaitedOf(g Gate, now time.Time) string {
	start, err := time.Parse(time.RFC3339Nano, g.CreatedAt)
	if err != nil {
		return ""
	}
	if !g.Decided() {
		return "已等 " + gateWait(now.Sub(start))
	}
	end := now
	if t, err := time.Parse(time.RFC3339Nano, g.DecidedAt); err == nil {
		end = t
	}
	return "等了 " + gateWait(end.Sub(start))
}

// gateCommentCounts 一次查出全部闸门的批注条数，键是 gate id。
func gateCommentCounts(db *sql.DB) map[int64]int {
	out := map[int64]int{}
	rows, err := db.Query(`SELECT path, COUNT(*) FROM wiki_comments
		WHERE path LIKE 'gate:%' GROUP BY path`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var n int
		if err := rows.Scan(&path, &n); err != nil {
			return out
		}
		if id, err := strconv.ParseInt(strings.TrimPrefix(path, "gate:"), 10, 64); err == nil {
			out[id] = n
		}
	}
	return out
}

// gateRow 是列表页的一行。
type gateRow struct {
	ID          int64
	Title       string
	Kind        string
	Status      string
	StatusLabel string
	Author      string
	Machine     string
	Short       string
	Comments    int
	When        string
	Waited      string
	Note        string
	DecidedBy   string
}

// countPendingGates 数一遍还等着的闸门，导航角标用它；查库失败时当 0。
func (s *Server) countPendingGates() int {
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM gates WHERE status=?`, GatePending).Scan(&n); err != nil {
		return 0
	}
	return n
}

// gatesPage 是 /gates 的视图。待决定的排在前，已决定的折在后面。
type gatesPage struct {
	pageCommon
	Pending []gateRow
	Done    []gateRow
	Total   int
	Status  string
	Filters []gateFilterView
}

// gateFilterView 是列表页顶部的一个状态筛选项。
type gateFilterView struct {
	Label string
	Href  string
	On    bool
}

// gateFilters 按状态生成筛选项；全部在模板里单列，这里只给带 status 的几项。
func gateFilters(current string) []gateFilterView {
	out := make([]gateFilterView, 0, 5)
	for _, s := range []string{GatePending, GateApproved, GateAnnotated, GateDismissed, GateExpired} {
		out = append(out, gateFilterView{Label: gateStatusLabel(s),
			Href: gatesURLPrefix + "?status=" + s, On: current == s})
	}
	return out
}

// gatePage 是 /gate/{id} 的视图。
type gatePage struct {
	pageCommon
	ID          int64
	Title       string
	Kind        string
	Status      string
	StatusLabel string
	// Pending 为真时页面露出三个决定按钮与段落加号；已决只读。
	Pending    bool
	Hash       string
	Author     string
	Machine    string
	Created    string
	Decided    string
	DecidedBy  string
	Note       string
	SessionID  int64
	Waited     string
	TTL        string
	PageURL    string
	DecideURL  string
	CommentURL string
	LoggedIn   bool
	Body       template.HTML
	Comments   []wikiThreadView
	CommentN   int
	MarksJSON  template.JS
	Error      string
}

// handleWebGates 渲染 `/gates`：标题、提交方、机器、等待时长与批注数。
func (s *Server) handleWebGates(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	status := queryValue(r, "status")
	if status != "" && !validGateStatus(status) {
		s.renderError(ctx, w, http.StatusBadRequest,
			"status 应是 pending|approved|annotated|dismissed|expired")
		return
	}
	list, err := s.gates().List(GateFilter{Status: status, Limit: 100})
	if err != nil {
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	counts := gateCommentCounts(s.DB)
	now := s.now()
	p := gatesPage{pageCommon: s.common(ctx, r, "闸门"), Total: len(list), Status: status,
		Filters: gateFilters(status)}
	for _, g := range list {
		row := gateRow{ID: g.ID, Title: g.Title, Kind: g.Kind,
			Status: g.Status, StatusLabel: gateStatusLabel(g.Status),
			Author: g.Author, Machine: g.Machine, Short: g.ShortHash(),
			Comments: counts[g.ID], When: fmtTS(g.CreatedAt),
			Waited: gateWaitedOf(g, now), Note: g.Note, DecidedBy: g.DecidedBy}
		if g.Status == GatePending {
			p.Pending = append(p.Pending, row)
			continue
		}
		p.Done = append(p.Done, row)
	}
	s.render(w, http.StatusOK, webTmplGates, p)
}

// handleWebGate 分发 /gate/{id} 的读写：详情页、决定、加批注。
func (s *Server) handleWebGate(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	id, action, ok := gatePath(r.URL.Path)
	if !ok {
		s.renderError(ctx, w, http.StatusNotFound, "没有这个页面")
		return
	}
	if r.Method == http.MethodPost {
		switch action {
		case "decide":
			s.handleGateDecide(ctx, w, r, id)
		case "comment":
			s.handleGateComment(ctx, w, r, id)
		default:
			s.renderError(ctx, w, http.StatusMethodNotAllowed, "这个地址只接受 GET")
		}
		return
	}
	if action != "" {
		s.renderError(ctx, w, http.StatusNotFound, "没有这个页面")
		return
	}
	s.renderGate(ctx, w, r, id, http.StatusOK, "")
}

// handleGateDecide 收三个按钮之一：通过 / 留有批注 / 驳回，附言随决定一起入库。
func (s *Server) handleGateDecide(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	by := AuthorOf(r)
	if by == "" {
		by = "human"
	}
	g, err := s.gates().Decide(id, strings.TrimSpace(r.PostFormValue("status")), by,
		r.PostFormValue("note"))
	switch {
	case err == nil:
		http.Redirect(w, r, gateURLPrefix+"/"+strconv.FormatInt(g.ID, 10), http.StatusFound)
	case errors.Is(err, ErrGateNotFound):
		s.renderError(ctx, w, http.StatusNotFound, "闸门 "+strconv.FormatInt(id, 10)+" 不存在")
	case errors.Is(err, ErrGateDecided):
		// 已决就不许反悔改决定：把当时那个决定摆出来，要改就让 agent 重新 open 一条。
		s.renderGate(ctx, w, r, id, http.StatusConflict, err.Error())
	default:
		s.renderGate(ctx, w, r, id, http.StatusBadRequest, err.Error())
	}
}

// handleGateComment 收页面上的段落批注，写进 wiki_comments，path 用 gate:<id>。
func (s *Server) handleGateComment(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64) {
	g, err := s.gates().Get(id)
	if err != nil {
		if errors.Is(err, ErrGateNotFound) {
			s.renderError(ctx, w, http.StatusNotFound, "闸门 "+strconv.FormatInt(id, 10)+" 不存在")
			return
		}
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	if g.Decided() {
		s.renderGate(ctx, w, r, id, http.StatusConflict,
			"这条闸门已经决定了，追加意见要让 agent 重新 open 一条")
		return
	}
	anchor := strings.TrimSpace(r.PostFormValue("anchor"))
	if _, ok := gateBlockOf(g, anchor); !ok {
		s.renderGate(ctx, w, r, id, http.StatusBadRequest, "这个锚点不在正文里，请刷新页面重试")
		return
	}
	c, err := s.wikiCommentsWith(r).Add(WikiComment{
		Path: GateCommentPath(id), Anchor: anchor, Quote: r.PostFormValue("quote"),
		Body: r.PostFormValue("body"), ParentID: parseID(r.PostFormValue("parent")),
	})
	if err != nil {
		s.renderGate(ctx, w, r, id, http.StatusBadRequest, err.Error())
		return
	}
	http.Redirect(w, r, gateURLPrefix+"/"+strconv.FormatInt(id, 10)+"#c"+
		strconv.FormatInt(c.ID, 10), http.StatusFound)
}

// renderGate 渲染一条闸门：正文走与 wiki 同一条渲染路径，段落锚点才与加号脚本对得上。
func (s *Server) renderGate(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64, code int, msg string) {
	g, err := s.gates().Show(id)
	if err != nil {
		if errors.Is(err, ErrGateNotFound) {
			s.renderError(ctx, w, http.StatusNotFound, "闸门 "+strconv.FormatInt(id, 10)+" 不存在")
			return
		}
		s.renderError(ctx, w, http.StatusInternalServerError, err.Error())
		return
	}
	pageURL := gateURLPrefix + "/" + strconv.FormatInt(g.ID, 10)
	p := gatePage{
		pageCommon:  s.common(ctx, r, "闸门 "+g.Title),
		ID:          g.ID,
		Title:       g.Title,
		Kind:        g.Kind,
		Status:      g.Status,
		StatusLabel: gateStatusLabel(g.Status),
		Pending:     !g.Decided(),
		Hash:        g.ShortHash(),
		Author:      g.Author,
		Machine:     g.Machine,
		Created:     fmtTS(g.CreatedAt),
		Decided:     fmtTS(g.DecidedAt),
		DecidedBy:   g.DecidedBy,
		Note:        g.Note,
		SessionID:   g.SessionID,
		Waited:      gateWaitedOf(g, s.now()),
		TTL:         gateTTLText(g.TTLSeconds),
		PageURL:     pageURL,
		DecideURL:   pageURL + gateDecideSuffix,
		CommentURL:  pageURL + gateCommentSuffix,
		LoggedIn:    s.webAuthed(),
		Body:        renderWikiTitle(g.Body, g.Title),
		CommentN:    len(g.Comments),
		Error:       msg,
	}
	p.Comments = buildCommentViews(g.Comments, GateCommentPath(g.ID))
	// 角标只贴在正文里仍存在的锚点上；漂移的批注照常列在右侧，靠 quote 认人。
	live := map[string]bool{}
	for _, b := range wikiBlocks(wikiSourceOf(g.Body, g.Title)) {
		live[b.Anchor] = true
	}
	marks := map[string]int{}
	for _, th := range p.Comments {
		if th.Open > 0 && live[th.Anchor] {
			marks[th.Anchor] = th.Open
		}
	}
	if b, err := json.Marshal(marks); err == nil {
		p.MarksJSON = template.JS(b)
	}
	s.render(w, code, webTmplGate, p)
}

// gateTTLText 把 ttl 秒数写成「30 分钟 / 不过期」，页面与 CLI 都靠它说清时限。
func gateTTLText(sec int64) string {
	if sec <= 0 {
		return "不过期"
	}
	return gateWait(time.Duration(sec) * time.Second)
}

// gatesListTmpl 是 /gates 的正文：待决定的排在前，已决定的折在后面。
const gatesListTmpl = `{{define "body"}}
<h1>闸门 <span class="n">共 {{.Total}} 个</span></h1>
<div class="switch">
  <a{{if eq .Status ""}} class="on"{{end}} href="/gates">全部</a>
{{range .Filters}}  <a{{if .On}} class="on"{{end}} href="{{.Href}}">{{.Label}}</a>
{{end}}</div>
<h2>待决定 · {{len .Pending}}</h2>
{{if .Pending}}<ul class="rvlist">
{{range .Pending}}  <li class="pending card">
    <div class="rvhead">
      <a href="/gate/{{.ID}}">#{{.ID}} {{.Title}}</a>
      <span class="badge pending">{{.StatusLabel}}</span>
      <span>{{.Kind}}</span>
      <span>批注 {{.Comments}}</span>
      <span class="stat">{{.When}} · {{.Waited}}</span>
    </div>
    <div class="rvsub">{{with .Author}}{{.}}{{else}}—{{end}} · {{with .Machine}}{{.}}{{else}}—{{end}} · hash {{.Short}}</div>
  </li>
{{end}}</ul>
{{else}}<p class="empty">没有等着的闸门。agent 用 <code>weave gate open</code> 提交一份等你决定的计划。</p>
{{end}}
<h2>已决定 · {{len .Done}}</h2>
{{if .Done}}<ul class="rvlist">
{{range .Done}}  <li class="{{.Status}} card">
    <div class="rvhead">
      <a href="/gate/{{.ID}}">#{{.ID}} {{.Title}}</a>
      <span class="badge {{.Status}}">{{.StatusLabel}}</span>
      <span>{{.Kind}}</span>
      <span>批注 {{.Comments}}</span>
      <span class="stat">{{.When}} · {{.Waited}}</span>
    </div>
    <div class="rvsub">{{with .DecidedBy}}{{.}} 决定了{{else}}—{{end}}{{with .Note}} · {{.}}{{end}} · hash {{.Short}}</div>
  </li>
{{end}}</ul>
{{else}}<p class="empty">还没有被决定过的闸门。</p>
{{end}}
{{end}}`

// gateTmpl 是 /gate/{id} 的正文：渲染后的计划 + 右侧批注栏 + 三个决定按钮。
// 加号脚本与 wiki 页面同一套结构：块右侧挂加号，点开内联表单 POST 到 data-comment-url。
const gateTmpl = `{{define "body"}}
<div class="wiki"{{if .Pending}} data-comment-url="{{.CommentURL}}" data-csrf="{{.CSRF}}" data-marks="{{.MarksJSON}}"{{end}}>
<div>
<div class="whead">
<h1>{{.Title}}</h1>
<div class="pacts"><a href="/gates">全部闸门 →</a></div>
</div>
<p class="muted"><span class="tag {{.Status}}">{{.StatusLabel}}</span>{{.Kind}} · {{with .Author}}{{.}}{{else}}—{{end}} · {{with .Machine}}{{.}}{{else}}—{{end}} · {{.Created}} · hash {{.Hash}}</p>
{{if .Error}}<p class="warnbar">{{.Error}}</p>
{{end}}{{if .Pending}}<section class="box gateact">
  <h2>你的决定</h2>
  <p class="muted">提交后 agent 会在下次轮询时看到；这一页的决定不能再改，要补意见请让 agent 重新提交一版。</p>
  <form method="post" action="{{.DecideURL}}">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <textarea name="note" placeholder="附言（可选）"></textarea>
    <div class="gbtns">
      <button type="submit" name="status" value="approved">通过</button>
      <button type="submit" name="status" value="annotated">留有批注</button>
      <button type="submit" name="status" value="dismissed" class="del">驳回</button>
      <span class="n">{{.Waited}} · {{.TTL}}</span>
    </div>
  </form>
</section>
{{else}}<section class="box gatedone">
  <h2>决定 · {{.StatusLabel}}</h2>
  <dl class="kv">
    <div><dt>决定人</dt><dd>{{with .DecidedBy}}{{.}}{{else}}—{{end}}</dd></div>
    <div><dt>时间</dt><dd>{{with .Decided}}{{.}}{{else}}—{{end}}</dd></div>
    <div><dt>等待</dt><dd>{{.Waited}}</dd></div>
    <div><dt>hash</dt><dd>{{.Hash}}</dd></div>
  </dl>
{{with .Note}}  <p class="cbody">{{.}}</p>
{{end}}  <p class="muted">agent 已能在下一次轮询里读到这个决定，这一页只留作追溯。</p>
</section>
{{end}}<article class="md box">{{.Body}}</article>
<section class="blk box" id="comments">
  <h2>批注 · {{.CommentN}}</h2>
{{range $th := .Comments}}  <div class="cthread" id="a-{{$th.Anchor}}">
    <div class="cquote">「{{$th.Quote}}」 <span class="n">anchor:{{$th.Short}}</span></div>
{{range $th.Items}}    <div class="citem{{if .Resolved}} done{{end}}" id="c{{.ID}}">
      <div class="chead"><span class="cauthor">{{.Author}}</span><span class="n">{{.When}}</span></div>
      <div class="cbody">{{.Body}}</div>
{{range .Replies}}      <div class="creply" id="c{{.ID}}"><div class="chead"><span class="cauthor">{{.Author}}</span><span class="n">{{.When}}</span></div><div class="cbody">{{.Body}}</div></div>
{{end}}    </div>
{{end}}  </div>
{{else}}  <p class="empty">{{if .Pending}}还没有批注。段落右侧的加号可以留一条。{{else}}这条闸门没有留批注。{{end}}</p>
{{end}}</section>
{{if .Pending}}<script>
(function(){
  var root=document.querySelector('.wiki');
  var url=root.getAttribute('data-comment-url');
  var csrf=root.getAttribute('data-csrf');
  var marks=JSON.parse(root.getAttribute('data-marks')||'{}');
  // 每个带锚点的块：右侧挂一个加号，有未解决批注时换成数字角标。
  Array.prototype.forEach.call(document.querySelectorAll('article.md [data-a]'),function(el){
    var a=el.getAttribute('data-a');
    var n=marks[a]||0;
    var btn=document.createElement('button');
    btn.type='button';
    btn.className='cmark'+(n?' has':'');
    btn.textContent=n?String(n):'+';
    btn.title=n?'查看 '+n+' 条未解决批注':'给这一段加批注';
    if(n){btn.addEventListener('click',function(){location.hash='a-'+a;});el.appendChild(btn);return;}
    var box=null;
    btn.addEventListener('click',function(){
      if(box){box.parentNode.removeChild(box);box=null;return;}
      box=document.createElement('form');
      box.className='cnew';
      box.method='post';
      box.action=url;
      box.innerHTML='<input type="hidden" name="csrf"><input type="hidden" name="anchor"><input type="hidden" name="quote">'+
        '<textarea name="body" required placeholder="这一段的批注"></textarea>'+
        '<span class="cnewfoot"><button type="submit">提交批注</button><button type="button" class="cx">取消</button></span>';
      box.querySelector('[name=csrf]').value=csrf;
      box.querySelector('[name=anchor]').value=a;
      box.querySelector('[name=quote]').value=(el.textContent||'').slice(0,80);
      box.querySelector('.cx').addEventListener('click',function(){box.parentNode.removeChild(box);box=null;});
      el.parentNode.insertBefore(box,el.nextSibling);
      box.querySelector('textarea').focus();
    });
    el.appendChild(btn);
  });
  // 从页面别处跳回来时把目标线程高亮一下。
  function flash(){
    var t=document.querySelector(location.hash?location.hash.replace(/([^A-Za-z0-9_-])/g,'\\$1'):'');
    if(t){t.classList.add('flash');}
  }
  window.addEventListener('hashchange',flash);flash();
})();
</script>{{end}}</div>
<div class="side">
  <section class="box"><h2>这条闸门</h2>
  <ul>
    <li><span class="n">状态</span><span>{{.StatusLabel}}</span></li>
    <li><span class="n">提交方</span><span>{{with .Author}}{{.}}{{else}}—{{end}}</span></li>
    <li><span class="n">机器</span><span>{{with .Machine}}{{.}}{{else}}—{{end}}</span></li>
    <li><span class="n">提交于</span><span>{{.Created}}</span></li>
    <li><span class="n">时限</span><span>{{.TTL}}</span></li>
    <li><span class="n">版本</span><span>hash {{.Hash}}</span></li>
{{with .SessionID}}    <li><span class="n">会话</span><a href="/s/{{.}}">#{{.}}</a></li>
{{end}}  </ul></section>
</div>
</div>
{{end}}`

var (
	webTmplGates = mustTmpl(gatesListTmpl)
	webTmplGate  = mustTmpl(gateTmpl)
)
