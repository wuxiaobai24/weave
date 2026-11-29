package weave

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// backupRoot 是包内唯一的顶层目录。解包后它本身就是一份数据目录，
// 换名 + 重启即可恢复，不需要 import 子命令。
const backupRoot = "weave-backup"

// 包内的固定项名，相对 backupRoot。
const (
	backupDBName   = "weave.db"
	backupMetaName = "meta.json"
	backupWikiDir  = "wiki"
	backupArtifact = "artifacts"
)

// ExportOpts 是一次导出（或试算清单）的输入。
type ExportOpts struct {
	// DB 是线上库连接，快照从它取；不能为空。
	DB *sql.DB
	// Data 是数据目录，wiki/ 与 artifacts/ 从它下面取。
	Data string
	// Out 是目标 .tar.gz 路径；只算清单时留空。
	Out string
	// WithArtifacts 为真时把内容寻址的产物文件一并打包。
	WithArtifacts bool
	// Now 供测试替换时钟。
	Now func() time.Time
}

// BackupMeta 是包内 meta.json 的内容，恢复后据此判断这份备份新旧。
type BackupMeta struct {
	At        string `json:"at"`
	Version   string `json:"version"`
	Sessions  int    `json:"sessions"`
	Events    int    `json:"events"`
	Wiki      int    `json:"wiki"`
	Artifacts int    `json:"artifacts"`
}

