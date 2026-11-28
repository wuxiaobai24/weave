package weave

import (
	"html/template"
)

// webCSS 是全部页面的样式，内联进 <style>，不引用任何外部资源。
const webCSS = `
:root{
  --bg:#0b0d11; --panel:#141920; --line:#232a35; --ink:#e6e9ef;
  --dim:#8b93a1; --accent:#5eead4; --user:#7dd3fc; --tool:#c4b5fd;
}
*{box-sizing:border-box}
html,body{margin:0;padding:0;background:var(--bg);color:var(--ink)}
body{
  font:14px/1.6 ui-monospace,SFMono-Regular,Menlo,Consolas,"Noto Sans Mono CJK SC",monospace;
  min-height:100vh;display:flex;flex-direction:column;
}
a{color:var(--accent);text-decoration:none}
a:hover{text-decoration:underline}
.top{
  display:flex;gap:12px;align-items:center;flex-wrap:wrap;
  padding:10px 16px;background:var(--panel);border-bottom:1px solid var(--line);
  position:sticky;top:0;z-index:5;
}
.brand{font-weight:700;letter-spacing:.08em;color:var(--accent)}
.top form.search{display:flex;gap:6px;flex:1 1 240px;min-width:0}
.top input[type=search]{
  flex:1 1 auto;min-width:0;padding:6px 10px;border-radius:6px;
  border:1px solid var(--line);background:#0d1117;color:var(--ink);font:inherit;
}
.top button{
  padding:6px 12px;border-radius:6px;border:1px solid var(--line);
  background:#1b2330;color:var(--ink);font:inherit;cursor:pointer;
}
.top button:hover{border-color:var(--accent);color:var(--accent)}
.top nav{display:flex;gap:12px}
.layout{
  display:grid;grid-template-columns:minmax(0,1fr) 210px;gap:20px;
  width:100%;max-width:1180px;margin:0 auto;padding:16px;align-items:start;
}
main{min-width:0}
aside{min-width:0;background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:10px 12px}
aside h2{font-size:12px;text-transform:uppercase;letter-spacing:.1em;color:var(--dim);margin:0 0 8px}
aside ul{list-style:none;margin:0;padding:0}
aside li{display:flex;justify-content:space-between;gap:8px;padding:3px 0;font-size:13px;overflow-wrap:anywhere}
aside .n{color:var(--dim)}
footer{
  padding:14px 16px;margin-top:auto;color:var(--dim);font-size:12px;
  border-top:1px solid var(--line);text-align:center;
}
h1{font-size:18px;margin:0 0 10px;overflow-wrap:anywhere}
h2{font-size:14px;margin:18px 0 8px;color:var(--dim);letter-spacing:.06em}
.switch{display:flex;gap:8px;margin-bottom:14px;flex-wrap:wrap}
.switch a{
  padding:4px 12px;border:1px solid var(--line);border-radius:999px;
  color:var(--dim);background:var(--panel);font-size:13px;
}
.switch a.on{color:#04211d;background:var(--accent);border-color:var(--accent)}
.grp{margin:0 0 18px}
.grp h3{
  font-size:12px;color:var(--accent);letter-spacing:.12em;margin:0 0 6px;
  padding-bottom:4px;border-bottom:1px solid var(--line);
}
.row{
  display:grid;grid-template-columns:max-content minmax(0,1fr) max-content;gap:10px;
  padding:6px 8px;border-radius:6px;align-items:baseline;
  border-bottom:1px solid rgba(35,42,53,.6);
}
.row:hover{background:var(--panel)}
.row .t{color:var(--dim);font-size:12px;white-space:nowrap}
.row .title{overflow-wrap:anywhere;min-width:0}
.row .title .sub{color:var(--dim);font-size:12px}
.row .right{text-align:right;color:var(--dim);font-size:12px;white-space:nowrap}
.tag{
  display:inline-block;padding:0 6px;border-radius:4px;font-size:11px;
  border:1px solid var(--line);color:var(--dim);margin-right:6px;
}
.tag.p{color:var(--accent);border-color:#245a52}
.box{background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:12px 14px;margin-bottom:16px;min-width:0}
.kv{display:grid;grid-template-columns:repeat(auto-fit,minmax(210px,1fr));gap:6px 16px;margin:0}
.kv div{min-width:0}
.kv dt{color:var(--dim);font-size:11px;text-transform:uppercase;letter-spacing:.08em}
.kv dd{margin:0;overflow-wrap:anywhere}
.msgs{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:10px}
.msg{border:1px solid var(--line);border-left:3px solid var(--line);border-radius:8px;background:var(--panel);padding:8px 12px;min-width:0}
.msg.r-user{border-left-color:var(--user)}
.msg.r-assistant{border-left-color:var(--accent)}
.msg.r-tool{border-left-color:var(--tool)}
.msg.r-system{border-left-color:var(--dim)}
.mhead{display:flex;gap:10px;flex-wrap:wrap;align-items:baseline;font-size:12px;color:var(--dim);margin-bottom:6px}
.mhead .role{color:var(--ink);font-weight:600}
.mhead .kind{color:var(--accent)}
.mhead .seq{margin-left:auto}
pre{
  margin:0;white-space:pre-wrap;overflow-wrap:anywhere;word-break:break-word;
  font:inherit;max-width:100%;
}
.r-reasoning pre{color:var(--dim);font-style:italic}
details.tool,details.more{min-width:0}
details.tool>summary{
  cursor:pointer;color:var(--tool);font-size:12.5px;overflow-wrap:anywhere;
  list-style:none;
}
details.tool>summary::marker{content:""}
details.tool>summary::-webkit-details-marker{display:none}
details.tool[open]>summary{margin-bottom:6px;color:var(--accent)}
details.more>summary{cursor:pointer;color:var(--accent);font-size:12.5px;padding:4px 0}
details.more[open]>summary{margin-bottom:4px}
.hit{border:1px solid var(--line);border-left:3px solid var(--accent);border-radius:8px;background:var(--panel);padding:8px 12px;margin-bottom:10px;min-width:0}
.hit .hhead{display:flex;gap:10px;flex-wrap:wrap;font-size:12px;color:var(--dim);margin-bottom:4px}
.hit .ref{color:var(--accent)}
.hit .snip{overflow-wrap:anywhere;word-break:break-word}
mark{background:#facc15;color:#1a1300;border-radius:3px;padding:0 2px}
.filters{display:flex;gap:10px;flex-wrap:wrap;align-items:flex-end;margin-bottom:14px}
.filters label{display:flex;flex-direction:column;gap:4px;font-size:11px;color:var(--dim);text-transform:uppercase;letter-spacing:.08em;min-width:0}
.filters input,.filters select{
  padding:5px 8px;border-radius:6px;border:1px solid var(--line);
  background:#0d1117;color:var(--ink);font:inherit;max-width:100%;
}
.pager{display:flex;gap:12px;justify-content:space-between;margin:16px 0}
.pager .muted{color:var(--dim)}
.md{overflow-wrap:anywhere}
.md h1,.md h2,.md h3{color:var(--ink);letter-spacing:normal;margin:18px 0 8px}
.md h1{font-size:18px}
.md h2{font-size:15px}
.md h3{font-size:14px}
.md p,.md li{margin:8px 0}
.md ul,.md ol{margin:8px 0;padding-left:22px}
.md code{background:#0d1117;border:1px solid var(--line);border-radius:4px;padding:0 4px;font:inherit}
.md pre{background:#0d1117;border:1px solid var(--line);border-radius:6px;padding:10px;overflow-x:auto;margin:10px 0}
.md pre code{border:0;padding:0}
.md blockquote{margin:10px 0;padding:2px 12px;border-left:3px solid var(--line);color:var(--dim)}
.md table{border-collapse:collapse;margin:10px 0;display:block;overflow-x:auto}
.md th,.md td{border:1px solid var(--line);padding:4px 8px}
.md a.wikilink{color:var(--accent)}
.md a.broken{color:#fca5a5;border-bottom:1px dashed #fca5a5}
.wiki{display:grid;grid-template-columns:minmax(0,1fr) 260px;gap:18px;align-items:start}
.wiki .side{display:flex;flex-direction:column;gap:14px;min-width:0}
.wiki .side .box{margin:0}
.wiki .side ul{list-style:none;margin:0;padding:0}
.wiki .side li{padding:3px 0;font-size:13px;overflow-wrap:anywhere}
.wrap{display:grid;grid-template-columns:minmax(0,1fr) 260px;gap:18px;align-items:start}
.empty{color:var(--dim);padding:20px 12px;border:1px dashed var(--line);border-radius:8px}
.login{max-width:360px;margin:60px auto;background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:20px}
.login input{width:100%;padding:8px 10px;border-radius:6px;border:1px solid var(--line);background:#0d1117;color:var(--ink);font:inherit;margin:8px 0}
.login button{width:100%;padding:8px;border-radius:6px;border:1px solid var(--accent);background:var(--accent);color:#04211d;font:inherit;font-weight:600;cursor:pointer}
.err{color:#fca5a5;margin:8px 0 0;font-size:13px}
@media (max-width:760px){
  .layout{grid-template-columns:minmax(0,1fr);padding:12px}
  .wrap,.wiki{grid-template-columns:minmax(0,1fr)}
  aside{display:none}
  .wiki .side{display:none}
  .row{grid-template-columns:max-content minmax(0,1fr);gap:4px 8px}
  .row .right{grid-column:2;text-align:left}
  .top{padding:8px 12px;gap:8px}
  .top nav{gap:8px;font-size:13px}
  h1{font-size:16px}
}
`

