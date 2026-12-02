# weave

> 把散在 N 台机器、N 个 harness 里的 agent 会话收进一个库，让「上次那个坑怎么修的」搜得到、让结论沉淀成能互相批注的 wiki、让 agent 产出的文件点开就能看。

一个 **hub** + N 个**无状态 edge**。所有解析、索引、渲染都在 hub；edge 只负责「发现数据 → 记进度 → 增量上传」。

```
                    ┌──────────────────────────────┐
   mac-mini ──┐     │  hub (weave serve)           │
              ├────▶│    · 会话索引 (SQLite+FTS5)  │────▶ 浏览器 / CLI
   dev-box ───┤     │    · wiki (git + 双链 + 批注) │
              │     │    · artifact 产物           │
   phone ─────┘     │    · review / inbox          │
                    └──────────────────────────────┘
        edge 只出网、不开端口
```

## 它能干什么

- **搜历史**：`weave search "nginx 502"` 跨机器和 harness，命中带 `<id>:<seq>` 和原始文件行号。`weave sessions` 可以按机器、harness 和时间浏览会话。
- **沉淀结论**：wiki 用 Markdown + git，支持 `[[双链]]`、段落批注、来源回跳、图表围栏
- **交付文件**：agent 产出 HTML/图片/PDF 后 `weave artifact put`，人点链接就能看（沙箱隔离）
- **代码评审**：对 git diff 开评审线，行内批注、四种 disposition
- **闸门**：agent 提交计划或文档，`weave gate wait` 阻塞着等人点头；人在 Web 上通过 / 留批注 / 驳回，退出码就是答案
- **消息收件箱**：agent 可发送通知或请求决策，人可以在 Web 中阅读和回复
- **备份与恢复**：导出 SQLite 快照和 Wiki 历史，可选带上产物和 hub 原始日志。支持校验备份与恢复到新目录。
- **agent 自己会用**：装一份 SKILL.md，claude/codex/pi 就会自己搜历史、写 wiki

## 快速开始

### 1. 装

```bash
go install github.com/wuxiaobai24/weave/cmd/weave@latest
# 或者
git clone https://github.com/wuxiaobai24/weave && cd weave && go build -o ~/.local/bin/weave ./cmd/weave
```

需要 Go 1.27+。纯 Go，无 cgo，无外部依赖（SQLite 用 `modernc.org/sqlite`）。

### 2. 起

```bash
weave serve --addr 127.0.0.1:18080
```

首次启动会自动生成 token 并打印出来（同时写到 `~/.weave/token`）。浏览器打开 `http://127.0.0.1:18080`，用这个 token 登录。

单机、只看自己的库时用 `weave local`：随机端口、不鉴权、只监听 loopback、自动开浏览器，Ctrl-C 退出。

```bash
weave local     # 打印 http://127.0.0.1:<port> 并打开浏览器
```

它不能对外提供服务，要共享给他人用 `weave serve`。同一数据目录同时只能有一个长驻服务在跑。

### 3. 灌数据

```bash
weave index          # 扫描本机 harness 会话与数据目录中的 raw 归档
weave stats          # 看收了多少
weave sessions --since 7d --limit 10
weave search "超时"   # 搜一下
```

`weave index` 扫的目录：`pi` / `omp` / `hermes` / `codex` / `claude`（任意 JSONL 格式可加 adapter）。
没有会话文件的机器用下面的命令源，`--harness` 写什么名字它就入哪个 harness（例子里用 `minis`）。

### 4. 常驻

`deploy/` 下有 systemd user unit：

```bash
cp deploy/weave-hub.service ~/.config/systemd/user/
systemctl --user enable --now weave-hub
loginctl enable-linger $USER      # 登出也活
```

## 多机

每台机器跑一个 edge：

```bash
weave edge --hub wss://hub.example.com --token <token> --machine mac-mini
```

edge 只出网、不开端口，不需要在防火墙上放行任何东西。它默认每 2 秒扫一遍本机会话目录，以最多 32 MiB 的块按字节位点增量推送。恢复旧备份后，文件源可以用原来的 `--hub`、`--machine` 和 `--token` 加上 `--once --resync` 重传本机仍保留的会话。

### 没有文件系统的机器

有些环境（Android 沙箱、SaaS 里的 agent）根本读不到会话文件，只有一个查询 CLI。用命令源：

```bash
weave edge --source cmd --machine phone --harness minis --interval 60s \
  --list-cmd  "some-cli list --json" \
  --fetch-cmd "some-cli messages --id {sid} --offset {offset} --limit 100 --json"
```

edge 会按 `{offset}` 续传，状态存在 `~/.weave-edge/cmd-<harness>.json`。
配合 `--once` 可以被 cron/定时器唤起，跑一轮就退出。

