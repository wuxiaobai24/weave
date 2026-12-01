package weave

import (
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Source 描述一种 harness 的会话根目录与解析器。
// Root 相对 $HOME，其下递归匹配 *.jsonl：harness 的会话层级并不统一，
// omp/pi 会有 sessions/<dir>/<session-id>/*.jsonl 这类深一层结构，
// 只按固定层数的 glob 匹配会漏采。
type Source struct {
	Harness string
	Root    string // 相对 $HOME 的目录，递归扫描
	Adapter Adapter
}

// Sources 是本次支持的 5 种 harness。
var Sources = []Source{
	{"claude", ".claude/projects", adClaude},
	{"codex", ".codex/sessions", adCodex},
	{"hermes", ".hermes/sessions", adHermes},
	{"omp", ".omp/agent/sessions", adGeneric},
	{"pi", ".pi/agent/sessions", adGeneric},
}

// SourcePaths 返回某个 harness 根目录下递归找到的全部 .jsonl，按路径排序。
// root 不存在或不可读时返回空集：本机没装某个 harness 是常态，不算错误。
func SourcePaths(root string) []string {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // 不跟符号链接，避免环
		}
		out = append(out, p)
		return nil
	})
	if err != nil {
		return out
	}
	sort.Strings(out)
	return out
}

// Job 是一个待索引的会话文件。
type Job struct {
	Machine string
	Harness string
	Path    string
	Adapter Adapter
}

// RawRoot 是跨机归档区：$HOME/.weave/raw/<machine>/<harness>/**.jsonl。
var RawRoot = ".weave/raw"

// Jobs 枚举本机 5 种 harness 与归档区的全部会话文件。
func Jobs(home string) ([]Job, error) {
	var jobs []Job
	me := MachineID()
	for _, s := range Sources {
		for _, p := range SourcePaths(filepath.Join(home, s.Root)) {
			jobs = append(jobs, Job{Machine: me, Harness: s.Harness, Path: p, Adapter: s.Adapter})
		}
	}
	raw := filepath.Join(home, RawRoot)
	err := filepath.WalkDir(raw, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 归档区不存在不算错误
		}
		if d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
			return nil
		}
		rel, rerr := filepath.Rel(raw, p)
		if rerr != nil {
			return nil
		}
		parts := strings.Split(rel, string(os.PathSeparator))
		if len(parts) < 3 {
			return nil
		}
		ad := adGeneric
		for _, s := range Sources {
			if s.Harness == parts[1] {
				ad = s.Adapter
				break
			}
		}
		jobs = append(jobs, Job{Machine: parts[0], Harness: parts[1], Path: p, Adapter: ad})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return jobs, nil
}

// IndexStat 是一次索引的统计。
type IndexStat struct {
	Scanned   int
	Indexed   int
	Skipped   int
	Failed    int
	Events    int
	PerHarnes map[string]int
}

// Indexer 负责增量入库。
type Indexer struct {
	DB    *sql.DB
	Home  string
	Log   io.Writer
	Force bool
	Harn  map[string]bool
	Mach  map[string]bool
}

// Index 扫描全部来源，按 src_mtime + src_size 判断是否变化。
func (ix *Indexer) Index() (IndexStat, error) {
	st := IndexStat{PerHarnes: map[string]int{}}
	jobs, err := Jobs(ix.Home)
	if err != nil {
		return st, err
	}
	prev, err := ix.loadState()
	if err != nil {
		return st, err
	}
	for _, j := range jobs {
		if len(ix.Harn) > 0 && !ix.Harn[j.Harness] {
			continue
		}
		if len(ix.Mach) > 0 && !ix.Mach[j.Machine] {
			continue
		}
		st.Scanned++
		fi, err := os.Stat(j.Path)
		if err != nil {
			st.Failed++
			ix.warn(j.Path, err)
			continue
		}
		if p, ok := prev[j.Path]; ok && !ix.Force && p.size == fi.Size() && p.mtime == mtimeOf(fi) {
			st.Skipped++
			continue
		}
		n, err := ix.indexOne(j, fi)
		if err != nil {
			st.Failed++
			ix.warn(j.Path, err)
			continue
		}
		st.Indexed++
		st.Events += n
		st.PerHarnes[j.Harness]++
	}
	return st, nil
}

// mtimeOf 统一用秒级浮点，和 REAL 列精度对齐。
func mtimeOf(fi os.FileInfo) float64 {
	return float64(fi.ModTime().UnixNano()) / 1e9
}

func (ix *Indexer) warn(path string, err error) {
	if ix.Log != nil {
		fmt.Fprintf(ix.Log, "  ! %s: %v\n", path, err)
	}
}

// IndexFile 解析单个已知文件并整份重写入库。hub 收到新区块后立刻调它，
// 幂等性与 Index 里的逐文件处理一致：按 sid 原地替换，不产生第二条会话。
func (ix *Indexer) IndexFile(j Job) (int, error) {
	fi, err := os.Stat(j.Path)
	if err != nil {
		return 0, err
	}
	return ix.indexOne(j, fi)
}

// indexOne 解析单个文件：能接在已有行后面就只插新增部分，否则整份重建。
func (ix *Indexer) indexOne(j Job, fi os.FileInfo) (int, error) {
	f, err := os.Open(j.Path)
	if err != nil {
		return 0, err
	}
	ad := j.Adapter
	if ad == nil {
		ad = AdapterFor(j.Harness)
	}
	stem := strings.TrimSuffix(filepath.Base(j.Path), ".jsonl")
	meta, evs, err := ad(f, stem)
	f.Close()
	if err != nil {
		return 0, err
	}
	if meta.NativeID == "" {
		meta.NativeID = stem
	}
	if meta.Title == "" {
		meta.Title = deriveTitle(evs, stem)
	}
	sid := j.Machine + ":" + j.Harness + ":" + meta.NativeID
	// 先试尾部追加：命中就只能插新增的几条，没命中再退回整份重建。
	_, appended, err := ix.AppendSession(sid, j, meta, evs, fi)
	if err != nil {
		return 0, err
	}
	if appended {
		return len(evs), nil
	}
	if err := ix.replaceSession(sid, j, meta, evs, fi); err != nil {
		return 0, err
	}
	// 指纹要在事件行写完后再存，否则下一次追加没有可比对的基线。
	if err := ix.setEventsFP(sid, evs); err != nil {
		return 0, err
	}
	return len(evs), nil
}

type fileState struct {
	mtime float64
	size  int64
}

func (ix *Indexer) loadState() (map[string]fileState, error) {
	out := map[string]fileState{}
	rows, err := ix.DB.Query("SELECT src_path, src_mtime, src_size FROM sessions WHERE src_path IS NOT NULL")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			p  string
			m  sql.NullFloat64
			sz sql.NullInt64
		)
		if err := rows.Scan(&p, &m, &sz); err != nil {
			return nil, err
		}
		out[p] = fileState{mtime: m.Float64, size: sz.Int64}
	}
	return out, rows.Err()
}
