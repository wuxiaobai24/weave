package main

import (
	"io"
	"os"
	"testing"
)

// runCmdOutput 跑一个返回 error 的命令，返回它打到 stdout 的文本。
func runCmdOutput(t *testing.T, fn func() error) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	runErr := fn()
	os.Stdout = old
	w.Close()
	b, _ := io.ReadAll(r)
	r.Close()
	if runErr != nil {
		t.Fatalf("命令失败: %v", runErr)
	}
	return string(b)
}