## 备份与迁移

```bash
weave export --list --with-artifacts --with-raw
weave export --out backup.tar.gz --with-artifacts --with-raw
weave restore backup.tar.gz --check
weave restore backup.tar.gz --data ./restored-weave
weave serve --data ./restored-weave
```

导出默认包含 SQLite 和 Wiki Git 仓库。`--with-artifacts` 加入产物文件，`--with-raw` 加入 hub 收到的会话原文。若需要数据库、Wiki 和文件在同一个写入时点，请在导出前暂停 hub 和其他写入进程。`--check` 校验压缩包和 SQLite 快照。恢复要求 `--data` 指向尚不存在的目录，并自动更新包内原始会话的路径。`token` 和 `users.tsv` 需要在目标环境重新配置。

## 闸门：让人拍板

agent 做完调研、准备动大改动时，先把计划交上去，然后阻塞着等：

```bash
weave gate open plan.md --title "重试改造" --ttl 30m   # 得到 id
weave gate wait 7 --timeout 10m                        # 阻塞；0=通过 1=没批准 2=闸门自身失败
```

人在 Web 的 `/gates` 上看到这条，可以选**通过**、**留有批注**或**驳回**，顺手写一句附言；段落上也能留批注，agent 在 `wait` 的返回里逐条拿到：

```bash
weave gate decide 7 --approve --note "按这个来"        # 命令行上也等价
weave gate comment 7 --anchor <a> --quote "…" --body "这里要补回滚步骤"
```

`open` 时记下正文的 sha256。agent 改了内容就**再开一条**，不覆盖旧那条——人批的是哪一版由 hash 认定，历史留档。同一数据目录同时只能有一个长驻服务。

## HTTP API

`/v1` 是一套独立的 JSON API，页面与它共用同一份数据层，但互不依赖。别处的脚本、手机 App、独立前端都可以直接用它，不需要抓页面。

```bash
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:18080/v1/wiki
curl -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:18080/v1/wiki/pages/topics/retry.md"
```

| 资源 | 端点 |
|---|---|
| 会话 | `GET /v1/sessions`、`/v1/sessions/{id}`、`/v1/timeline`、`/v1/machines`、`/v1/search` |
| wiki | `GET /v1/wiki`、`/v1/wiki/lint`、`/v1/wiki/pages/{path}`；写用 `POST .../write`、`.../patch`、`.../rename`、`.../publish`、`.../confirm`，删用 `DELETE /v1/wiki/pages/{path}` |
| 批注 | `POST /v1/wiki/comments`、`POST /v1/wiki/comments/resolve` |
| 评审 | `GET /v1/reviews`、`/v1/reviews/{id}`；写用 `POST .../comment`、`.../submit`、`.../reply`、`.../done` |
| 闸门 | `GET /v1/gates`、`/v1/gates/{id}`；写用 `POST /v1/gates`、`.../decide`、`.../comment` |
| 消息 | `GET /v1/messages`；写用 `POST /v1/messages/read`、`/v1/messages/reply` |
| 产物 | `GET /v1/artifacts`、`/v1/artifacts/{id}`、`/v1/artifacts/{id}/content`；`POST` 上传、`DELETE` 删除 |

两点约定：

- **读一页同时给出 `body` 与 `html`。** `html` 是服务端渲染好的正文，含双链改写、图表围栏与批注锚点 `data-a`。独立前端直接展示它即可，不必在 JS 里复刻 goldmark。
- **写入用 Bearer 头。** 请求体的署名一律被忽略，身份只来自 token 映射。这与页面表单的 cookie + CSRF 是两条独立路径。

### 怎么保证新功能不漏掉 API

靠人记纪律总会漏，所以把「一项能力在 API / CLI / Web 三处的落点」写成一张表：`capability.go` 的 `capabilities`。加功能时先在那里写一行，三个测试会盯着它：

| 测试 | 挡住什么 |
|---|---|
| `TestCapabilitiesHaveAPI` | 表里登记了、但路由没实现；或写端点没进 `serve` 的放行名单（非 GET 会先被「只接受 GET」挡掉） |
| `TestCapabilityCLIBackings` | 表里写了 CLI 命令、但 `help.go` 里没有 |
| `TestStoreMethodsHaveCapability` | store 层新增了公开方法，却没开 API 也没写明理由 |

最后一条是兜底：它用反射列出 store 的所有导出方法，逐个要求在能力表里有登记，或在测试的 `allow` 里写明为什么只走内部路径。**加方法时不需要记得改测试——不记得就会失败**。反向的 `TestEverySubcommandHasCapability` 同理，保证 CLI 里的每条命令都能在表里找到归属。