// shellTmpl 是所有页面共用的外框：顶栏搜索框、两列布局、页脚。
const shellTmpl = `<!DOCTYPE html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · weave</title>
<style>` + webCSS + `</style>
</head>
<body>
<header class="top">
  <a class="brand" href="/">weave</a>
  <form class="search" method="get" action="/search">
    <input type="search" name="q" placeholder="搜索全部会话" value="{{.Query}}" aria-label="搜索">
    <button type="submit">搜索</button>
  </form>
  <nav><a href="/">时间线</a><a href="/sessions">会话</a><a href="/wiki">wiki</a></nav>
</header>
<div class="layout">
  <main>
{{template "body" .}}
  </main>
  <aside>
    <h2>机器</h2>
    <ul>
{{range .Side}}      <li><a href="/sessions?machine={{.Machine}}">{{.Machine}}</a><span class="n">{{.Sessions}}</span></li>
{{else}}      <li class="n">无数据</li>
{{end}}    </ul>
  </aside>
</div>
<footer>{{.Totals}}</footer>
</body>
</html>
`

// timelineTmpl 是聚合时间线的正文。
const timelineTmpl = `{{define "body"}}
<h1>{{.Label}}</h1>
<div class="switch">
{{range .Switch}}  <a{{if .Active}} class="on"{{end}} href="{{.Href}}">{{.Label}}</a>
{{end}}</div>
{{range .Groups}}<section class="grp">
  <h3>{{.Label}}</h3>
{{range .Items}}  <div class="sess row">
    <div class="t">{{.T}}</div>
    <div class="title"><a href="/s/{{.ID}}">{{.Title}}</a>
      <div class="sub"><span class="tag">{{.Machine}}</span><span class="tag p">{{.Harness}}</span></div></div>
    <div class="right">{{.NMsg}} 条</div>
  </div>
{{end}}</section>
{{else}}<p class="empty">这一天没有活动。</p>
{{end}}
{{if .Truncated}}<p class="empty">条目已达单次渲染上限，只显示最近的部分；用 <a href="/sessions">会话列表</a> 翻页看全部。</p>
{{end}}
{{end}}`

