# weave

把本机（和多机）上多个 agent harness 的历史会话收进一个可检索的库，每条命中都能回跳到原始 JSONL 的行号；
再给你和 agent 一份共享的 wiki 与评审线，让结论、批注和提醒都跟着内容走。

## 30 秒开始

```bash
go build -o weave ./cmd/weave
./weave index          # 扫本机 claude / codex / omp / pi / hermes 的会话，增量入库
./weave serve          # 打开 http://127.0.0.1:18080
```

`weave serve` 没给 `--token` 时会生成一个并打印到 stderr。数据目录优先级：`--data` > `$WEAVE_DATA` > `$HOME/.weave`。

### 多 token 与作者署名

`<data>/users.tsv`（权限 600）一行一条 `<token><TAB><author>`：

```
3f9a1c...c21	hank
8d02b7...4be	pi-worker
```

表里有数据行时它是 hub 唯一的凭据来源：每个请求按 token 解出 author 并记进这次写入，
表外的 token 一律 401（不降级成 human）。比较走 `crypto/subtle`。写入的 author 只取 token 映射，
不接受请求体里的 `author` 字段；wiki 编辑的 git author 与 `updated_by`、批注的 `author`、
收件箱回复的 `sender` 都走这一条。

文件不存在时退回单 token 模式（`WEAVE_TOKEN` → `WEAVE_AUTHOR`，缺省 `human`），
并在同一目录生成只有注释的 `users.tsv` 模板，不覆盖已有的。
`weave send --from` 与 CLI 的 `WEAVE_AUTHOR` 仍是本地自报（CLI 不经过 hub）。

## 多机

hub 收，edge 推，两端都只有一个二进制。

```bash
# hub（有公网入口的那台）
echo "WEAVE_TOKEN=$(openssl rand -hex 16)" > ~/.weave/token
install -d ~/.weave
./weave serve --addr 0.0.0.0:8080

# edge（其余每台）
echo "WEAVE_TOKEN=<hub 的同一个 token>" > ~/.weave/token
./weave edge --hub wss://hub.example.com --token "$(cut -d= -f2 ~/.weave/token)"
```

edge 每 2s 扫一遍本机会话文件，按 `~/.weave/edge-state.json` 里记的 `(inode, size, offset)` 上传增量；
hub 把文件块落到 `~/.weave/raw/<machine>/<harness>/` 并立刻解析入库。

### 装成 systemd 服务

`deploy/weave-hub.service` 与 `deploy/weave-edge.service` 是两份模板：

```bash
install -d ~/.local/bin ~/.weave
cp weave ~/.local/bin/
echo "WEAVE_TOKEN=$(openssl rand -hex 16)" > ~/.weave/token && chmod 600 ~/.weave/token
cp deploy/weave-hub.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now weave-hub.service
systemctl --user status weave-hub.service
```

edge 那份把 `ExecStart` 里的 `--hub` 改成你的 hub 地址，再 `enable --now weave-edge.service`。
两份 unit 都用 `EnvironmentFile=%h/.weave/token` 读 token，所以这个文件必须先存在；
`systemd-analyze verify deploy/weave-hub.service` 在装了二进制之前只报「Command … is not executable」，语法本身是过的。

## 给 agent

```bash
./weave skill install --all          # 装到已存在的 ~/.claude/skills、~/.pi/agent/skills、~/.codex/skills、~/.omp/agent/skills
./weave skill install --all --dry-run   # 只打印会写到哪里
./weave skill install --dir ~/.pi/agent/skills/weave
```

SKILL.md 用 `//go:embed` 打进二进制，装的时候不需要仓库。
目标目录的父目录不存在就跳过并打印 `skipped`，不会凭空创建；内容与已有文件相同则不动，不同则覆盖前报出 `-N +M 行`。

## 命令速查

