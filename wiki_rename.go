package weave

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrTargetExists 表示改名目标路径上已经有页面，不允许覆盖。
var ErrTargetExists = errors.New("target page exists")

// RenameOpts 是改名的参数。
type RenameOpts struct {
	// NoRedirect 为真时旧路径不留跳转页，指向它的链接照样被改写到新路径。
	NoRedirect bool
}

// RenameResult 是一次改名的结果。
type RenameResult struct {
	Old string `json:"old"`
	New string `json:"new"`
	// Title 是新页标题，跳转页的链接文字用它。
	Title string `json:"title"`
	// Links 是被改写的链接处数，Pages 是被改到链接的页面数（不含旧路径的跳转页）。
	Links int `json:"links"`
	Pages int `json:"pages"`
	// Stub 为真表示旧路径留下了跳转页。
	Stub bool `json:"stub"`
	// Commit 是新页最后一次提交的短 hash。
	Commit string `json:"commit"`
}

// Rename 把一页移到新路径，并改写全部指向它的双向链接。
//
// 数据形状：页面正文逐行处理，围栏代码块与行内代码里的 [[...]] 是示例文本，原样保留；
// 模块边界：本文件只碰磁盘文件、git 与派生表，路径合法性一律交给 NormalizePath；
// 不变量：磁盘是唯一真相，派生表按磁盘现状逐页重建，因此改名后 links 表必然与正文一致。
func (w *Wiki) Rename(p, newPath string, o RenameOpts) (RenameResult, error) {
	var res RenameResult
	if abs := strings.TrimSpace(newPath); abs != "" && (strings.HasPrefix(abs, "/") || filepath.IsAbs(abs)) {
		return res, fmt.Errorf("非法页面路径 %q", abs)
	}
	oldP, err := NormalizePath(p)
	if err != nil {
		return res, err
	}
	newP, err := NormalizePath(newPath)
	if err != nil {
		return res, err
	}
	if oldP == newP {
		return res, fmt.Errorf("新旧路径相同: %s", oldP)
	}
	body, err := w.readFile(oldP)
	if err != nil {
		return res, err
	}
	if _, err := os.Stat(w.abs(newP)); err == nil {
		return res, fmt.Errorf("%s: %w", newP, ErrTargetExists)
	}
	// 状态跟着页面走：派生表里旧路径的状态是这次改名的输入，改名本身不改状态。
	status := w.storedStatus(oldP)
	res = RenameResult{Old: oldP, New: newP, Title: titleOf(body, newP), Stub: !o.NoRedirect}

	if err := os.MkdirAll(filepath.Dir(w.abs(newP)), 0o755); err != nil {
		return res, err
	}
	if err := w.gitMv(oldP, newP); err != nil {
		return res, err
	}
	touched, links, err := w.rewriteRefs(oldP, newP)
	if err != nil {
		return res, err
	}
	res.Links, res.Pages = links, len(touched)
	if res.Stub {
		stub := stubBody(newP, res.Title, w.now())
		if err := os.WriteFile(w.abs(oldP), []byte(stub), 0o644); err != nil {
			return res, err
		}
		if err := w.commitRename(oldP, newP, append(touched, oldP)); err != nil {
			return res, err
		}
	} else if err := w.commitRename(oldP, newP, touched); err != nil {
		return res, err
	}

	// 派生表只动受影响的页：旧路径、新路径与被改写过链接的页。
	// 其余页面（updated_by / updated_at）不受这次改名影响，不做全库重建。
	if err := w.unindex(oldP); err != nil {
		return res, err
	}
	if err := w.reindexPath(newP, status); err != nil {
		return res, err
	}
	if res.Stub {
		if err := w.reindexPath(oldP, PageStatusPublished); err != nil {
			return res, err
		}
	}
	for _, t := range touched {
		if t == newP || t == oldP {
			continue
		}
		if err := w.reindexPath(t, w.storedStatus(t)); err != nil {
			return res, err
		}
	}
	if out, err := git(w.Dir, "rev-parse", "--short", "HEAD"); err == nil {
		res.Commit = strings.TrimSpace(out)
	}
	return res, nil
}

// gitMv 用 git mv 移动页面；wiki 目录还不是 git 仓库时退回普通改名。
func (w *Wiki) gitMv(oldP, newP string) error {
	if _, err := os.Stat(filepath.Join(w.Dir, ".git")); err != nil {
		if err := os.Rename(w.abs(oldP), w.abs(newP)); err != nil {
			return fmt.Errorf("移动 %s 到 %s 失败: %w", oldP, newP, err)
		}
		return nil
	}
	if out, err := git(w.Dir, "mv", "--", oldP, newP); err != nil {
		return fmt.Errorf("git mv: %v: %s", err, out)
	}
	return nil
}