// ExportEntry 是清单里的一项：目录聚合成一行，附文件数与字节数。
type ExportEntry struct {
	Name  string `json:"name"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

// ExportPlan 是「会打包什么、多大」的答案。
type ExportPlan struct {
	Root    string        `json:"root"`
	Entries []ExportEntry `json:"entries"`
	Bytes   int64         `json:"bytes"`
	Meta    BackupMeta    `json:"meta"`
}

// ExportResult 是一次导出的结果。
type ExportResult struct {
	Path  string     `json:"path"`
	Bytes int64      `json:"bytes"`
	Meta  BackupMeta `json:"meta"`
}

// 采集清单时的目录项名，CLI 与 JSON 共用。
const (
	entryMeta  = backupRoot + "/" + backupMetaName
	entryDB    = backupRoot + "/" + backupDBName
	entryWiki  = backupRoot + "/" + backupWikiDir + "/"
	entryArtis = backupRoot + "/" + backupArtifact + "/"
)

// PlanExport 数一遍这次导出会打包什么。
// 库的大小按 page_count × page_size 估算，和 VACUUM INTO 出来的快照一致，
// 不必为了给个数就先把快照做出来。
func PlanExport(o ExportOpts) (ExportPlan, error) {
	plan := ExportPlan{Root: backupRoot}
	if o.DB == nil {
		return plan, fmt.Errorf("导出需要已打开的库连接")
	}
	meta, err := exportMeta(o)
	if err != nil {
		return plan, err
	}
	plan.Meta = meta
	metaBytes, err := jsonSize(meta)
	if err != nil {
		return plan, err
	}
	plan.Entries = append(plan.Entries, ExportEntry{Name: entryMeta, Files: 1, Bytes: metaBytes})
	dbBytes, err := snapshotSize(o.DB)
	if err != nil {
		return plan, err
	}
	plan.Entries = append(plan.Entries, ExportEntry{Name: entryDB, Files: 1, Bytes: dbBytes})
	dirs := []struct {
		name string
		dir  string
		want bool
	}{
		// wiki 连同 .git 一起打包，所以体积统计也把 .git 算进去。
		{entryWiki, WikiDir(o.Data), true},
		{entryArtis, ArtifactDir(o.Data), o.WithArtifacts},
	}
	for _, d := range dirs {
		e := ExportEntry{Name: d.name}
		if d.want {
			files, bytes, err := dirStats(d.dir, false)
			if err != nil {
				return plan, err
			}
			e.Files, e.Bytes = files, bytes
		}
		plan.Entries = append(plan.Entries, e)
		plan.Bytes += e.Bytes
	}
	for _, e := range plan.Entries[:2] {
		plan.Bytes += e.Bytes
	}
	return plan, nil
}

// exportMeta 收集 meta.json 的四个计数，全部按当下线上状态现取。
func exportMeta(o ExportOpts) (BackupMeta, error) {
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	events, sessions, err := Count(o.DB)
	if err != nil {
		return BackupMeta{}, err
	}
	wiki, err := countFiles(WikiDir(o.Data), func(p string, e fs.DirEntry) bool {
		return strings.HasSuffix(strings.ToLower(e.Name()), ".md")
	})
	if err != nil {
		return BackupMeta{}, err
	}
	var artifacts int
	if o.WithArtifacts {
		artifacts, err = countFiles(ArtifactDir(o.Data), nil)
		if err != nil {
			return BackupMeta{}, err
		}
	}
	return BackupMeta{
		At: now().UTC().Format(tsLayout), Version: Version,
		Sessions: sessions, Events: events, Wiki: wiki, Artifacts: artifacts,
	}, nil
}

// jsonSize 是 meta.json 打出来后占的字节数。
func jsonSize(v any) (int64, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return 0, err
	}
	return int64(len(b) + 1), nil
}

// snapshotSize 用页数与页大小估算快照体积。
func snapshotSize(db *sql.DB) (int64, error) {
	var pages, pageSize int64
	if err := db.QueryRow(`PRAGMA page_count`).Scan(&pages); err != nil {
		return 0, err
	}
	if err := db.QueryRow(`PRAGMA page_size`).Scan(&pageSize); err != nil {
		return 0, err
	}
	return pages * pageSize, nil
}

// dirStats 统计目录下普通文件的文件数与总字节数；目录不存在时算空。
// skipGit 为真时不计 .git，用于只关心内容的统计。
func dirStats(dir string, skipGit bool) (int, int64, error) {
	files := 0
	var bytes int64
	err := walkFiles(dir, skipGit, func(p string, e fs.DirEntry) error {
		files++
		if info, err := e.Info(); err == nil {
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes, err
}

// countFiles 数一遍目录下符合条件的文件；目录不存在时算 0。
func countFiles(dir string, match func(string, fs.DirEntry) bool) (int, error) {
	n := 0
	err := walkFiles(dir, true, func(p string, e fs.DirEntry) error {
		if match == nil || match(p, e) {
			n++
		}
		return nil
	})
	return n, err
}

// walkFiles 遍历目录里的普通文件，跳过目录不存在这类错误。
func walkFiles(dir string, skipGit bool, fn func(string, fs.DirEntry) error) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if skipGit && d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return fn(p, d)
	})
}

// Export 把库快照、wiki 仓库与（可选）产物打成一个 tar.gz。
//
// 数据形状：包内只有 weave-backup/ 一个顶层目录，全部条目用相对路径；
// 模块边界：库的一致性快照交给 SQLite 的 VACUUM INTO，WAL 里未合并的页面也一并落进快照；
// 不变量：先在目标同目录写出 .tmp 再 rename，中途失败不会留下半个 .tar.gz。
func Export(o ExportOpts) (ExportResult, error) {
	var res ExportResult
	if strings.TrimSpace(o.Out) == "" {
		return res, fmt.Errorf("必须给导出路径 --out <path.tar.gz>")
	}
	if o.DB == nil {
		return res, fmt.Errorf("导出需要已打开的库连接")
	}
	out := o.Out
	if !strings.HasSuffix(strings.ToLower(out), ".tar.gz") && !strings.HasSuffix(strings.ToLower(out), ".tgz") {
		out += ".tar.gz"
	}
	outAbs, err := filepath.Abs(out)
	if err != nil {
		return res, err
	}
	if err := os.MkdirAll(filepath.Dir(outAbs), 0o755); err != nil {
		return res, err
	}
	// 临时区放在目标同目录，快照与 .tmp 都在同一个文件系统上，rename 才是原子的。
	tmpDir, err := os.MkdirTemp(filepath.Dir(outAbs), ".weave-export-*")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(tmpDir)

	snap := filepath.Join(tmpDir, backupDBName)
	// VACUUM INTO 是 SQLite 的在线备份接口：写出的是一份完整且一致的库文件，
	// 不会像 cp 那样在 WAL 模式下拿到半截状态。
	if _, err := o.DB.Exec(`VACUUM INTO ?`, snap); err != nil {
		return res, fmt.Errorf("库快照失败: %w", err)
	}
	meta, err := exportMeta(o)
	if err != nil {
		return res, err
	}
	metaBody, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return res, err
	}
	metaFile := filepath.Join(tmpDir, backupMetaName)
	if err := os.WriteFile(metaFile, append(metaBody, '\n'), 0o644); err != nil {
		return res, err
	}

	tmpTar := outAbs + ".tmp"
	f, err := os.Create(tmpTar)
	if err != nil {
		return res, err
	}
	defer func() {
		f.Close()
		os.Remove(tmpTar)
	}()
	if err := writeArchive(f, []archiveItem{
		{src: metaFile, name: backupMetaName, want: true},
		{src: snap, name: backupDBName, want: true},
		// wiki 目录整体打包，含 .git，解包后连历史都在。
		{src: WikiDir(o.Data), name: backupWikiDir, want: true},
		{src: ArtifactDir(o.Data), name: backupArtifact, want: o.WithArtifacts},
	}); err != nil {
		return res, err
	}
	if err := f.Close(); err != nil {
		return res, err
	}
	info, err := os.Stat(tmpTar)
	if err != nil {
		return res, err
	}
	if err := os.Rename(tmpTar, outAbs); err != nil {
		return res, err
	}
	res = ExportResult{Path: outAbs, Bytes: info.Size(), Meta: meta}
	return res, nil
}

// archiveItem 是打包清单里的一项：单个文件或一个目录。
type archiveItem struct {
	// src 是磁盘上的源，name 是包内的相对路径（不含 backupRoot 前缀）。
	src string
	// name 为空表示把目录内容铺到包根，用于单文件项。
	name string
	// want 为假时整项跳过，用于可选目录。
	want bool
	// skipGit 为真时跳过 .git，wiki 需要保留历史，所以默认是假。
	skipGit bool
}

// writeArchive 把清单写成 tar.gz。文件内容一律流式拷贝，不整块读进内存。
func writeArchive(w io.Writer, items []archiveItem) error {
	gz := gzip.NewWriter(w)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()
	// 前提条件：根目录条目先写，解包工具才不会因为父目录不存在而报错。
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeDir, Name: backupRoot + "/", Mode: 0o755,
		ModTime: time.Now(), Format: tar.FormatPAX,
	}); err != nil {
		return err
	}
	for _, it := range items {
		if !it.want {
			continue
		}
		if err := addToArchive(tw, it); err != nil {
			return err
		}
	}
	return nil
}

// addToArchive 把一项写进包；目录递归展开，每一项都带自己的目录条目。
func addToArchive(tw *tar.Writer, it archiveItem) error {
	info, err := os.Lstat(it.src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return writeFileEntry(tw, it.src, it.name, info)
	}
	return filepath.WalkDir(it.src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(it.src, p)
		if err != nil {
			return err
		}
		name := it.name
		if rel != "." {
			name = path.Join(name, filepath.ToSlash(rel))
		}
		if d.IsDir() {
			if d.Name() == ".git" && it.skipGit {
				return filepath.SkipDir
			}
			// 空目录也留一条，解包出来的结构才与源一致。
			hdr, err := tar.FileInfoHeader(info0(d), "")
			if err != nil {
				return err
			}
			hdr.Name = backupRoot + "/" + name + "/"
			hdr.Format = tar.FormatPAX
			return tw.WriteHeader(hdr)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		return writeFileEntry(tw, p, name, fi)
	})
}

// info0 把目录项取成 FileInfo；取不到时退回一个最小描述，只影响权限位。
func info0(d fs.DirEntry) fs.FileInfo {
	if fi, err := d.Info(); err == nil {
		return fi
	}
	return dirInfo{name: d.Name()}
}

// dirInfo 是没有 stat 结果时的目录占位，只提供 tar 需要的字段。
type dirInfo struct{ name string }

func (d dirInfo) Name() string       { return d.name }
func (d dirInfo) Size() int64        { return 0 }
func (d dirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o755 }
func (d dirInfo) ModTime() time.Time { return time.Now() }
func (d dirInfo) IsDir() bool        { return true }
func (d dirInfo) Sys() any           { return nil }

// writeFileEntry 把一个普通文件流式写进包。
func writeFileEntry(tw *tar.Writer, src, name string, info fs.FileInfo) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	hdr, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	hdr.Name = backupRoot + "/" + name
	hdr.Format = tar.FormatPAX
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if _, err := io.Copy(tw, f); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", name, err)
	}
	return nil
}
