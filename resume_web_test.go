package weave

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// seedResumeSession 造一条只带续接相关字段的会话，机器固定为 testbox。
func seedResumeSession(t *testing.T, srv *Server, sid, harness, nativeID, machine, cwd string) int64 {
	t.Helper()
	res, err := srv.DB.Exec(`INSERT INTO sessions(sid, machine, harness, native_id, title, cwd,
		started_at, ended_at, n_msg, src_path) VALUES(?,?,?,?,'续接测试',?,
		'2026-01-01T00:00:00.000000Z','2026-01-01T01:00:00.000000Z',1,'/tmp/x.jsonl')`,
		sid, machine, harness, nativeID, cwd)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.DB.Exec(`INSERT INTO events(sid, seq, ts, role, kind, text, tool, line)
		VALUES(?,0,'2026-01-01T00:00:00.000000Z','user','message','看看这个',"",1)`, id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestWebSessionResumeButton 校验能续的会话在页头给出复制按钮，命令带 cd 与转义。
func TestWebSessionResumeButton(t *testing.T) {
	srv, _, _ := webServer(t)
	id := seedResumeSession(t, srv, "rs-1", "pi", "abc", MachineID(), "/my proj/it's")
	code, _, body := get(t, srv, fmt.Sprintf("/s/%d", id), nil)
	if code != 200 {
		t.Fatalf("GET /s/%d = %d", id, code)
	}
	want := `data-copy="cd &#39;/my proj/it&#39;\&#39;&#39;s&#39; &amp;&amp; pi --session &#39;abc&#39;"`
	if !strings.Contains(body, want) {
		t.Fatalf("页头缺续接按钮 %q\n%s", want, between(body, `class="sacts"`, "</header>"))
	}
	// 复制走事件委托，不出现内联 onclick。
	if !strings.Contains(body, "navigator.clipboard.writeText") ||
		strings.Contains(body, "onclick=") {
		t.Fatal("复制脚本应走 addEventListener，且不出现 onclick 属性")
	}
	if !strings.Contains(body, "已复制") {
		t.Fatal("复制成功后应把按钮文字改成「已复制」")
	}
	// 原始文件入口与续接入口并排。
	if !strings.Contains(between(body, `class="sacts"`, "</div>"), `class="sraw"`) {
		t.Fatal("打开原始文件的入口应在同一动作区里")
	}
}

// TestWebSessionResumeUnsupported 校验跨机与不提供入口的 harness 不给按钮，只给一句原因。
func TestWebSessionResumeUnsupported(t *testing.T) {
	srv, _, _ := webServer(t)
	cases := []struct{ name, harness, machine, why string }{
		{"跨机", "pi", "elsewhere", "会话在另一台机器上，需要在 elsewhere 上执行"},
		{"hermes", "hermes", MachineID(), "hermes 不提供 resume 入口"},
		{"omp", "omp", MachineID(), "omp 不提供 resume 入口"},
	}
	for i, c := range cases {
		id := seedResumeSession(t, srv, "rs-no-"+strconv.Itoa(i), c.harness, "n"+strconv.Itoa(i),
			c.machine, "/proj")
		_, _, body := get(t, srv, fmt.Sprintf("/s/%d", id), nil)
		if strings.Contains(body, "data-copy=") {
			t.Fatalf("%s 不该出现复制按钮", c.name)
		}
		if !strings.Contains(body, `class="rhint"`) || !strings.Contains(body, c.why) {
			t.Fatalf("%s 缺原因 %q：%s", c.name, c.why, between(body, "<header", "</header>"))
		}
	}
}

// TestWebSessionResumeNoScript 校验不可续的页面上不留复制脚本。
func TestWebSessionResumeNoScript(t *testing.T) {
	srv, _, _ := webServer(t)
	id := seedResumeSession(t, srv, "rs-2", "hermes", "h-1", MachineID(), "/proj")
	_, _, body := get(t, srv, fmt.Sprintf("/s/%d", id), nil)
	if strings.Contains(body, "navigator.clipboard") {
		t.Fatal("不可续的页面不该带复制脚本")
	}
}
