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
./weave serve [--addr 127.0.0.1:18080] [--token t] [--no-auth]
```

库文件默认 `/home/wxb24/.weave/weave.db`（WAL），可用 `WEAVE_DB` 覆盖；机器标识默认取主机名，
可用 `WEAVE_MACHINE` 覆盖。

## 数据模型

`store.go` 的 `DDL` 定义三张表：`sessions` 存会话（对外整数 `id`，内部键 `sid=machine:harness:native_id`），
`events` 存事件（`PRIMARY KEY(sid, seq)`，`line` 是原始 JSONL 行号），`events_fts` 是
`content='events'` 的外部内容 FTS5 表，`tokenize='trigram'`。

增量规则：`src_path + src_mtime + src_size` 未变就跳过；变了就整体重写该会话的事件与 FTS 行，
`sessions.id` 只更新不重建，对外 id 稳定。

## 检索的两条路径

`trigram` tokenizer 要求查询至少 3 个字符（按 rune 计），短于 3 个字符切不出 token。
因此 `weave search` 对 >=3 字符的查询走 `events_fts MATCH`，对 1–2 个字符的查询退化为
`events.text LIKE '%q%'`。中文子串（如 `请求超时`）走 FTS，短查询（如 `超时`）走 LIKE，两条路径都返回结果。

## harness 目录

| harness | 目录 |
| --- | --- |
| claude | `~/.claude/projects/*/*.jsonl` |
| codex | `~/.codex/sessions/*/*/*/*.jsonl` |
| hermes | `~/.hermes/sessions/*.jsonl` |
| omp | `~/.omp/agent/sessions/*/*.jsonl` |
| pi | `~/.pi/agent/sessions/*/*.jsonl` |

另可放跨机归档：`~/.weave/raw/<machine>/<harness>/**.jsonl`。

omp 与 pi 结构相同，共用同一个适配器；两者的 `message` 行按参考实现压平成一条 `kind=message`
事件（`toolResult` 角色经 `roleMap` 归一成 `tool/tool_result`）。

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
| `GET /v1/machines` | 每台机器的会话数、事件数与最后活动时间 |

鉴权读 `Authorization: Bearer <token>`，token 依次取 `--token`、`WEAVE_TOKEN`、启动时随机生成
（打印到 stderr）；`--no-auth` 关闭。`since` 接受 `7d` / `24h` / RFC3339。`OPTIONS` 预检返回 204
并放开 CORS，供后续 Web UI 使用。
