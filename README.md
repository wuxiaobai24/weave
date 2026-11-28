# weave

多机 + 多 harness 的 agent 会话索引。M1 只做索引层：把本机 5 种 harness 的 JSONL 会话旁路入库，
提供全文检索，每条命中都能回跳到原始文件的行号。源文件只读，不修改。

## 用法

```
go build -o weave ./cmd/weave

./weave index [--force] [--harness pi,omp] [--machine m]
./weave stats
./weave search "<query>" [--limit 20] [--machine m] [--harness h] [--kind k] [--json]
./weave show <id>:<seq> [--radius 3]
./weave serve [--addr 127.0.0.1:18080] [--token t] [--no-auth] [--data dir]
./weave edge  --hub ws://127.0.0.1:18080 --token t [--machine m1] [--home dir] [--verbose]

./weave wiki read <path> [--section <h2>] [--json]
./weave wiki write <path> --file -|<f> [--base-hash h] [--sources 44:120-160,...] [--status draft] [--agent] [--force]
./weave wiki patch <path> --replace "旧" --with "新" [--base-hash h] [--agent]
./weave wiki links <path> [--json]
./weave wiki ls [--prefix topics/] [--json]
./weave wiki rebuild
```

`serve` 与 `edge` 组成采集链路：hub 收 `POST /v1/ingest` 的文件块落到 `<data>/raw/<machine>/<harness>/`
并立即解析入库，`WS /v1/edge` 只做注册与心跳；edge 每 2s 扫一遍本机会话文件，按 `<home>/.weave/edge-state.json`
里记的 `(inode, size, offset)` 上传增量。验收脚本见 `scripts/t03-accept.sh`。

库文件默认 `/home/wxb24/.weave/weave.db`（WAL），可用 `WEAVE_DB` 覆盖；机器标识默认取主机名，
可用 `WEAVE_MACHINE` 覆盖。wiki 目录由 `WEAVE_DATA` 或 `--data` 定到 `<data>/wiki`，缺省 `$HOME/.weave/wiki`。

## 数据模型

`store.go` 的 `DDL` 定义索引层三张表：`sessions` 存会话（对外整数 `id`，内部键 `sid=machine:harness:native_id`），
`events` 存事件（`PRIMARY KEY(sid, seq)`，`line` 是原始 JSONL 行号），`events_fts` 是
`content='events'` 的外部内容 FTS5 表，`tokenize='trigram'`。

增量规则：`src_path + src_mtime + src_size` 未变就跳过；变了就整体重写该会话的事件与 FTS 行，
`sessions.id` 只更新不重建，对外 id 稳定。

## 检索的两条路径

`trigram` tokenizer 要求查询至少 3 个字符（按 rune 计），短于 3 个字符切不出 token。
因此 `weave search` 对 >=3 字符的查询走 `events_fts MATCH`，对 1–2 个字符的查询退化为
`events.text LIKE '%q%'`。中文子串（如 `请求超时`）走 FTS，短查询（如 `超时`）走 LIKE，两条路径都返回结果。

## harness 目录

每个 harness 一个根目录，其下递归匹配 `*.jsonl`（harness 的会话层级并不统一，
比如 omp/pi 会有 `sessions/<dir>/<session-id>/*.jsonl` 这种深一层结构）：

| harness | 根目录 |
| --- | --- |
| claude | `~/.claude/projects` |
| codex | `~/.codex/sessions` |
| hermes | `~/.hermes/sessions` |
| omp | `~/.omp/agent/sessions` |
| pi | `~/.pi/agent/sessions` |

另可放跨机归档：`~/.weave/raw/<machine>/<harness>/**.jsonl`。

omp 与 pi 结构相同，共用同一个适配器；两者的 `message` 行按参考实现压平成一条 `kind=message`
事件（`toolResult` 角色经 `roleMap` 归一成 `tool/tool_result`）。

## wiki

`<data>/wiki` 是一份 git 仓库，页面正文的唯一真相；`pages` / `wiki_links` / `pages_fts` 三张表是派生缓存，
`weave wiki rebuild` 能从目录完整重建（`wiki.go` 的 `Wiki.Rebuild`）。

写入语义：

- `hash = sha256(正文)`；给了 `--base-hash` 且与磁盘不符时返回冲突，stderr 打印 `current_hash` 与 `changed_by`。
- 落盘后 `git add <path> && git commit`，author 是 `weave:human`（CLI）或 `weave:agent`（`--agent`）。
- `[[target]]` / `[[target|alias]]` / `![[target]]` 解析成 `wiki_links` 边，`target` 去前导 `/` 并补 `.md`；
  目标不存在时仍然记边，查询时标 `broken`。代码围栏与行内代码里的方括号不算链接。
- `<!-- weave:sources 44:120-160,51:88 -->` 存进 `pages.sources_json`，每个 `sid:seq` 都对着 `events`
  校验，不存在的标 `broken-source`。`--sources` 会把条目并进正文顶部的同一份声明。