```
weave index [--force] [--harness h[,...]] [--machine m[,...]]      扫描本机与归档目录的会话文件，增量解析入库
weave stats                                                        各 harness 的会话数、事件数、字符数与时间跨度
weave search "<query>" [--in all|sessions|wiki|artifacts] [--limit 20] [--machine m] [--harness h] [--kind k] [--json]
                                                                   全文检索，默认覆盖会话 / wiki / 产物三段
weave show <id>:<seq> [--radius 3]                                 按 <id>:<seq> 展开一条命中的上下文
weave serve [--addr 127.0.0.1:18080] [--token t] [--no-auth] [--data dir]
                                                                   起 HTTP API 与 Web UI，兼收 edge 上传
weave edge --hub ws://127.0.0.1:18080 --token t [--machine m1] [--home dir] [--verbose]
                                                                   把本机会话增量推给 hub

weave wiki read <path> [--section <h2>] [--json]                   读一个页面，可只取某个二级标题下的小节
weave wiki write <path> --file -|<f> [--base-hash h] [--sources 44:120-160,...] [--force-publish] [--agent]
                                                                   整页写入，带 --sources 与 --base-hash 冲突检测
weave wiki patch <path> --replace "旧" --with "新" [--base-hash h] [--agent]
                                                                   按字面替换局部内容
weave wiki rename <old-path> <new-path> [--no-redirect] [--json]    改名或移动页面，改写全库指向它的双向链接
weave wiki links <path>                                            列出页面的出链、反链与断链
weave wiki ls [--prefix topics/] [--json]                          列出全部页面
weave wiki rebuild                                                 从 wiki 目录重建索引表
weave wiki lint [--fix]                                            列出无来源页 / 断链页 / 孤儿页，--fix 把无来源的 published 降为 draft

weave review open --repo /abs/path --range HEAD~1..HEAD | HEAD..WORKTREE [--json]
                                                                   对某个 diff 范围开一条评审线
weave review show <id> [--json] [--out]                            看一条评审的 diff 与全部批注
weave review ls [--status draft|submitted|addressed] [--json]      按状态列出评审
weave review comment add <id> --path p --line n --side new --disposition blocking --body "…"
                                                                   在 diff 的某一行挂一条批注
weave review submit <id> --verdict request_changes --summary "…"   提交结论：approve|request_changes|comment
weave review reply <id> --comment cid --status resolved --note "已改"
                                                                   回复某条批注并标记 resolved
weave review done <id>                                             收尾一条评审

weave send "<body>" [--action] [--page <path>] [--session <id>] [--no-webhook] [--json] [--data dir]
                                                                   从 agent 侧给人发一条消息，--action 表示需要人拍板
weave msg ls [--kind note|action] [--unread] [--limit 50] [--json] 列出收到的消息
weave msg read <id>                                                把某条消息标记为已读

weave skill install [--all] [--dir <path>] [--dry-run]             把内置的 SKILL.md 装到各 harness 的技能目录
weave artifact put <file> [--title T] [--session <id>|last|none] [--hub-base url] [--json]
                                                                   把一个文件复制进产物库，打印可访问的 URL
weave artifact ls [--session <id>] [--limit 50] [--json]           列出已上传的产物
weave artifact show <id> [--json]                                  看一条产物的字段与磁盘位置
weave artifact rm <id>                                             删掉一条产物与它的文件

weave export --out <path.tar.gz> [--with-artifacts] [--json]        打一个可整包搬走的备份
weave export --list                                                只列会打包什么、多大，不落盘
```

`artifact put` 的 `--session` 有三个取值：显式会话 id / `last` / `none`。
`last`（缺省）先看 `$WEAVE_SESSION_ID`，否则取本机（`hostname`，可被 `WEAVE_MACHINE` 覆盖）
与 `$WEAVE_HARNESS`（缺省 `pi`）下 `coalesce(ended_at, started_at)` 最新的那个会话；
都拿不到就静默存 NULL，不报错。

每个子命令的选项用 `weave <子命令> --help` 查，分组的用 `weave wiki --help`。

### 消息 webhook

`weave send` 写完库后，若环境变量 `WEAVE_WEBHOOK` 非空，会同时向该 URL 异步 POST 一份 JSON：

```json
{"id":12,"kind":"action","from":"pi","body":"…","page":"topics/x.md","session":1134,"at":"2026-11-29T09:00:00Z"}
```

想推到自己的 bot（Slack、飞书、自建网关都行）：

```sh
echo 'WEAVE_WEBHOOK=https://example.com/my-bot-hook' >> ~/.weave/weave.env
```

约束：5s 超时，调用方等它结束才返回，但**失败只写 stderr，不影响 `weave send` 的退出码**；
临时不想推就加 `--no-webhook`。

## 目录结构

