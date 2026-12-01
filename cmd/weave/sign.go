package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/wuxiaobai24/weave"
)

// signDefaultTTL 是 `artifact sign` 不给 --ttl 时的有效期。
const signDefaultTTL = 7 * 24 * time.Hour

// artifactSign 给一条产物签一个到期自动作废的链接，打印完整 URL。
// 签发用的凭据与 hub 同源：users.tsv 有映射行时取第一行，否则取单 token，
// 所以必须在 hub 的机器上、用同一份数据目录执行，签出来的链接才对得上。
func artifactSign(args []string) error {
	fs := newFlags("artifact sign")
	hub := fs.String("hub-base", "", "打印 URL 用的前缀，缺省 $WEAVE_BASE_URL 或 "+defaultHubBase)
	ttl := fs.String("ttl", "7d", "有效期，如 24h / 7d，上限 30d")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	dbPath := fs.String("db", "", "库文件路径")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave artifact sign <id> [--ttl 7d] [--hub-base url] [--json]")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("id 必须是正整数: %q", fs.Arg(0))
	}
	// 先校参数与产物存在性：签一条指向 404 的链接没有意义。
	span, err := parseSignTTL(*ttl)
	if err != nil {
		return err
	}
	if span > weave.SignedMaxTTL {
		return fmt.Errorf("--ttl 最长 %s，收到 %s", weave.SignedMaxTTL, span)
	}
	st, _, closer, err := openArtifacts(*data, *dbPath)
	if err != nil {
		return err
	}
	defer closer()
	if _, err := st.ByID(context.Background(), id); err != nil {
		if errors.Is(err, weave.ErrArtifactNotFound) {
			return fmt.Errorf("产物 %d 不存在", id)
		}
		return err
	}
	key, err := signingKey(*data)
	if err != nil {
		return err
	}
	tok, exp, err := weave.SignURL(key, weave.SignedScopeArtifact, id, span, time.Now())
	if err != nil {
		return err
	}
	url := hubBase(*hub) + "/a/" + strconv.FormatInt(id, 10) + "?t=" + tok
	if *asJSON {
		return encodeJSON(struct {
			ID        int64  `json:"id"`
			URL       string `json:"url"`
			ExpiresAt string `json:"expires_at"`
		}{id, url, exp.UTC().Format(time.RFC3339)})
	}
	fmt.Println(url)
	return nil
}

// signingKey 按与 hub 相同的规则取鉴权凭据，派生出签名密钥。
// 取不到凭据时明确报错：本地随便造一把密钥签出来的链接，hub 验证不过。
func signingKey(data string) ([]byte, error) {
	dir := dataFlag(data)
	users, err := weave.LoadUsers(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读 %s 失败: %w", weave.UsersFileName, err)
	}
	if len(users) > 0 {
		return weave.SignedSigningKey(users[0].Token), nil
	}
	tok := strings.TrimSpace(os.Getenv("WEAVE_TOKEN"))
	if tok == "" {
		// 与 serve 同一个来源：token 文件不在时读出来就生成一份，两边看到的是同一个值。
		got, _, _, err := weave.EnsureToken(dir)
		if err != nil {
			return nil, err
		}
		tok = got
	}
	return weave.SignedSigningKey(tok), nil
}

// parseSignTTL 解析 --ttl：Go 的 duration 语法之外再认 d（Go 没有天）。
func parseSignTTL(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if d, err := time.ParseDuration(v); err == nil {
		return d, nil
	}
	// 只补 d：1d / 7d 这类整体换成小时，混写的 1d12h 不猜。
	if n, ok := strings.CutSuffix(v, "d"); ok {
		days, err := strconv.ParseInt(n, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("--ttl 不认识的写法: %q，可用 24h / 7d", v)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	return 0, fmt.Errorf("--ttl 不认识的写法: %q，可用 24h / 7d", v)
}