// sessionsTmpl 是会话列表的正文。
const sessionsTmpl = `{{define "body"}}
<h1>会话 <span class="n">共 {{.Total}} 个</span></h1>
<form class="filters" method="get" action="/sessions">
  <label>machine<input name="machine" value="{{.Machine}}" size="10"></label>
  <label>harness<select name="harness">
    <option value="">全部</option>
{{range .Harnesses}}    <option value="{{.}}"{{if eq . $.Harness}} selected{{end}}>{{.}}</option>
{{end}}  </select></label>
  <label>since<input name="since" value="{{.Since}}" size="8" placeholder="7d / 24h"></label>
  <button type="submit">过滤</button>
</form>
{{range .Rows}}<div class="sess row">
  <div class="t">{{.TS}}</div>
  <div class="title"><a href="/s/{{.ID}}">{{.Title}}</a>
    <div class="sub"><span class="tag">{{.Machine}}</span><span class="tag p">{{.Harness}}</span>{{with .Model}}<span class="tag">{{.}}</span>{{end}}</div></div>
  <div class="right">{{.NMsg}} 条</div>
</div>
{{else}}<p class="empty">没有符合条件的会话。</p>
{{end}}
<div class="pager">
{{if .Prev}}  <a href="{{.Prev}}">← 上一页</a>{{else}}  <span class="muted">← 上一页</span>{{end}}
  <span class="muted">offset {{.Offset}}</span>
{{if .Next}}  <a href="{{.Next}}">下一页 →</a>{{else}}  <span class="muted">下一页 →</span>{{end}}
</div>
{{end}}`

