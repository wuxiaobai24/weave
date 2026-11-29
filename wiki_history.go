package weave

import (
	"strings"
	"time"
)

// wikiHistSep 分隔 git log 的格式字段，用控制字符避免与 commit message 撞车。
const wikiHistSep = "\x1f"

// wikiCommit 是页面历史里的一条 commit。
type wikiCommit struct {
	Hash    string
	Short   string
	Author  string
	When    time.Time
	Subject string
	Add     int
	Del     int
	// Patch 是这个 commit 对该文件的那一段 diff，页面展开时直接渲染。
	Patch string
}

// wikiHistoryLogFormat 是 git log 的 --format，字段顺序与 parseWikiLog 对齐。
var wikiHistoryLogFormat = strings.Join([]string{"%H", "%h", "%an", "%aI", "%s"}, wikiHistSep)

// wikiFileHistory 取一个页面文件的 commit 列表，按时间从新到旧。
// 一次 git log --follow -p 就拿到全部 commit 与各自的 diff，重命名也能跟到底。
func wikiFileHistory(dir, p string) ([]wikiCommit, error) {
	out, err := git(dir, "log", "--follow", "--no-color", "--no-ext-diff",
		"--format="+wikiHistoryLogFormat, "-p", "--", p)
	if err != nil {
		return nil, err
	}
	return parseWikiLog(out), nil
}

// parseWikiLog 解析 git log --format=<sep格式> -p 的输出。
// 一条 commit 是「格式行 + 该文件的 patch」；加减行数从 patch 逐行数出来。
func parseWikiLog(out string) []wikiCommit {
	var list []wikiCommit
	var body []string
	flush := func() {
		if len(list) == 0 {
			return
		}
		c := &list[len(list)-1]
		c.Patch = strings.Join(body, "\n")
		c.Add, c.Del = countPatchLines(body)
		body = nil
	}
	for _, line := range strings.Split(out, "\n") {
		if parts := strings.Split(line, wikiHistSep); len(parts) == 5 {
			flush()
			list = append(list, wikiCommit{
				Hash: parts[0], Short: parts[1], Author: parts[2],
				When: parseGitTime(parts[3]), Subject: parts[4],
			})
			continue
		}
		if len(list) == 0 {
			continue
		}
		body = append(body, line)
	}
	flush()
	return list
}

// countPatchLines 数 patch 里真正的增删行；文件头的 +++ / --- 不算。
func countPatchLines(lines []string) (add, del int) {
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
			continue
		case strings.HasPrefix(l, "+"):
			add++
		case strings.HasPrefix(l, "-"):
			del++
		}
	}
	return add, del
}

// parseGitTime 解 git 的 %aI（严格 ISO8601 带时区）；解不了返回零值。
func parseGitTime(v string) time.Time {
	if d, err := time.Parse(time.RFC3339, strings.TrimSpace(v)); err == nil {
		return d
	}
	return time.Time{}
}

// shortHash 是 commit hash 的短形态，git 已经给了 %h，这里只兜底。
func shortHash(h string) string {
	if len(h) <= 7 {
		return h
	}
	return h[:7]
}