分区规则：页面里成对的 `<!-- weave:auto:start -->` / `<!-- weave:auto:end -->` 之间是 agent 可重写的区段。
两侧都有标记时只替换标记之间的内容；没有标记的页面被 `--agent` 覆写会被拒（`human region protected`），
必须显式 `--force`。`--agent` 的 `patch` 目标落在标记之外同样被拒。

## HTTP API

`weave serve` 起一个只读查询服务，全部响应 `application/json; charset=utf-8`，错误统一为
`{"error":{"code":"bad_request|unauthorized|not_found|internal","message":"…"}}`。

| 端点 | 说明 |
| --- | --- |
| `GET /v1/health` | 免鉴权的健康检查，报 `sessions` / `events` 总数 |
| `GET /v1/search` | `q` 必填，支持 `machine` `harness` `since` `limit` `offset`，`total` 是命中总数 |
| `GET /v1/sessions` | 会话列表，按开始时间倒序，支持 `machine` `harness` `since` `limit` `offset` |
| `GET /v1/sessions/{id}` | 单会话与事件分页 |
| `GET /v1/timeline` | 指定日期（服务器本地时区）的会话活动流，`date` 缺省为今天 |
| `GET /v1/machines` | 每台机器的会话数、事件数、最后活动时间与 `online` |
| `POST /v1/ingest` | edge 上传文件块，头带 `X-Weave-Machine/Harness/Path/Offset/Size` |
| `WS /v1/edge` | edge 保活：`hello`/`hello_ok` 握手，之后 20s 一次 `ping`/`pong` |

鉴权读 `Authorization: Bearer <token>`，token 依次取 `--token`、`WEAVE_TOKEN`、启动时随机生成
（打印到 stderr）；`--no-auth` 关闭。`since` 接受 `7d` / `24h` / RFC3339。`OPTIONS` 预检返回 204
并放开 CORS，供 Web UI 使用。

## Web UI

非 `/v1/*` 的路径由 `web.go` 用 `html/template` 服务端渲染，样式是 `web_tmpl.go` 里的 `webCSS`
常量内联进 `<style>`，页面不引用任何外部资源（无 CDN、无外链字体、无 JS 库）。

| 页面 | 说明 |
| --- | --- |
| `GET /` | 聚合时间线，默认当天（服务器本地时区）按小时分组，`?date=YYYY-MM-DD` 或 `?date=all` 切换 |
| `GET /sessions` | 会话列表，支持 `machine` `harness` `since` `limit` `offset` |
| `GET /s/{id}` | 会话详情：元信息 + 摘要 + 消息流，支持 `limit` `offset` |
| `GET /search` | 搜索结果页，`q` 必填，服务端把命中词包成 `<mark>` |
| `GET /wiki` | 页面树（按目录分组）+ 最近修改 |
| `GET /wiki/{path}` | 渲染正文（goldmark + GFM），右侧反链、出链与 sources 列表 |
| `GET /login` | token 表单，提交后写 `weave_token` cookie |

页面鉴权依次接受 `Authorization: Bearer <token>`、`weave_token` cookie，都无效则 302 到
`/login?next=<原地址>`；带 `?token=<有效 token>` 的访问会写 cookie 后跳回同一地址。
`--no-auth`（token 为空）时页面直接可访问。`/v1/*` 仍只认 Bearer，Web 的 cookie 不能进 API。

tool 类消息（`tool_call` / `tool_result`）默认收进 `<details>`，summary 是「✓ 输出 · 首行 · N 行」
这类一行摘要；正文超过 40 行同样折叠剩余行；`reasoning` 用灰色斜体。412px 宽下无横向滚动。

wiki 正文里的 `[[target|alias]]` 渲染成 `<a href="/wiki/target">alias</a>`，sources 的 `44:120` 链接到
`/s/44#m120`；反链区块列出所有 `wiki_links.to_path` 等于当前页的 `from_path`。

### 采集链路的不变量

- hub 归档文件 `raw/<machine>/<harness>/<sha1(path)[:12]>-<basename>` 的字节序列恒等于 edge 端源文件，
  ingest 只在 `offset == 归档当前大小` 时追加；两端记录不一致回 `409 {"need_full":true}`，edge 收到后位点归零。
- 从 0 重传而归档已经是这份完整内容（edge 丢了状态文件）时只重解析、不写字节，因此重传幂等。
- 每次上传成功后 hub 整份重解析该会话并原地覆盖入库，`events` 与 FTS 行不会因重复上传而增殖。
- edge 在任一段上传成功后才推进 `offset`，进程随时被杀只会重传，不会漏传。
- 心跳间隔 20s，超过 40s 没收到 `pong` 只标记离线，不主动断开，由 edge 自己按 1s→60s 退避重连。
