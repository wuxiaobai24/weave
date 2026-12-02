---
name: weave
description: 当需要翻查自己或其它机器上 agent 的历史会话、把结论沉淀成可回跳的 wiki 页面、对某段改动发起评审，或提交计划等人拍板（闸门）时使用。
---

# weave

全部设备与 harness（claude / codex / omp / pi / hermes）的会话在同一个库里，每条命中都能回跳到原始 JSONL 的行号。

## 检索与沉淀

```
weave search "请求超时" --limit 5            # 返回 <id>:<seq> 与文件行号
weave show 44:120 --radius 3                 # 展开命中前后的上下文；weave stats 看总量
weave wiki ls --prefix topics/                # 列页；weave wiki read <path> 读正文
weave wiki write topics/retry-scheme --file page.md --sources 44:120-160,51:88 --agent
weave wiki patch topics/retry-scheme --replace "旧句" --with "新句" --base-hash <hash>
weave wiki links topics/retry-scheme
```

`--sources` 是可回跳的证据：写下依据的 sid:seq，读者点得回原文。不带 `--sources` 的页面只能停在 `draft`；`--agent` 只能改 auto 标记之间。

## 批注

人会在 wiki 页面上给具体段落留批注。改页面前先读 `weave wiki read <path> --with-comments`，看到批注就照着改，改完 reply 一句并 resolve：

```
weave wiki comment reply 12 --body "已补 sources 44:120-160"
weave wiki comment resolve 12
weave wiki comment add topics/retry-scheme --quote "重试上限 3 次" --body "nginx 1.24 够吗？"
```

## 评审

```
weave review open --repo /abs/path --range HEAD~1..HEAD   # 得到 id 与 diff
weave review show 7                            # comment add / submit / reply / done 同族
weave review submit 7 --verdict request_changes --summary "…"
```

## 闸门

要动大范围改动、或结论需要人点头才能往下走时，先开闸门再阻塞等：

```
weave gate open plan.md --title "重试改造" --ttl 30m   # 返回 id
weave gate wait 7 --timeout 10m                        # 0=通过 1=没批准 2=闸门自身失败
```

带 `--json` 时返回决定、附言与逐段批注。人留了批注就照着改；正文要改就**重新 open 一条**，旧那条的决定按 hash 留在历史里，不要试图改回去。命令行上替人做决定用 `weave gate decide <id> --approve|--annotate|--dismiss`，与 Web 上三个按钮等价。

## 通知与产出

```
weave send "索引慢了 3 倍，因为 FTS 全表重写" --page topics/retry-scheme
weave send "要不要回滚到上一个版本？" --action    # 需要人决断时才用 --action
weave msg ls --unread                          # weave msg read 12 标记已读
weave artifact put ./report.html --title "11 月用量报告"
weave artifact sign 7 --ttl 7d                  # 签一条到期作废的链接，发给不需要账号的人
```

artifact 返回的 http://... 链接写进最终答复，不要只贴代码块。单文件上限 20MB；HTML / SVG 在沙箱里打开，拿不到登录态。签名链接只给人看，不给人拍板。

## 确认

结论被验证过之后，用 `weave wiki confirm <path>` 记下「人已核对」这个状态。它比 `published` 更进一步：published 只说有出处，确认才是人看过并认可。引用的会话内容漂了（`weave wiki lint` 的「证据漂移」一类）会拒绝确认——那种情况要先把 sources 修回正确的消息。

## 规则

- 搜到内容要用 `weave show` 展开原文确认，不要凭记忆或摘要复述；写页面必须带 `--sources`。
- `weave send` 用来报告进展和捞出需要人拍板的选择，不用来给人派活。
- 反馈跟着内容走（页面批注、评审批注），开工前不需巡视收件箱；提交计划后等明确的「做」再动手。
- 交付前如果动过带未解决批注的页面，必须把批注逐条 reply + resolve，不能视而不见。
