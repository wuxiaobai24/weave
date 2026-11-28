#!/bin/bash
# 复现 t-03 验收：一个脚本跑完 hub + 两个 edge + 幂等 + 重连，输出直接进 evidence。
# 用法：scripts/t03-accept.sh   （需要先在仓库根目录 go build -o /tmp/weave-bin ./cmd/weave）
set -u

BIN=${WEAVE_BIN:-/tmp/weave-bin}
EVD=${EVD:-/home/wxb24/tickets/t-03/evidence}
ADDR=127.0.0.1:18085
TOKEN=T
DATA=/tmp/wdata
W1=/tmp/wh1
W2=/tmp/wh2
LOG=$EVD/00-run.log
: > "$LOG"

say() { echo "### $*" | tee -a "$LOG"; }
machines() { curl -s -H "Authorization: Bearer $TOKEN" "http://$ADDR/v1/machines"; }
health()   { curl -s "http://$ADDR/v1/health"; }

pkill -f "weave-bin edge --hub ws://$ADDR" 2>/dev/null
pkill -f "weave-bin serve --addr $ADDR" 2>/dev/null
sleep 0.5
rm -rf "$W1" "$W2" "$DATA"
mkdir -p "$W1" "$W2"

say "造两个假 HOME，各 4 个 jsonl（hermes + pi），单文件都小于 40KB"
mkdir -p "$W1/.hermes/sessions" "$W2/.hermes/sessions"
mkdir -p "$W1/.pi/agent/sessions/--p1--" "$W2/.pi/agent/sessions/--p2--"
for i in 1 2; do
  src=$(find "$HOME/.hermes/sessions" -name '*.jsonl' -size -40k 2>/dev/null | sort | sed -n "${i}p")
  cp "$src" "$W1/.hermes/sessions/probe-$i.jsonl"
  cp "$src" "$W2/.hermes/sessions/probe-$i.jsonl"
done
for i in 1 2; do
  src=$(find "$HOME/.pi/agent/sessions" -name '*.jsonl' -size -40k 2>/dev/null | sort | sed -n "${i}p")
  cp "$src" "$W1/.pi/agent/sessions/--p1--/probe-$i.jsonl"
  cp "$src" "$W2/.pi/agent/sessions/--p2--/probe-$i.jsonl"
done
echo "wh1 源文件: $(find "$W1" -name '*.jsonl' | wc -l) 个" | tee -a "$LOG"
echo "wh2 源文件: $(find "$W2" -name '*.jsonl' | wc -l) 个" | tee -a "$LOG"

say "起 hub 与两个 edge"
"$BIN" serve --addr "$ADDR" --token "$TOKEN" --data "$DATA" >>"$LOG" 2>&1 &
HUB_PID=$!
sleep 1
"$BIN" edge --hub "ws://$ADDR" --token "$TOKEN" --machine m1 --home "$W1" >>"$LOG" 2>&1 &
E1=$!
"$BIN" edge --hub "ws://$ADDR" --token "$TOKEN" --machine m2 --home "$W2" >>"$LOG" 2>&1 &
E2=$!
sleep 4

say "STEP-4 两台机器在线且已入库"
{ echo '$ curl -s -H "Authorization: Bearer T" 127.0.0.1:18085/v1/machines | python3 -m json.tool'
  machines | python3 -m json.tool
  echo '$ curl -s 127.0.0.1:18085/v1/health'
  health
} > "$EVD/04-machines.txt" 2>&1
cat "$EVD/04-machines.txt" >>"$LOG"

say "STEP-5 幂等：kill -9 m1 的 edge，重启后事件数不应增加"
kill -9 $E1
sleep 1
{ echo '$ kill -9 <m1 的 edge>   # 重启前'
  echo '$ curl -s 127.0.0.1:18085/v1/health'
  health
  echo '$ curl -s -H "Authorization: Bearer T" 127.0.0.1:18085/v1/machines'
  machines
} > "$EVD/05-idempotent-before.txt" 2>&1

"$BIN" edge --hub "ws://$ADDR" --token "$TOKEN" --machine m1 --home "$W1" >>"$LOG" 2>&1 &
E1=$!
sleep 4
{ echo '$ <重启 m1 的 edge>；等 4s'
  echo '$ curl -s 127.0.0.1:18085/v1/health'
  health
  echo '$ curl -s -H "Authorization: Bearer T" 127.0.0.1:18085/v1/machines'
  machines
} > "$EVD/05-idempotent-after.txt" 2>&1
cat "$EVD/05-idempotent-before.txt" "$EVD/05-idempotent-after.txt" >>"$LOG"