```
~/.weave/
  weave.db      SQLite（WAL）：sessions / events / events_fts / pages / wiki_links / reviews / comments / messages
  raw/          edge 上传的原始 JSONL，raw/<machine>/<harness>/<sha1(path)[:12]>-<basename>，字节序列恒等于源文件
  wiki/         一份 git 仓库，页面正文的唯一真相；pages / wiki_links 是它的派生缓存
  token         systemd unit 读的 WEAVE_TOKEN，自己建
  users.tsv     多 token → author 映射，一行 <token><TAB><author>，600；缺省时退回单 token 模式
  edge-state.json  edge 端的 (inode, size, offset) 位点，只在 edge 机器上有
```

评审的 diff 不落成文件，存在库里的 `diffs` 表（`patch` + `files_json`），批注在 `comments` 表。

`weave.db` 里 `sessions.id` 是对外整数，内部键是 `sid=machine:harness:native_id`；
`events` 的 `PRIMARY KEY(sid, seq)`，`line` 是原始 JSONL 行号，`show` 与 wiki 的 sources 都靠它回跳。

## 备份与恢复

`weave export` 打出一个自包含的 tar.gz，包内只有 `weave-backup/` 一个顶层目录：

```
weave-backup/
  meta.json          {"at","version","sessions","events","wiki","artifacts"}
  weave.db           用 SQLite 的 VACUUM INTO 做的一致性快照，WAL 里未合并的页面也在里面
  wiki/              整个 wiki 目录，含 .git，页面历史一起带走
  artifacts/         仅当 --with-artifacts；内容寻址的文件原样拷贝
```

库文件不走 `cp`：WAL 模式下直接拷可能拿到半截状态，`VACUUM INTO` 由 SQLite 保证是一份完整快照。
包内全部是相对路径，文件内容流式拷贝，不整块读进内存；先写 `<out>.tmp` 再 rename，中途失败不会留下半个包。

恢复不提供 `import` 子命令：解包、换目录、重启就是全部步骤。

```bash
tar xzf weave-backup.tar.gz
mv weave-backup ~/.weave-new
WEAVE_DATA=~/.weave-new weave serve --addr 127.0.0.1:18099
```

`weave export --list` 先算一遍清单：每项的文件数与字节数，以及 `meta.json` 会写下的四个计数。

## 边界

- 不做远程执行：weave 只看会话文件，不会在别的机器上跑命令。
- 不派活：`weave send` 是给人看的通知，`--action` 只是标记「需要人拍板」，没有任务分配与状态机。
- 不做 hook：不挂进任何 harness 的事件流，索引靠定时 `weave index`（edge 每 2s 自扫）。
- 源文件只读：索引过程不改任何 harness 的会话文件，重解析是整份覆盖自己库里的行。
- 不引外部资源：Web UI 的 CSS 内联、无 CDN、无外链字体、无 JS 库。

## 数据模型与检索路径

`store.go` 的 `DDL` 定义 `sessions` / `events` / `events_fts` 三张表，
`events_fts` 是 `content='events'` 的外部内容 FTS5 表，`tokenize='trigram'`。

增量规则：`src_path + src_mtime + src_size` 未变就跳过；变了就整体重写该会话的事件与 FTS 行，
`sessions.id` 只更新不重建，对外 id 稳定。

`trigram` tokenizer 要求查询至少 3 个字符（按 rune 计），短于 3 个字符切不出 token。
因此 `weave search` 对 >=3 字符的查询走 `events_fts MATCH`，对 1–2 个字符的查询退化为
`events.text LIKE '%q%'`。中文子串（如 `请求超时`）走 FTS，短查询（如 `超时`）走 LIKE，两条路径都返回结果。

检索还有两段不走 FTS：

- **wiki**：页面只有个位数，`search_all.go` 的 `SearchWiki` 用 `strings.Contains`（大小写不敏感、中文直接子串）
  扫一遍 `Wiki.List()` 与正文，命中时用 t-18 的锚点算法算出命中段落，Web 端直接链到 `#a<anchor>`。不建 FTS 表。
- **产物**：`SearchArtifacts` 对 `artifacts.name` 与 `title` 走 SQL `LIKE`。

`weave search` 默认 `--in all`，分三段输出（段标题 `会话 / wiki / 产物`，每段最多 10 条，空段不打印）；
`--in sessions` 保持原有格式与行为。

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

## wiki 语义

写入：

