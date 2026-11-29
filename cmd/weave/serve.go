package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/wxb24/weave"
)

// cmdServe 启动只读查询 API。
func cmdServe(args []string) error {
	fs := newFlags("serve")
	addr := fs.String("addr", "127.0.0.1:18080", "监听地址")
	token := fs.String("token", "", "bearer token，缺省读 WEAVE_TOKEN，都没有则启动时随机生成；users.tsv 有映射行时此项被忽略")
	noAuth := fs.Bool("no-auth", false, "关闭鉴权，仅供本地调试")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave；raw/<machine>/<harness>/ 落在它下面")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// 与 send/msg/wiki/review 用同一个归一结果，保证读写是同一个库。
	dir := dataFlag(*data)
	tok := *token
	if tok == "" {
		tok = os.Getenv("WEAVE_TOKEN")
	}
	users, err := weave.LoadUsers(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// 没有用户表：退回单 token 模式；同时给出一份 600 的单模板，方便升级到多 token。
		p, created, terr := weave.EnsureUsersTemplate(dir)
		if terr != nil {
			fmt.Fprintf(os.Stderr, "weave serve: 写出 %s 模板失败: %v\n", p, terr)
		} else if created {
			fmt.Fprintf(os.Stderr, "weave serve: 已生成 %s 模板（只有注释，不影响现有鉴权）\n", p)
		}
	case err != nil:
		return fmt.Errorf("读 %s 失败: %w", weave.UsersFileName, err)
	}
	if *noAuth {
		tok, users = "", nil
	} else if len(users) > 0 {
		// 用户表有数据行时它是唯一的凭据来源，--token / $WEAVE_TOKEN 不再参与鉴权。
		if tok != "" {
			fmt.Fprintln(os.Stderr, "weave serve: users.tsv 有映射行，忽略 --token / $WEAVE_TOKEN")
		}
	} else if tok == "" {
		if tok, err = randomToken(); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "weave serve: 未提供 token，本次生成: %s\n", tok)
	}
	db, err := weave.Open(weave.DbPath(dir))
	if err != nil {
		return err
	}
	defer db.Close()

	srv := &http.Server{
		Addr: *addr,
		Handler: (&weave.Server{DB: db, Token: tok, Users: users,
			Author: os.Getenv("WEAVE_AUTHOR"), Data: dir, Logf: func(f string, a ...any) {
				fmt.Fprintf(os.Stderr, "weave serve: "+f+"\n", a...)
			}}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	fmt.Fprintf(os.Stderr, "weave serve: listening on http://%s  auth=%v users=%d  db=%s  data=%s\n",
		*addr, tok != "" || len(users) > 0, len(users), weave.DbPath(dir), dir)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// randomToken 生成 16 字节随机 token。
func randomToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