say "STEP-6 hub 停机 10s 后重启，两台 edge 应自动重连并继续上传"
kill -9 $HUB_PID
sleep 1
# 停机期间让会话继续增长：重连后必须补传这几行。
TARGET="$W1/.pi/agent/sessions/--p1--/probe-2.jsonl"
printf '%s\n' '{"type":"message","timestamp":"2026-03-02T00:00:11.000Z","message":{"role":"user","content":[{"type":"text","text":"t03 停机补传探针"}]}}' >>"$TARGET"
{ echo '$ kill -9 <hub>；同时向 wh1 的 probe-2.jsonl 追加一行 "t03 停机补传探针"；等 10s'
  echo '$ curl -s 127.0.0.1:18085/v1/health   # hub 已停'
  curl -s --max-time 2 "http://$ADDR/v1/health" || echo "(curl: 连接失败，hub 确实已停)"
} > "$EVD/06-reconnect-down.txt" 2>&1
sleep 9
cat "$EVD/06-reconnect-down.txt" >>"$LOG"

"$BIN" serve --addr "$ADDR" --token "$TOKEN" --data "$DATA" >>"$LOG" 2>&1 &
HUB_PID=$!
sleep 8
{ echo '$ <重启 hub>；等 8s'
  echo '$ curl -s -H "Authorization: Bearer T" 127.0.0.1:18085/v1/machines'
  machines
  echo '$ curl -s 127.0.0.1:18085/v1/health'
  health
  echo '$ curl -s -H "Authorization: Bearer T" "http://127.0.0.1:18085/v1/search?q=停机补传探针"'
  curl -s -H "Authorization: Bearer $TOKEN" "http://$ADDR/v1/search?q=%E5%81%9C%E6%9C%BA%E8%A1%A5%E4%BC%A0%E6%8E%A2%E9%92%88"
} > "$EVD/06-reconnect-up.txt" 2>&1
cat "$EVD/06-reconnect-up.txt" >>"$LOG"

say "STEP-7 增量：往 wh1 的一个会话尾部追加一行，events 应增长"
printf '%s\n' '{"type":"message","timestamp":"2026-03-01T00:00:09.000Z","message":{"role":"user","content":[{"type":"text","text":"t03 增量探针 appended line"}]}}' >>"$W1/.pi/agent/sessions/--p1--/probe-1.jsonl"
sleep 4
{ echo '$ # 向 wh1 的 probe-1.jsonl 追加一行 "t03 增量探针 appended line"'
  echo '$ curl -s -H "Authorization: Bearer T" 127.0.0.1:18085/v1/machines'
  machines
  echo '$ curl -s -H "Authorization: Bearer T" "http://127.0.0.1:18085/v1/search?q=t03 增量探针"'
  curl -s -H "Authorization: Bearer $TOKEN" "http://$ADDR/v1/search?q=t03%20%E5%A2%9E%E9%87%8F%E6%8E%A2%E9%92%88"
} > "$EVD/07-incremental.txt" 2>&1
cat "$EVD/07-incremental.txt" >>"$LOG"

say "STEP-8 hub 的 raw 归档目录形态与 edge 状态文件"
{ echo '$ find /tmp/wdata -maxdepth 3 | sort | head -12'
  find "$DATA" -maxdepth 3 | sort | head -12
  echo '$ head -c 300 /tmp/wh1/.weave/edge-state.json'
  head -c 300 "$W1/.weave/edge-state.json"; echo
} > "$EVD/08-data-layout.txt" 2>&1
cat "$EVD/08-data-layout.txt" >>"$LOG"

say "收尾：SIGINT 两个 edge，确认优雅退出"
kill -INT $E1 $E2 2>/dev/null
sleep 2
if kill -0 $E1 2>/dev/null || kill -0 $E2 2>/dev/null; then
  echo "edge 未在 SIGINT 后 2s 内退出" | tee -a "$LOG"
else
  echo "两个 edge 都在 SIGINT 后 2s 内退出" | tee -a "$LOG"
fi
kill -9 $HUB_PID 2>/dev/null
say "完成"
