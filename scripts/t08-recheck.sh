#!/bin/bash
# t-08 复验：完全照 brief/复验清单的命令跑一遍，证明 WEAVE_DATA 单变量下
# send / serve / /inbox / reply / read 是同一个库。
# 用法：cd /home/wxb24/code/weave && go build -o weave ./cmd/weave && scripts/t08-recheck.sh
set -u

EVD=${EVD:-/home/wxb24/tickets/t-08/evidence}
LOG=$EVD/19-recheck-wx9.txt
: > "$LOG"

say() { echo "### $*" | tee -a "$LOG"; }
run() { echo "\$ $*" | tee -a "$LOG"; eval "$@" 2>&1 | tee -a "$LOG"; }

cd /home/wxb24/code/weave || exit 1

# 旧 ./weave 不含 send，会静默走 usage，尾行的「库文件:」并非真实写入位置。
if ! ./weave 2>&1 | grep -q 'weave send'; then
  echo "FATAL: ./weave 不含 send，先跑 go build -o weave ./cmd/weave" | tee -a "$LOG"
  exit 1
fi

say "0. 复验二进制确认"
run './weave 2>&1 | grep -c "weave send"'

say "1. WEAVE_DATA 下 send 两条（第一行「库文件:」必须自证）"
# export 必须在当前 shell 生效；包进 run 的 eval 只会污染子 shell。
export WEAVE_DATA=/tmp/wx9
rm -rf /tmp/wx9
run './weave send "A消息"'
run './weave send "B消息" --action'

say "2. 同一 WEAVE_DATA 起 serve（不给 --data）"
./weave serve --addr 127.0.0.1:18102 --token T --no-auth >"$EVD/20-recheck-serve.log" 2>&1 &
SRV=$!
trap 'kill $SRV 2>/dev/null' EXIT
sleep 1.3
echo '$ grep "db=" 20-recheck-serve.log' | tee -a "$LOG"
grep "db=" "$EVD/20-recheck-serve.log" | tee -a "$LOG"

say "3. /inbox 能 grep 到两条"
run 'curl -s 127.0.0.1:18102/inbox | grep -c A消息'
run 'curl -s 127.0.0.1:18102/inbox | grep -c B消息'
run 'curl -s 127.0.0.1:18102/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*"'

say "4. 回复与已读（必须 302）"
run 'curl -s -o /dev/null -w "%{http_code}\n" -X POST 127.0.0.1:18102/inbox/2/reply -d reply=好'
run 'curl -s -o /dev/null -w "%{http_code}\n" -X POST 127.0.0.1:18102/inbox/1/read'

say "5. 回复落库、已读生效"
run './weave msg ls'
run 'curl -s 127.0.0.1:18102/inbox | grep -c "好"'
run 'curl -s 127.0.0.1:18102/inbox | grep -o "需要你 · [0-9]*\|通知 · [0-9]*\|已读 · [0-9]*"'

say "6. 收尾"
kill $SRV 2>/dev/null
wait $SRV 2>/dev/null
echo "done" | tee -a "$LOG"
