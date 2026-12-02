package main

import (
	"strings"
	"testing"

	"github.com/wuxiaobai24/weave"
)

// TestCapabilityCLIBackings 校验能力表里写了 CLI 的，那行命令真的在 cmdUsages 里。
//
// 这是根包那个测试的补齐：根包看不到 cmdUsages，只有这个包能看到。
// 两边合起来，才做到「能力表里写了 CLI 就一定真的有这条命令」。
func TestCapabilityCLIBackings(t *testing.T) {
	for _, c := range weave.Capabilities() {
		if c.CLI == "" {
			continue
		}
		if _, ok := lookupUsage(c.CLI); !ok {
			t.Errorf("%s: 能力表写了 CLI %q，但 cmdUsages 里没有这条命令", c.Name, c.CLI)
		}
	}
}

// TestEverySubcommandHasCapability 是反向检查：cmdUsages 里的每条命令
// 都应该在能力表里有对应项，否则说明命令开了、API 没开。
//
// 允许显式豁免：运维类与纯本地命令不对外提供服务。
// capabilityExempt 是有意不对应 API 的命令，逐条写明原因。
// 提成包级变量是为了让「检查豁免项是否过期」那个测试用同一份数据。
var capabilityExempt = map[string]string{
	"index":         "本地扫描，由本机文件系统驱动，hub 上没有对应动作",
	"stats":         "本地统计；hub 的规模看 /v1/health",
	"serve":         "起服务本身",
	"local":         "起服务本身",
	"edge":          "出站代理，不属于 hub 的能力",
	"ingest":        "入站通道，由 edge 推送，不是人从 API 写",
	"export":        "运维：整包备份",
	"restore":       "运维：从备份恢复",
	"skill install": "安装 SKILL.md 到本机 harness 目录",
	"resume":        "打印本机续接命令",
}

func TestEverySubcommandHasCapability(t *testing.T) {
	exempt := capabilityExempt
	covered := map[string]bool{}
	for _, c := range weave.Capabilities() {
		if c.CLI != "" {
			covered[c.CLI] = true
		}
	}
	for _, u := range cmdUsages {
		if covered[u.name] || exempt[u.name] != "" {
			continue
		}
		t.Errorf("命令 %q 既不在能力表里，也没在本测试的 exempt 里说明原因。\n"+
			"要么给它开一个 API 端点并在 capability.go 登记，要么写明为什么不需要。", u.name)
	}
}

// TestExemptNamesStillExist 校验 exempt 里没有过期的条目：
// 命令被删了却还留在豁免表里，会让反向检查悄悄失效。
func TestExemptNamesStillExist(t *testing.T) {
	for name := range capabilityExempt {
		if _, ok := lookupUsage(name); !ok {
			t.Errorf("exempt 里的 %q 已经不是命令了，从表里删掉", name)
		}
	}
}

// TestCapabilityUsageMentionsCLI 校验能力表里登记的 CLI 名能在 help 输出里找到，
// 避免表里写了名字但命令藏在别处。
func TestCapabilityUsageMentionsCLI(t *testing.T) {
	for _, c := range weave.Capabilities() {
		if c.CLI == "" {
			continue
		}
		u, ok := lookupUsage(c.CLI)
		if !ok {
			continue // 上一条测试已经报过
		}
		if !strings.Contains(u.use, "weave") {
			t.Errorf("%s: 用法行不像一条命令: %q", c.Name, u.use)
		}
	}
}