- `hash = sha256(正文)`；给了 `--base-hash` 且与磁盘不符时返回冲突，stderr 打印 `current_hash` 与 `changed_by`。
- 落盘后 `git add <path> && git commit`，author 是 `weave:human`（CLI）或 `weave:agent`（`--agent`）。
- `[[target]]` / `[[target|alias]]` / `![[target]]` 解析成 `wiki_links` 边，`target` 去前导 `/` 并补 `.md`；
  目标不存在时仍然记边，查询时标 `broken`。代码围栏与行内代码里的方括号不算链接。
- `<!-- weave:sources 44:120-160,51:88 -->` 存进 `pages.sources_json`，每个 `sid:seq` 都对着 `events`
  校验，不存在的标 `broken-source`。`--sources` 会把条目并进正文顶部的同一份声明。

状态由来源决定：正文声明的 sources 至少一条且全部校验通过才是 `published`，否则落 `draft`，stderr 打
`warn: 无 sources，页面标为 draft（未验证）` 与一行修法提示。`--force-publish` 显式跳过这条纪律。
一旦落成 draft，再写同一页仍是 draft，只有 `--force-publish` 或补齐合法 sources 才能抬回 published。
`weave wiki lint` 报告无来源页 / 断链页 / 孤儿页，`lint --fix` 把库里存着的无来源 `published` 降级为 draft。

改名：`weave wiki rename <old> <new>` 用 `git mv` 移动文件，并把全库指向它的 `[[old]]` / `[[old|别名]]` /
`[[old#anchor]]` 三种形态都换成新路径，围栏代码块与行内代码里的方括号是示例文本，原样保留。
默认在旧路径留一个跳转页（`# 已移动到 [[new|标题]]`），旧链接因此不失效；`--no-redirect` 不留。
目标路径已有页面时拒绝覆盖（400），`..` 与绝对路径按非法路径拒绝。页面状态跟着走，draft 移过去还是 draft。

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
| `GET /v1/artifacts` | 产物列表，支持 `session` 与 `limit` |
| `GET /v1/messages` | 消息列表，信封 `{"total":N,"messages":[...]}`；支持 `unread=1`、`kind=note\|action`、`limit` |
| `POST /v1/ingest` | edge 上传文件块，头带 `X-Weave-Machine/Harness/Path/Offset/Size` |
| `WS /v1/edge` | edge 保活：`hello`/`hello_ok` 握手，之后 20s 一次 `ping`/`pong` |

鉴权读 `Authorization: Bearer <token>`，token 依次取 `--token`、`WEAVE_TOKEN`、启动时随机生成
（打印到 stderr）；`--no-auth` 关闭。`since` 接受 `7d` / `24h` / RFC3339。`OPTIONS` 预检返回 204
并放开 CORS，供 Web UI 使用。

## Web UI

非 `/v1/*` 的路径由 `web.go` 用 `html/template` 服务端渲染，样式是 `web_tmpl.go` 里的 `webCSS`
常量内联进 `<style>`，页面不引用任何外部资源（无 CDN、无外链字体、无 JS 库）。

布局：宽屏（≥1080px）左侧是 208px 固定导航栏（brand、5 个导航项、底部版本号），主内容区的
时间线 / 会话 / wiki 列表是两列 grid；窄屏回到顶部 pill 导航与单列。断点只有 CSS media query，
没有 JS 探测宽度。搜索页、会话详情、review 详情是 900px 居中的单列阅读版。

首页统计条的四个数字（今日会话、今日事件、活跃 harness、wiki 页数与 draft 数）由
`web_stats.go` 实时查库，口径是**本地零点**——库里存 UTC，用 SQLite 的
`date(started_at,'localtime')` 或等价的 UTC 边界换算，不能直接对 UTC 串截日期。
时间线卡片标题按会话首句改写：`读 …/tickets/t-09/brief.md…` 显示成「票 t-09」，
`读 …/<名字>/brief.md…` 显示成「任务 <名字>」，其余取前 72 个字符加省略号。

