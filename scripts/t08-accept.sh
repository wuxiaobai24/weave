#!/bin/bash
# 复现 t-08 验收：weave send 两类消息 → /inbox 分组 → 回复 → 标记已读。
# 用法：scripts/t08-accept.sh   （需先在仓库根目录 go build -o /tmp/weave-bin-t08 ./cmd/weave）
set -u

BIN=${WEAVE_BIN:-/tmp/weave-bin-t08}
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

export WEAVE_DATA=/tmp/wt8
rm -rf /tmp/wt8
cd /home/wxb24/code/weave

say "1. 造两条消息：默认 note + --action"
echo '$ weave send "hc-tui 速查写完了" --page topics/hc-tui.md --json' | tee -a "$LOG"
$BIN send "hc-tui 速查写完了" --page topics/hc-tui.md --json | tee "$EVD/03-send-note.json" | tee -a "$LOG"
echo '$ weave send "部署等你批准，我停在这了" --action --json' | tee -a "$LOG"
$BIN send "部署等你批准，我停在这了" --action --json | tee "$EVD/04-send-action.json" | tee -a "$LOG"

say "2. msg ls --unread"
run $BIN msg ls --unread
run $BIN msg ls --kind action --json

say "3. 起 serve"
$BIN serve --addr 127.0.0.1:18100 --token T --no-auth --data /tmp/wt8 >"$EVD/05-serve.log" 2>&1 &
SRV=$!
trap 'kill $SRV 2>/dev/null' EXIT
sleep 1

say "4. /inbox 分组"
curl -s $BASE/inbox > "$EVD/06-inbox-before.html"
echo '$ curl -s 127.0.0.1:18100/inbox | grep -c "部署等你批准"' | tee -a "$LOG"
curl -s $BASE/inbox | grep -c "部署等你批准" | tee -a "$LOG"
echo '$ curl -s 127.0.0.1:18100/inbox | grep -c "需要你"' | tee -a "$LOG"
curl -s $BASE/inbox | grep -c "需要你" | tee -a "$LOG"
echo '$ curl -s 127.0.0.1:18100/inbox | grep -c "速查写完了"' | tee -a "$LOG"
curl -s $BASE/inbox | grep -c "速查写完了" | tee -a "$LOG"
echo '$ curl -s 127.0.0.1:18100/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*"' | tee -a "$LOG"
curl -s $BASE/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*" | tee -a "$LOG"

say "5. 回复第 2 条（action）"
echo '$ curl -s -o /dev/null -w "%{http_code}\n" -X POST 127.0.0.1:18100/inbox/2/reply -d "reply=批准了，继续"' | tee -a "$LOG"
curl -s -o /dev/null -w '%{http_code}\n' -X POST $BASE/inbox/2/reply --data-urlencode 'reply=批准了，继续' | tee -a "$LOG"
curl -s $BASE/inbox > "$EVD/07-inbox-after-reply.html"
echo '$ curl -s 127.0.0.1:18100/inbox | grep -c "批准了，继续"' | tee -a "$LOG"
curl -s $BASE/inbox | grep -c "批准了，继续" | tee -a "$LOG"

say "6. 标记第 1 条已读"
echo '$ curl -s -o /dev/null -w "%{http_code}\n" -X POST 127.0.0.1:18100/inbox/1/read' | tee -a "$LOG"
curl -s -o /dev/null -w '%{http_code}\n' -X POST $BASE/inbox/1/read | tee -a "$LOG"
curl -s $BASE/inbox > "$EVD/08-inbox-after-read.html"
echo '$ curl -s 127.0.0.1:18100/inbox | grep -c "速查写完了"' | tee -a "$LOG"
curl -s $BASE/inbox | grep -c "速查写完了" | tee -a "$LOG"
echo '$ curl -s 127.0.0.1:18100/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*\|已读 · [0-9]*"' | tee -a "$LOG"
curl -s $BASE/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*\|已读 · [0-9]*" | tee -a "$LOG"

say "7. 空状态"
rm -rf /tmp/wt8b && WEAVE_DATA=/tmp/wt8b $BIN serve --addr 127.0.0.1:18101 --no-auth --data /tmp/wt8b >"$EVD/09-serve-empty.log" 2>&1 &
SRV2=$!
trap 'kill $SRV $SRV2 2>/dev/null' EXIT
sleep 1
echo '$ curl -s 127.0.0.1:18101/inbox | grep -c "没有等你处理的事"' | tee -a "$LOG"
curl -s 127.0.0.1:18101/inbox | grep -c "没有等你处理的事" | tee -a "$LOG"

say "8. 停掉 serve"
kill $SRV $SRV2 2>/dev/null
wait $SRV 2>/dev/null
echo "done" | tee -a "$LOG"
