#!/bin/bash
# 复现 t-08 验收：weave send 两类消息 → /inbox 分组 → 回复 → 标记已读。
# 第三段专测「WEAVE_DATA 下 send 与 serve 必须同库」——serve 曾经只认 --data。
# 用法：scripts/t08-accept.sh   （先在仓库根目录 go build -o weave ./cmd/weave）
set -u

BIN=${WEAVE_BIN:-./weave}
EVD=${EVD:-/home/wxb24/tickets/t-08/evidence}
BASE=${BASE:-http://127.0.0.1:18100}
LOG=$EVD/02-accept.txt
: > "$LOG"

say() { echo "### $*" | tee -a "$LOG"; }
run() { echo "\$ $*" | tee -a "$LOG"; "$@" 2>&1 | tee -a "$LOG"; echo "exit=${PIPESTATUS[0]}" | tee -a "$LOG"; }
curlrun() {
  echo "\$ $*" | tee -a "$LOG"
  "$@" 2>&1 | tee -a "$LOG"
  echo | tee -a "$LOG"
}
# cnt 打一行 `$ curl ... | grep -c <pattern>` 与它的真实输出。
cnt() {
  local url=$1 pat=$2
  echo "\$ curl -s $url | grep -c \"$pat\"" | tee -a "$LOG"
  curl -s "$url" | grep -c "$pat" | tee -a "$LOG"
}

cd /home/wxb24/code/weave

# 二进制必须先包含本票功能：旧 ./weave 没有 send 子命令，会静默走 usage，
# 打印出的「库文件:」是 usage 尾行、并非真实写入位置，不校验就会误判。
if ! "$BIN" 2>&1 | grep -q 'weave send'; then
  echo "FATAL: $BIN 不含 weave send，先跑 go build -o weave ./cmd/weave" | tee -a "$LOG"
  exit 1
fi
BIN=$(cd "$(dirname "$BIN")" && pwd)/$(basename "$BIN")

say "1. 造两条消息：默认 note + --action（--data 形式）"
rm -rf /tmp/wt8
echo '$ weave send "hc-tui 速查写完了" --page topics/hc-tui.md --json' | tee -a "$LOG"
$BIN send "hc-tui 速查写完了" --page topics/hc-tui.md --data /tmp/wt8 --json | tee "$EVD/03-send-note.json" | tee -a "$LOG"
echo '$ weave send "部署等你批准，我停在这了" --action --json' | tee -a "$LOG"
$BIN send "部署等你批准，我停在这了" --action --data /tmp/wt8 --json | tee "$EVD/04-send-action.json" | tee -a "$LOG"

say "2. msg ls --unread"
run $BIN msg ls --unread --data /tmp/wt8
run $BIN msg ls --kind action --json --data /tmp/wt8

say "3. 起 serve"
$BIN serve --addr 127.0.0.1:18100 --token T --no-auth --data /tmp/wt8 >"$EVD/05-serve.log" 2>&1 &
SRV=$!
trap 'kill $SRV 2>/dev/null' EXIT
sleep 1
grep "db=" "$EVD/05-serve.log" | tee -a "$LOG"

say "4. /inbox 分组"
curl -s $BASE/inbox > "$EVD/06-inbox-before.html"
cnt $BASE/inbox "部署等你批准"
cnt $BASE/inbox "需要你"
cnt $BASE/inbox "速查写完了"
echo '$ curl -s 127.0.0.1:18100/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*"' | tee -a "$LOG"
curl -s $BASE/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*" | tee -a "$LOG"

say "5. 回复第 2 条（action）"
echo '$ curl -s -o /dev/null -w "%{http_code}\n" -X POST 127.0.0.1:18100/inbox/2/reply -d "reply=批准了，继续"' | tee -a "$LOG"
curl -s -o /dev/null -w '%{http_code}\n' -X POST $BASE/inbox/2/reply --data-urlencode 'reply=批准了，继续' | tee -a "$LOG"
curl -s $BASE/inbox > "$EVD/07-inbox-after-reply.html"
cnt $BASE/inbox "批准了，继续"

say "6. 标记第 1 条已读"
echo '$ curl -s -o /dev/null -w "%{http_code}\n" -X POST 127.0.0.1:18100/inbox/1/read' | tee -a "$LOG"
curl -s -o /dev/null -w '%{http_code}\n' -X POST $BASE/inbox/1/read | tee -a "$LOG"
curl -s $BASE/inbox > "$EVD/08-inbox-after-read.html"
cnt $BASE/inbox "速查写完了"
echo '$ curl -s 127.0.0.1:18100/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*\|已读 · [0-9]*"' | tee -a "$LOG"
curl -s $BASE/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*\|已读 · [0-9]*" | tee -a "$LOG"

say "7. 空状态"
rm -rf /tmp/wt8b
$BIN serve --addr 127.0.0.1:18101 --no-auth --data /tmp/wt8b >"$EVD/09-serve-empty.log" 2>&1 &
SRV2=$!
trap 'kill $SRV $SRV2 2>/dev/null' EXIT
sleep 1
cnt http://127.0.0.1:18101/inbox "没有等你处理的事"

say "8. 只用 WEAVE_DATA（回归：serve 曾只认 --data，导致 send 与 serve 分叉）"
kill $SRV $SRV2 2>/dev/null
wait $SRV $SRV2 2>/dev/null
rm -rf /tmp/wxe
export WEAVE_DATA=/tmp/wxe
echo '$ WEAVE_DATA=/tmp/wxe weave send "环境变量这条也要看到" --action --json' | tee -a "$LOG"
WEAVE_DATA=/tmp/wxe $BIN send "环境变量这条也要看到" --action --json | tee -a "$LOG"
echo '$ WEAVE_DATA=/tmp/wxe weave send "第二条用 env 写" --json' | tee -a "$LOG"
WEAVE_DATA=/tmp/wxe $BIN send "第二条用 env 写" --json | tee -a "$LOG"
# 关掉 --data，只留环境变量；serve 必须报同一个库。
WEAVE_DATA=/tmp/wxe $BIN serve --addr 127.0.0.1:18102 --no-auth >"$EVD/13-serve-envdata.log" 2>&1 &
SRV3=$!
trap 'kill $SRV3 2>/dev/null' EXIT
sleep 1
grep "db=" "$EVD/13-serve-envdata.log" | tee -a "$LOG"
curl -s http://127.0.0.1:18102/inbox > "$EVD/14-inbox-envdata.html"
cnt http://127.0.0.1:18102/inbox "环境变量这条也要看到"
cnt http://127.0.0.1:18102/inbox "第二条用 env 写"
echo '$ curl -s -o /dev/null -w "%{http_code}\n" -X POST 127.0.0.1:18102/inbox/1/reply -d "reply=env 回复也生效"' | tee -a "$LOG"
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18102/inbox/1/reply --data-urlencode 'reply=env 回复也生效' | tee -a "$LOG"
cnt http://127.0.0.1:18102/inbox "env 回复也生效"
echo '$ curl -s -o /dev/null -w "%{http_code}\n" -X POST 127.0.0.1:18102/inbox/2/read' | tee -a "$LOG"
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18102/inbox/2/read | tee -a "$LOG"
cnt http://127.0.0.1:18102/inbox "第二条用 env 写"
echo '$ curl -s 127.0.0.1:18102/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*\|已读 · [0-9]*"' | tee -a "$LOG"
curl -s http://127.0.0.1:18102/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*\|已读 · [0-9]*" | tee -a "$LOG"
unset WEAVE_DATA

say "9. 停掉 serve"
kill $SRV3 2>/dev/null
wait $SRV3 2>/dev/null
echo "done" | tee -a "$LOG"
