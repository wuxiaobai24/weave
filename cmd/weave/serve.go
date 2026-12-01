package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/wuxiaobai24/weave"
)

// newHTTPServer 给 serve 与 local 共用一套超时：ReadHeaderTimeout 挡住只连不发
// 的慢速 header 攻击，IdleTimeout 回收闲着的 keep-alive 连接。
func newHTTPServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// cmdServe 启动只读查询 API。
func cmdServe(args []string) error {
	fs := newFlags("serve")
	addr := fs.String("addr", "127.0.0.1:18080", "监听地址")
	token := fs.String("token", "", "bearer token，缺省读 WEAVE_TOKEN，都没有则用 <data>/token，不存在就生成后写入该文件；users.tsv 有映射行时此项被忽略")
	noAuth := fs.Bool("no-auth", false, "关闭鉴权，仅供本地调试")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave；raw/<machine>/<harness>/ 落在它下面")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// 与 send/msg/wiki/review 用同一个归一结果，保证读写是同一个库。
	dir := dataFlag(*data)
	// 长驻服务占排他锁：同一数据目录上不能再有第二个 weave 在跑。
	// 先拿锁再写 token / users.tsv，免得抢不过时反而给占用者改了凭据。
	db, unlock, err := weave.OpenExclusive(weave.DbPath(dir))
	if err != nil {
		return err
	}
	defer db.Close()
	defer unlock()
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
		var tik string
		var created bool
		if tok, tik, created, err = weave.EnsureToken(dir); err != nil {
			return err
		}
		if created {
			fmt.Fprintf(os.Stderr, "weave serve: 首次启动，已生成 token：%s（已写入 %s）\n", tok, tik)
		} else {
			fmt.Fprintf(os.Stderr, "weave serve: 用 %s 里的 token\n", tik)
		}
	}
	srv := newHTTPServer((&weave.Server{DB: db, Token: tok, Users: users,
		Author: os.Getenv("WEAVE_AUTHOR"), Data: dir, Logf: func(f string, a ...any) {
			fmt.Fprintf(os.Stderr, "weave serve: "+f+"\n", a...)
		}}).Handler())
	srv.Addr = *addr
	fmt.Fprintf(os.Stderr, "weave serve: listening on http://%s  auth=%v users=%d  db=%s  data=%s\n",
		*addr, tok != "" || len(users) > 0, len(users), weave.DbPath(dir), dir)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}
