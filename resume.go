package weave

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Resume 是「在原 CLI 里接着干」的结论：能续时给一条可直接粘贴到 shell 的命令，
// 不能续时给一句原因。hub 拿不到远端的 shell，跨机的会话只能在它那台机器上手动跑。
type Resume struct {
	Supported bool
	// Command 是一行可直接粘贴的命令，Supported 为假时为空。
	Command string
	// Reason 说明为什么续不上，Supported 为真时为空。
	Reason string
}

// resumeCmds 是各 harness 的续接入口。表里没有的 harness 就是不提供 resume，
// 猜一个命令出来只会把人引到错误的地方。
var resumeCmds = map[string]string{
	"pi":     "pi --session %s",
	"codex":  "codex resume %s",
	"claude": "claude --resume %s",
}

// Resume 算出这条会话的续接命令。判定顺序按「先看根本续不续得上」排：
// harness 有没有入口、有没有原始 id、会话在哪台机器。
func (s Session) Resume() Resume {
	r := Resume{}
	harness := strings.ToLower(strings.TrimSpace(s.Harness))
	if harness == "" {
		r.Reason = "会话没有记录 harness，无法确定用什么命令续上"
		return r
	}
	format, ok := resumeCmds[harness]
	if !ok {
		r.Reason = s.Harness + " 不提供 resume 入口，只能用 weave show 取出上下文喂给新会话"
		return r
	}
	if s.NativeID == "" {
		r.Reason = "会话没有记录原始 id，续不上"
		return r
	}
	if s.Machine == "" {
		r.Reason = "会话没有记录所在机器，不知道在哪台机器上续上"
		return r
	}
	// hub 拿不到远端的 shell，跨机的会话只能在它那台机器上手动跑。
	if s.Machine != MachineID() {
		r.Reason = "会话在另一台机器上，需要在 " + s.Machine + " 上执行"
		return r
	}
	// cwd 可能已经被删，hub 是远端视角，检查存在性没有意义；
	// 但它非空时仍是会话当时的工作目录，续接要先回到那里。
	cmd := fmt.Sprintf(format, shellQuote(s.NativeID))
	if s.Cwd != "" {
		cmd = "cd " + shellQuote(s.Cwd) + " && " + cmd
	}
	r.Supported = true
	r.Command = cmd
	return r
}

// shellQuote 把一个值拼成 POSIX shell 的单引号词：单引号内一律按字面量处理，
// 唯一的例外是单引号自己，得先闭合当前引号、转义一个单引号、再重新打开。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ResumeByID 取一条会话并算出续接命令。SessionByID 的列里没有 native_id，
// 这里单独查一次，不动 API 的会话结构。
func ResumeByID(ctx context.Context, db *sql.DB, id int64) (Resume, error) {
	var s Session
	err := db.QueryRowContext(ctx, `SELECT COALESCE(machine,''), COALESCE(harness,''),
			COALESCE(native_id,''), COALESCE(cwd,'') FROM sessions WHERE id=?`, id).
		Scan(&s.Machine, &s.Harness, &s.NativeID, &s.Cwd)
	if errors.Is(err, sql.ErrNoRows) {
		return Resume{}, fmt.Errorf("会话 %d 不存在", id)
	}
	if err != nil {
		return Resume{}, err
	}
	return s.Resume(), nil
}