// sessionTmpl 是会话详情的正文。
const sessionTmpl = `{{define "body"}}
<h1>{{.S.Title}}</h1>
<section class="box">
  <dl class="kv">
    <div><dt>machine</dt><dd>{{.S.Machine}}</dd></div>
    <div><dt>harness</dt><dd>{{.S.Harness}}</dd></div>
    <div><dt>model</dt><dd>{{with .S.Model}}{{.}}{{else}}—{{end}}</dd></div>
    <div><dt>消息数</dt><dd>{{.Total}}</dd></div>
    <div><dt>开始</dt><dd>{{.StartedAt}}</dd></div>
    <div><dt>结束</dt><dd>{{.EndedAt}}</dd></div>
    <div><dt>cwd</dt><dd>{{with .S.Cwd}}{{.}}{{else}}—{{end}}</dd></div>
    <div><dt>id</dt><dd>{{.S.ID}}</dd></div>
  </dl>
</section>
{{with .Summary}}<section class="box"><h2 style="margin-top:0">摘要</h2><p class="snip">{{.}}</p></section>{{end}}
<ol class="msgs">
{{range .Msgs}}  <li class="msg msg-{{.Seq}} r-{{.Class}}" id="m{{.Seq}}">
    <div class="mhead"><span class="role">{{.Role}}</span><span class="kind">{{.Kind}}</span><span>{{.T}}</span><span class="seq">#{{.Seq}}</span></div>
{{if .Tool}}    <details class="tool"><summary>{{.Summary}}</summary>
      <pre>{{.Head}}</pre>
{{if .Fold}}      <details class="more"><summary>展开剩余 {{.Rest}} 行</summary><pre>{{.Tail}}</pre></details>
{{end}}    </details>
{{else if .Fold}}    <pre>{{.Head}}</pre>
    <details class="more"><summary>展开剩余 {{.Rest}} 行</summary><pre>{{.Tail}}</pre></details>
{{else}}    <pre>{{.Head}}</pre>
{{end}}  </li>
{{else}}  <li class="empty">这个会话没有消息。</li>
{{end}}</ol>
<div class="pager">
{{if .Prev}}  <a href="{{.Prev}}">← 上一页</a>{{else}}  <span class="muted">← 上一页</span>{{end}}
  <span class="muted">offset {{.Offset}}</span>
{{if .Next}}  <a href="{{.Next}}">下一页 →</a>{{else}}  <span class="muted">下一页 →</span>{{end}}
</div>
{{end}}`

// searchTmpl 是搜索结果的正文。
const searchTmpl = `{{define "body"}}
<h1>搜索{{with .Query}} <span class="n">「{{.}}」</span>{{end}}</h1>
<form class="filters" method="get" action="/search">
  <label>关键词<input name="q" value="{{.Query}}" size="16"></label>
  <label>machine<input name="machine" value="{{.Machine}}" size="10"></label>
  <label>harness<input name="harness" value="{{.Harness}}" size="8"></label>
  <button type="submit">搜索</button>
</form>
{{if .Searched}}{{if .Total}}<p class="muted">共 {{.Total}} 条命中</p>{{end}}{{end}}
{{range .Hits}}<article class="sess hit">
  <div class="hhead"><a class="ref" href="/s/{{.ID}}">{{.Ref}}</a><span>{{.TS}}</span><span class="tag">{{.Machine}}</span><span class="tag p">{{.Harness}}</span></div>
  <div class="snip">{{.Snippet}}</div>
  <div class="hhead"><span>源 {{.SrcPath}}:{{.Line}}</span></div>
</article>
{{else}}{{if .Searched}}<p class="empty">没有命中。</p>{{else}}<p class="empty">输入关键词开始搜索。</p>{{end}}
{{end}}
<div class="pager">
{{if .Prev}}  <a href="{{.Prev}}">← 上一页</a>{{else}}  <span class="muted">← 上一页</span>{{end}}
  <span class="muted">offset {{.Offset}}</span>
{{if .Next}}  <a href="{{.Next}}">下一页 →</a>{{else}}  <span class="muted">下一页 →</span>{{end}}
</div>
{{end}}`