## 让 agent 会用

```bash
weave skill install --all       # 装到 claude / codex / pi 的 skills 目录
```

装完之后 agent 会自己知道：

```markdown
weave search "上次那个 OOM"              # 先查有没有人踩过
weave wiki read topics/retry --with-comments   # 改页面前先看人的批注
weave artifact put ./report.html        # 产出文件交给人，而不是贴代码块
```

## CLI 速查

```bash
# 会话
weave index [--force] [--harness h] [--machine m]
weave stats
weave sessions [--machine m] [--harness h] [--since 7d] [--limit 30] [--offset 0] [--json]
weave search "q" [--in all|sessions|wiki|artifacts] [--limit 20] [--json]
weave show <id>:<seq> [--radius 3]

# wiki
weave wiki ls [--prefix topics/]
weave wiki read <path> [--with-comments]
weave wiki write <path> --file -|<f> [--sources 44:120-160] [--agent]
weave wiki patch <path> --replace "旧" --with "新" --base-hash <h>
weave wiki rename <old> <new>
weave wiki links <path>
weave wiki comment add <path> --quote "段落" --body "…"
weave wiki confirm <path>                       # 人已核对；引用内容漂了会拒绝
weave wiki publish <path> | --all
weave wiki lint [--fix]                         # 无来源 / 漂移 / 断链 / 孤儿
# 上面每条都接受 --hub <url>，直接读写远程 hub 而不是本机库

# 产物
weave artifact put <file> [--title T] [--session <id>|last] [--hub url]
weave artifact ls [--session <id>] [--hub url]
weave artifact sign <id> [--ttl 7d]             # 到期作废的免登录链接
weave artifact show <id> | rm <id>

# 评审
weave review open --repo /abs/path --range HEAD~1..HEAD
weave review show <id>
weave review comment add <id> --path p --line n --side new --disposition blocking --body "…"
weave review submit <id> --verdict request_changes --summary "…"
weave review reply <id> --comment cid --status resolved --note "已改"

# 闸门
weave gate open <file> --title T [--kind plan|doc] [--ttl 30m]
weave gate ls [--status pending|approved|annotated|dismissed|expired]
weave gate wait <id> [--timeout 10m]          # 0=通过 1=没批准 2=自身失败
weave gate decide <id> --approve|--annotate|--dismiss [--note "…"]
weave gate comment <id> --anchor <a> --quote "…" --body "…"

# 消息
weave send "<body>" [--action] [--page <path>]
weave msg ls [--unread] | msg read <id>

# 服务与同步
weave serve --addr 0.0.0.0:18080
weave edge --hub wss://… --token t [--machine m] [--source fs|cmd]
weave ingest <file.json>          # 任意客户端用 HTTP 推一个会话
weave export --out backup.tar.gz [--with-artifacts] [--with-raw]
weave restore backup.tar.gz --check | --data <new-dir>
```

## 配置

| 项 | 位置 | 说明 |
|---|---|---|
| 数据目录 | `--data` > `$WEAVE_DATA` > `~/.weave` | 库、wiki git、artifact 都在这 |
| hub 地址（artifact） | `--hub` > `$WEAVE_URL` > `$WEAVE_BASE_URL` | 给了就上传到 hub，没给就进本机库 |
| 单 token | `$WEAVE_TOKEN` 或 `--token` | 不设会自动生成并写 `~/.weave/token` |
| 多身份 | `~/.weave/users.tsv` | `token<TAB>author`，有数据行时表外 token 一律 401 |
| webhook | `$WEAVE_WEBHOOK` | `weave send` 后异步 POST 消息 JSON |
| 主题 | `/settings` 或 `?theme=nord` | 8 套配色 + `auto` 跟随系统 |

## 设计取舍

- **edge 只读**：hub → edge 的 op 白名单只有 `blob` / `git.diff` / `stat`。不做远程执行——一旦允许，这系统就成了没有审计的 shell。
- **解析只在 hub**：加一种 harness 只改 hub，不用升级 N 台机器。
- **不做 CRDT**：事件层是单写者，wiki 用 `base_hash` + 409 让人看见冲突，比静默合并安全。
- **不做 memory 层**：memory 是喂给模型的历史，wiki 是人和 agent 共同维护的结论，混在一起会模糊。
- **artifact 用内容寻址**：同一份报告在两个会话里各 put 一次，磁盘只有一份。

## 安全

- HTML/SVG 产物与 wiki 里的 raw HTML 一律走 `CSP: sandbox allow-scripts` —— 脚本能跑，但拿不到 cookies、调不到 API。
- 所有写操作过 CSRF（Origin 校验 + 派生 token）。
- wiki 每个写操作一个 git commit，历史可查。

## License

MIT
