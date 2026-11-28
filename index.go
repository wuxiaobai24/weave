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

// Source 描述一种 harness 的会话目录与解析器。
type Source struct {
	Harness string
	Glob    string // 相对 $HOME 的路径模式，支持 *
	Adapter Adapter
}

// Sources 是本次支持的 5 种 harness。
var Sources = []Source{
	{"claude", ".claude/projects/*/*.jsonl", adClaude},
	{"codex", ".codex/sessions/*/*/*/*.jsonl", adCodex},
	{"hermes", ".hermes/sessions/*.jsonl", adHermes},
	{"omp", ".omp/agent/sessions/*/*.jsonl", adGeneric},
	{"pi", ".pi/agent/sessions/*/*.jsonl", adGeneric},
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
		paths, err := filepath.Glob(filepath.Join(home, s.Glob))
		if err != nil {
			return nil, err
		}
		sort.Strings(paths)
		for _, p := range paths {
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

// indexOne 解析单个文件并用一个事务替换该会话的全部事件与 FTS 行。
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
	if err := ix.replaceSession(sid, j, meta, evs, fi); err != nil {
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
