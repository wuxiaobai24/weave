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

// backupRoot 是包内唯一的顶层目录。
const backupRoot = "weave-backup"

// 包内的固定项名，相对 backupRoot。
const (
	backupDBName   = "weave.db"
	backupMetaName = "meta.json"
	backupWikiDir  = "wiki"
	backupArtifact = "artifacts"
	backupRawDir   = "raw"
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
	// WithRaw 为真时一并打包 hub 收到的原始会话文件。
	WithRaw bool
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
	RawFiles  int    `json:"raw_files,omitempty"`
	RawRoot   string `json:"raw_root,omitempty"`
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
	entryMeta = backupRoot + "/" + backupMetaName
	entryDB   = backupRoot + "/" + backupDBName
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
	for _, item := range backupSources(o) {
		e := ExportEntry{Name: backupRoot + "/" + item.name + "/"}
		if item.want {
			files, bytes, err := dirStats(item.src, item.name == backupRawDir)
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
	meta := BackupMeta{
		At: now().UTC().Format(tsLayout), Version: Version,
		Sessions: sessions, Events: events, Wiki: wiki, Artifacts: artifacts,
	}
	if o.WithRaw {
		meta.RawRoot = filepath.Join(DataDir(o.Data), backupRawDir)
		meta.RawFiles, err = countFiles(meta.RawRoot, func(_ string, e fs.DirEntry) bool {
			return !pendingRawFile(e)
		})
		if err != nil {
			return BackupMeta{}, err
		}
	}
	return meta, nil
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
func dirStats(dir string, raw bool) (int, int64, error) {
	files := 0
	var bytes int64
	err := walkFiles(dir, false, func(_ string, e fs.DirEntry) error {
		if raw && pendingRawFile(e) {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		files++
		bytes += info.Size()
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
	sources := backupSources(o)
	if err := checkArchiveOutput(filepath.Dir(outAbs), sources); err != nil {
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
	snapshot, err := openBackupDB(snap, "ro")
	if err != nil {
		return res, err
	}
	o.DB = snapshot
	meta, err := exportMeta(o)
	closeErr := snapshot.Close()
	if err != nil {
		return res, err
	}
	if closeErr != nil {
		return res, closeErr
	}
	metaBody, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return res, err
	}
	metaFile := filepath.Join(tmpDir, backupMetaName)
	if err := os.WriteFile(metaFile, append(metaBody, '\n'), 0o644); err != nil {
		return res, err
	}

	tmpTar := filepath.Join(tmpDir, "archive.tar.gz")
	f, err := os.OpenFile(tmpTar, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return res, err
	}
	defer f.Close()
	items := []archiveItem{
		{src: metaFile, name: backupMetaName, want: true},
		{src: snap, name: backupDBName, want: true},
	}
	if err := writeArchive(f, append(items, sources...)); err != nil {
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

func checkArchiveOutput(parent string, sources []archiveItem) error {
	parent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	for _, src := range sources {
		if !src.want {
			continue
		}
		root, err := filepath.Abs(src.src)
		if err != nil {
			return err
		}
		root, err = filepath.EvalSymlinks(root)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(root, parent); err == nil && filepath.IsLocal(rel) {
			return fmt.Errorf("导出路径位于正在打包的目录中: %s", root)
		}
	}
	return nil
}

// archiveItem 是打包清单里的一项：单个文件或一个目录。
type archiveItem struct {
	// src 是磁盘上的源，name 是包内的相对路径（不含 backupRoot 前缀）。
	src  string
	name string
	// want 为假时整项跳过，用于可选目录。
	want bool
}

func backupSources(o ExportOpts) []archiveItem {
	items := []archiveItem{
		{src: WikiDir(o.Data), name: backupWikiDir, want: true},
		{src: ArtifactDir(o.Data), name: backupArtifact, want: o.WithArtifacts},
	}
	if o.WithRaw {
		items = append(items, archiveItem{src: filepath.Join(DataDir(o.Data), backupRawDir), name: backupRawDir, want: true})
	}
	return items
}

func pendingRawFile(e fs.DirEntry) bool {
	return !e.IsDir() && strings.HasPrefix(e.Name(), rawTempPrefix)
}

// writeArchive 把清单写成 tar.gz。文件内容一律流式拷贝，不整块读进内存。
func writeArchive(w io.Writer, items []archiveItem) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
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
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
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
		if !info.Mode().IsRegular() {
			return nil
		}
		return writeFileEntry(tw, it.src, it.name)
	}
	return filepath.WalkDir(it.src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if it.name == backupRawDir && pendingRawFile(d) {
			return nil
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
			info, err := d.Info()
			if err != nil {
				return err
			}
			// 空目录也留一条，解包出来的结构才与源一致。
			hdr, err := tar.FileInfoHeader(info, "")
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
		return writeFileEntry(tw, p, name)
	})
}

// writeFileEntry 把一个普通文件流式写进包。
func writeFileEntry(tw *tar.Writer, src, name string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	hdr, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	hdr.Name = backupRoot + "/" + name
	hdr.Format = tar.FormatPAX
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if _, err := io.CopyN(tw, f, info.Size()); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", name, err)
	}
	return nil
}
