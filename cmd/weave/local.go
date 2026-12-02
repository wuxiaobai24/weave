package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/wuxiaobai24/weave"
)

// localShutdownTimeout 是收到中断信号后等待在途请求收尾的时间。
const localShutdownTimeout = 5 * time.Second

// openBrowser 打开一个 URL。测试里替换掉它，避免真的弹浏览器。
var openBrowser = defaultOpenBrowser

// defaultOpenBrowser 按平台调系统自带的打开方式。打开器可能迟迟不返回
// （有的 xdg-open 会一直等到浏览器退出），所以丢到后台，不等它。
func defaultOpenBrowser(u string) error {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name, args = "open", []string{u}
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", u}
	default:
		name, args = "xdg-open", []string{u}
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// checkLoopbackAddr 校验监听地址只指向本机。`weave local` 全程不鉴权，
// 绑到非 loopback 等于把会话库、wiki 与产物交给整个网段，所以这条不放宽。
func checkLoopbackAddr(addr string) error {
	const hint = "weave local 只用于本机，要对外提供服务请用 weave serve"
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s：地址 %q 要写成 host:port（%v）", hint, addr, err)
	}
	host = strings.TrimSpace(host)
	// 空 host 等于绑到所有网卡，先拦下来。
	if host == "" {
		return fmt.Errorf("%s：%q 的空 host 表示所有网卡", hint, addr)
	}
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsLoopback() {
			return fmt.Errorf("%s：%s 不是 loopback 地址", hint, host)
		}
		return nil
	}
	// 主机名逐个解析，任何一个落到公网网卡都拒绝。
	ips, err := net.LookupHost(host)
	if err != nil {
		return fmt.Errorf("解析主机名 %q 失败: %w", host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("%s：主机名 %q 没解析出地址", hint, host)
	}
	for _, a := range ips {
		if ip := net.ParseIP(a); ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("%s：%q 解析到非 loopback 地址 %s", hint, host, a)
		}
	}
	return nil
}

// newLocalServer 构造本机模式的 Server。Token 与 Users 刻意留空，让 noAuth() 为真，
// 也刻意不读 $WEAVE_TOKEN / $WEAVE_AUTHOR / users.tsv：这个模式的安全边界是
// 「只监听 loopback」，带上凭据只会让人误以为它可以对外暴露。
func newLocalServer(db *sql.DB, dir string) *weave.Server {
	return &weave.Server{
		DB:   db,
		Data: dir,
		Logf: func(f string, a ...any) {
			fmt.Fprintf(os.Stderr, "weave local: "+f+"\n", a...)
		},
	}
}

// cmdLocal 起一个只给本机用的 Web 实例，前台阻塞到收到中断信号。
func cmdLocal(args []string) error {
	fs := newFlags("local")
	addr := fs.String("addr", "127.0.0.1:0", "监听地址，必须是 loopback，端口 0 表示随机分配")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	noOpen := fs.Bool("no-open", false, "不自动打开浏览器")
	// 只绑定 loopback 本就是这唯一的模式，这个选项只为让脚本显式声明一遍。
	fs.Bool("bind-loopback-only", true, "只绑定 loopback（本模式恒为真）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := checkLoopbackAddr(*addr); err != nil {
		return err
	}

	dir := dataFlag(*data)
	// 长驻服务占排他锁：同一数据目录上不能再有第二个 weave 在跑。
	db, unlock, err := weave.OpenExclusive(weave.DbPath(dir))
	if err != nil {
		return err
	}
	defer db.Close()
	defer unlock()
	if _, ss, err := weave.CountContext(context.Background(), db); err == nil && ss == 0 {
		// 不在这里顺手跑 index：写库留给用户显式调用，免得一条「看一眼」的命令改了库。
		fmt.Fprintln(os.Stderr, "weave local: 库是空的，先跑 weave index 灌数据")
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	url := "http://" + ln.Addr().String()
	srv := newHTTPServer(newLocalServer(db, dir).Handler())

	fmt.Fprintln(os.Stderr, "weave local: 不鉴权、只监听 loopback；要共享给他人请用 weave serve")
	// stdout 只留这一行 URL，脚本可以直接抓。
	fmt.Println(url)
	if !*noOpen {
		if err := openBrowser(url); err != nil {
			// 无图形环境、SSH 会话里打不开浏览器是常态，不该让服务起不来。
			fmt.Fprintf(os.Stderr, "weave local: 打不开浏览器（%v），请手动访问上面的 URL\n", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), localShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		srv.Close()
	}
	fmt.Fprintln(os.Stderr, "已停止")
	return nil
}