| 页面 | 说明 |
| --- | --- |
| `GET /` | 仪表盘：顶部统计条 + 卡片流时间线，默认近 3 天（本地时区）按天分组，`?days=1` / `3` / `7` / `0`（全部）切窗口，档位上的数字是同一次聚合的条目数 |
| `GET /sessions` | 会话列表，支持 `machine` `harness` `since` `limit` `offset` |
| `GET /s/{id}` | 会话详情：一行元信息 + transcript 消息流，默认最后 80 条，`?before=<seq>&limit=N` 往前翻 |
| `GET /s/{id}/raw` | 会话归档的原始 JSONL（`text/plain`） |
| `GET /search` | 搜索结果页，`q` 必填，服务端把命中词包成 `<mark>` |
| `GET /wiki` | 页面树（按目录分组）+ 最近修改 |
| `GET /wiki/{path}` | 渲染正文（goldmark + GFM），右侧反链、出链与 sources 列表 |
| `GET /wiki/{path}/edit` | 编辑页：原样正文的 textarea + 改名 / 移动入口 |
| `POST /wiki/{path}/rename` | 改名，表单 `new_path`；成功 302 到新页，撞名或非法路径按 400 回编辑页 |
| `GET /reviews` | 评审列表与批注线程 |
| `GET /inbox` | agent 发来的消息，按 note / action 分组 |
| `GET /login` | token 表单，提交后写 `weave_token` cookie |

页面鉴权依次接受 `Authorization: Bearer <token>`、`weave_token` cookie，都无效则 302 到
`/login?next=<原地址>`；带 `?token=<有效 token>` 的访问会写 cookie 后跳回同一地址。
`--no-auth`（token 为空）时页面直接可访问。`/v1/*` 仍只认 Bearer，Web 的 cookie 不能进 API。

会话详情的消息流按 transcript 排版：块与块之间没有边框，只有左侧 2px 竖线
（user 走 `--dim`、assistant 走 `--accent`），上下 8px、左右 0 的间距加 12px 缩进；
时间戳只在分钟变化时出现。相邻的 tool 事件合成一个 `<details>`，summary 是
「▸ N 次工具 · 去重后的工具名 · 共 M 行」，展开后每条一行 `#seq 工具 · K 行 · 首行预览`。
正文按 `longBodyLines` / `longBodyRunes` 的预算先显示前 12 行，其余折进「展开全文」；
代码块（``` 围栏或连续代码行）走等宽加 `--panel2` 背景，超过 20 行默认收起。
分页是服务端的：`?before=<seq>&limit=N` 取 seq 之前的最后 N 条，顶部给「加载更早」的普通链接，
页脚给「最早 / 最新」跳转。会话列表每行两行字（时间 + 票号标题 + harness/条数，摘要 + 模型/时长），
高度 58px。412px 宽下无横向滚动。

wiki 正文里的 `[[target|alias]]` 渲染成 `<a href="/wiki/target">alias</a>`，sources 的 `44:120-160` 链接到
`/s/44?seq=120#e120`：会话页按 `?seq=N` 把分页窗口以 N 居中（默认 80 条，N 一定落在窗内），
该条消息带 `id="e<N>"` 与 `class="hl"` 高亮；N 已不在会话里时给「该消息已不在会话中」的提示而非 500。
反链区块列出所有 `wiki_links.to_path` 等于当前页的 `from_path`。
draft 页面在 `/wiki` 列表的标题后带虚线 `未验证` 徽标，在详情页顶部状态徽标显示 `draft` 并多一行
「此页未标注来源，结论未经对话验证。」；反链区块里指向 draft 页的条目用灰字且不给链接。

### 采集链路的不变量

- hub 归档文件 `raw/<machine>/<harness>/<sha1(path)[:12]>-<basename>` 的字节序列恒等于 edge 端源文件，
  ingest 只在 `offset == 归档当前大小` 时追加；两端记录不一致回 `409 {"need_full":true}`，edge 收到后位点归零。
- 从 0 重传而归档已经是这份完整内容（edge 丢了状态文件）时只重解析、不写字节，因此重传幂等。
- 每次上传成功后 hub 整份重解析该会话并原地覆盖入库，`events` 与 FTS 行不会因重复上传而增殖。
- edge 在任一段上传成功后才推进 `offset`，进程随时被杀只会重传，不会漏传。
- 心跳间隔 20s，超过 40s 没收到 `pong` 只标记离线，不主动断开，由 edge 自己按 1s→60s 退避重连。

验收脚本：`scripts/t03-accept.sh`（采集链路）、`scripts/t05-accept.sh`（Web）、
`scripts/t06-accept.sh`（wiki）、`scripts/t08-accept.sh`（消息）。