// commitRename 把改名涉及的路径一起提交，message 记成 rename <old> -> <new>。
// 旧路径在 --no-redirect 下已不存在，它由 git mv 暂存的删除带走，就只把它交给 commit pathspec。
func (w *Wiki) commitRename(oldP, newP string, touched []string) error {
	paths := append([]string{oldP, newP}, touched...)
	var add []string
	for _, p := range paths {
		if _, err := os.Stat(w.abs(p)); err == nil {
			add = append(add, p)
		}
	}
	if len(add) > 0 {
		if out, err := git(w.Dir, append([]string{"add", "-A", "--"}, add...)...); err != nil {
			return fmt.Errorf("git add: %v: %s", err, out)
		}
	}
	args := append([]string{"commit", "-q", "-m", "rename " + oldP + " -> " + newP, "--"}, paths...)
	if out, err := gitAuthor(w.Dir, authorOf(WriteOpts{}), args...); err != nil {
		return fmt.Errorf("git commit: %v: %s", err, out)
	}
	return nil
}

// rewriteRefs 遍历 wiki 下全部 .md，把指向 oldP 的链接换成 newP。
// 返回被改写的页面（相对路径）与被改写的链接处数。
func (w *Wiki) rewriteRefs(oldP, newP string) ([]string, int, error) {
	var pages []string
	total := 0
	err := filepath.WalkDir(w.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		next, n := rewriteLinks(string(b), oldP, newP)
		if n == 0 {
			return nil
		}
		if err := os.WriteFile(p, []byte(next), info.Mode().Perm()); err != nil {
			return err
		}
		rel, err := filepath.Rel(w.Dir, p)
		if err != nil {
			return err
		}
		pages = append(pages, filepath.ToSlash(rel))
		total += n
		return nil
	})
	return pages, total, err
}

// stubBody 是旧路径留下的跳转页：正文指向新页，人点进来还能接着走。
func stubBody(newP, title string, at time.Time) string {
	return fmt.Sprintf("# 已移动到 [[%s|%s]]\n\n这页在 %s 被重命名，旧链接仍然有效。\n",
		newP, title, at.Format("2006-01-02"))
}

// reindexPath 按磁盘上的当前正文重建该页的派生行，status 由调用方定。
func (w *Wiki) reindexPath(p, status string) error {
	body, err := w.readFile(p)
	if err != nil {
		return err
	}
	srcs, broken := w.classifySources(body)
	return w.reindex(p, body, srcs, broken, WriteOpts{Status: status})
}

// rewriteLinks 把正文里指向 oldP 的双向链接换成 newP，返回新正文与改写的处数。
// 围栏代码块里的 [[...]] 是示例文本，整块原样保留。
func rewriteLinks(body, oldP, newP string) (string, int) {
	lines := strings.Split(body, "\n")
	fence := ""
	total := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:3]
			continue
		}
		next, n := rewriteLinkLine(line, oldP, newP)
		if n > 0 {
			lines[i] = next
			total += n
		}
	}
	return strings.Join(lines, "\n"), total
}

// rewriteLinkLine 处理单行：反引号包住的代码段原样保留，其余位置按需改写。
func rewriteLinkLine(line, oldP, newP string) (string, int) {
	var b strings.Builder
	total := 0
	rest := line
	for {
		i := strings.IndexByte(rest, '`')
		if i < 0 {
			break
		}
		j := strings.IndexByte(rest[i+1:], '`')
		if j < 0 {
			break
		}
		seg, n := rewriteLinkSegment(rest[:i], oldP, newP)
		b.WriteString(seg)
		total += n
		b.WriteString(rest[i : i+j+2])
		rest = rest[i+j+2:]
	}
	seg, n := rewriteLinkSegment(rest, oldP, newP)
	b.WriteString(seg)
	return b.String(), total + n
}

// rewriteLinkSegment 改写一段不含反引号的文本里的链接。
// [[old]] / [[old|别名]] / [[old#anchor]] 三种形态都保留各自的后缀，
// 新路径的末尾写法跟着原链接走：原来不带 .md 的仍不带。
func rewriteLinkSegment(seg, oldP, newP string) (string, int) {
	n := 0
	out := wikiLinkRe.ReplaceAllStringFunc(seg, func(m string) string {
		sub := wikiLinkRe.FindStringSubmatch(m)
		target, anchor := splitRef(sub[1])
		np, err := NormalizePath(target)
		if err != nil || np != oldP {
			return m
		}
		n++
		next := newP + anchor
		if !strings.HasSuffix(strings.ToLower(target), ".md") {
			next = strings.TrimSuffix(newP, ".md") + anchor
		}
		if strings.Contains(m, "|") {
			return "[[" + next + "|" + sub[2] + "]]"
		}
		return "[[" + next + "]]"
	})
	return out, n
}

// splitRef 把 [[target#anchor]] 的锚点部分拆出来，形式为 "" 或 "#anchor"。
func splitRef(ref string) (target, anchor string) {
	ref = strings.TrimSpace(ref)
	i := strings.IndexByte(ref, '#')
	if i < 0 {
		return ref, ""
	}
	a := strings.TrimSpace(ref[i+1:])
	if a == "" {
		return strings.TrimSpace(ref[:i]), ""
	}
	return strings.TrimSpace(ref[:i]), "#" + a
}