// wikiIndexTmpl 是 /wiki 的正文：按目录分组的页面树 + 最近修改。
const wikiIndexTmpl = `{{define "body"}}
<div class="wrap">
<div>
<h1>wiki <span class="n">共 {{.Total}} 页</span></h1>
{{range .Groups}}<section class="grp">
  <h3>{{.Dir}}</h3>
{{range .Pages}}  <div class="sess row">
    <div class="t">{{.Updated}}</div>
    <div class="title"><a href="/wiki/{{.Path}}">{{.Title}}</a>
      <div class="sub">{{.Path}}</div></div>
    <div class="right">{{.Status}}</div>
  </div>
{{end}}</section>
{{else}}<p class="empty">wiki 还是空的。用 <code>weave wiki write</code> 写第一页。</p>
{{end}}
</div>
<div class="side">
  <section class="box"><h2>最近修改</h2>
  <ul>
{{range .Recent}}    <li><a href="/wiki/{{.Path}}">{{.Title}}</a><div class="n">{{.Updated}}</div></li>
{{else}}    <li class="n">暂无</li>
{{end}}  </ul></section>
</div>
</div>
{{end}}`

// wikiPageTmpl 是 /wiki/{path} 的正文：渲染后的 markdown + 反链 + sources。
const wikiPageTmpl = `{{define "body"}}
<div class="wiki">
<div>
<h1>{{.Title}}</h1>
<p class="muted"><span class="tag p">{{.Status}}</span>{{.Path}}{{if .UpdatedBy}} · 最后一次由 {{.UpdatedBy}} 修改于 {{.Updated}}{{end}}</p>
<article class="box md">{{.Body}}</article>
</div>
<div class="side">
  <section class="box"><h2>反链 backlinks</h2>
  <ul>
{{range .Backlinks}}    <li><a href="/wiki/{{.Path}}">{{.Path}}</a>{{if .Anchor}}<div class="n">«{{.Anchor}}»</div>{{end}}</li>
{{else}}    <li class="n">还没有页面引用它。</li>
{{end}}  </ul></section>
  <section class="box"><h2>出链</h2>
  <ul>
{{range .Links}}    <li>{{if .Broken}}<a class="broken" href="/wiki/{{.Path}}">{{.Path}}</a> <span class="n">broken</span>{{else}}<a href="/wiki/{{.Path}}">{{.Path}}</a>{{end}}</li>
{{else}}    <li class="n">没有出链。</li>
{{end}}  </ul></section>
  <section class="box"><h2>sources</h2>
  <ul>
{{range .Sources}}    <li><a href="/s/{{.SID}}">{{.Ref}}</a>{{if .Broken}} <span class="n">broken-source</span>{{end}}</li>
{{else}}    <li class="n">没有标注来源。</li>
{{end}}  </ul></section>
  <section class="box"><h2>版本</h2>
  <ul><li class="n">hash {{.Hash}}</li></ul></section>
</div>
</div>
{{end}}`

// loginTmpl 是登录页面，整页独立，不带侧栏数据。
const loginTmpl = `<!DOCTYPE html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>登录 · weave</title>
<style>` + webCSS + `</style>
</head>
<body>
<form class="login" method="post" action="/login">
  <h1>weave</h1>
  <p class="muted">输入 serve 的 token。</p>
  <input type="password" name="token" placeholder="token" autofocus aria-label="token">
  <input type="hidden" name="next" value="{{.Next}}">
  <button type="submit">进入</button>
{{with .Error}}  <p class="err">{{.}}</p>
{{end}}</form>
<footer>{{.Totals}}</footer>
</body>
</html>
`

// errTmpl 是 404/500 页面的正文。
const errTmpl = `{{define "body"}}
<h1>{{.Title}}</h1>
<p class="empty">{{.Message}}</p>
<p><a href="/">回到时间线</a></p>
{{end}}`

// 每个页面独立构造一个模板实例：外框 + 该页的 body。
func mustTmpl(body string) *template.Template {
	return template.Must(template.New("shell").Parse(shellTmpl + body))
}

var (
	webTmplTimeline  = mustTmpl(timelineTmpl)
	webTmplSessions  = mustTmpl(sessionsTmpl)
	webTmplSession   = mustTmpl(sessionTmpl)
	webTmplSearch    = mustTmpl(searchTmpl)
	webTmplError     = mustTmpl(errTmpl)
	webTmplWikiIndex = mustTmpl(wikiIndexTmpl)
	webTmplWikiPage  = mustTmpl(wikiPageTmpl)
	webTmplLogin     = template.Must(template.New("login").Parse(loginTmpl))
)
