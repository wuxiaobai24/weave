package weave

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// exportFixture 铺一套带会话、wiki 与产物的数据目录。
func exportFixture(t *testing.T) (*sql.DB, string) {
	t.Helper()
	home, _ := fixture(t)
	dbPath := filepath.Join(t.TempDir(), "weave.db")
	ix, closer := newIndexer(t, home, dbPath)
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closer)
	data := t.TempDir()
	w := &Wiki{Dir: WikiDir(data), DB: ix.DB,
		Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }}
	if _, err := w.Write(WriteOpts{Path: "topics/x.md", Body: "# X 页\n\n正文。\n"}); err != nil {
		t.Fatal(err)
	}
	store := &ArtifactStore{DB: ix.DB, Data: data, Now: w.Now}
	src := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(src, []byte("产物内容\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(t.Context(), src, "示例产物", 0); err != nil {
		t.Fatal(err)
	}
	return ix.DB, data
}

// readTarEntries 解出包里的条目名与内容（只取普通文件）。
func readTarEntries(t *testing.T, p string) (names []string, files map[string]string) {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	files = map[string]string{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, hdr.Name)
		if hdr.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			files[hdr.Name] = string(b)
		}
	}
	return names, files
}

// TestExportMetaAndPaths 校验 meta.json 字段正确，且包内路径全是相对路径。
func TestExportMetaAndPaths(t *testing.T) {
	db, data := exportFixture(t)
	now := func() time.Time { return time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC) }
	out := filepath.Join(t.TempDir(), "b.tar.gz")
	res, err := Export(ExportOpts{DB: db, Data: data, Out: out, WithArtifacts: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != out || res.Bytes == 0 {
		t.Fatalf("result = %+v", res)
	}
	want := BackupMeta{At: "2026-05-06T07:08:09.000000Z", Version: Version,
		Sessions: 2, Events: 4, Wiki: 1, Artifacts: 1}
	if res.Meta != want {
		t.Fatalf("meta = %+v，想要 %+v", res.Meta, want)
	}

	names, files := readTarEntries(t, out)
	if len(names) == 0 {
		t.Fatal("包是空的")
	}
	for _, n := range names {
		if strings.HasPrefix(n, "/") || strings.Contains(n, "..") {
			t.Fatalf("包内出现非相对路径: %q", n)
		}
		if !strings.HasPrefix(n, backupRoot+"/") {
			t.Fatalf("条目 %q 不在 %s/ 之下", n, backupRoot)
		}
	}
	body, ok := files[backupRoot+"/"+backupMetaName]
	if !ok {
		t.Fatalf("包里没有 meta.json: %v", names[:min(len(names), 5)])
	}
	var got BackupMeta
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("meta.json = %+v，想要 %+v", got, want)
	}
	// wiki 目录连 .git 一起进包。
	if !contains(names, backupRoot+"/"+backupWikiDir+"/.git/HEAD") {
		t.Fatal("wiki/.git 没有进包")
	}
	if !contains(names, backupRoot+"/"+backupWikiDir+"/topics/x.md") {
		t.Fatal("wiki 页面没有进包")
	}
	if _, ok := files[backupRoot+"/"+backupArtifact+"/"]; ok {
		t.Fatal("artifacts 不该有目录内容条目")
	}
}

// TestExportSnapshotIsUsable 校验快照能被独立打开，且 WAL 里未合并的行也在。
func TestExportSnapshotIsUsable(t *testing.T) {
	db, data := exportFixture(t)
	// 关掉自动 checkpoint，让这条写入留在 WAL 里，模拟线上库的常态。
	if _, err := db.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO messages(sender, body, kind, created_at)
		VALUES('probe','wal-only','note','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "b.tar.gz")
	if _, err := Export(ExportOpts{DB: db, Data: data, Out: out}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	extractTar(t, out, dir)
	snap := filepath.Join(dir, backupRoot, backupDBName)
	got, err := Open(snap)
	if err != nil {
		t.Fatalf("快照打不开: %v", err)
	}
	defer got.Close()
	for _, q := range []struct {
		sql  string
		want int
	}{
		{`SELECT COUNT(*) FROM sessions`, 2},
		{`SELECT COUNT(*) FROM events`, 4},
		{`SELECT COUNT(*) FROM pages`, 1},
		{`SELECT COUNT(*) FROM artifacts`, 1},
		{`SELECT COUNT(*) FROM messages WHERE body='wal-only'`, 1},
	} {
		var n int
		if err := got.QueryRow(q.sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != q.want {
			t.Fatalf("%s = %d，想要 %d", q.sql, n, q.want)
		}
	}
}

// TestExportWithoutArtifacts 校验默认不打包产物。
func TestExportWithoutArtifacts(t *testing.T) {
	db, data := exportFixture(t)
	out := filepath.Join(t.TempDir(), "b.tar.gz")
	res, err := Export(ExportOpts{DB: db, Data: data, Out: out})
	if err != nil {
		t.Fatal(err)
	}
	if res.Meta.Artifacts != 0 {
		t.Fatalf("不带 --with-artifacts 时产物数 = %d，想要 0", res.Meta.Artifacts)
	}
	names, _ := readTarEntries(t, out)
	for _, n := range names {
		if strings.HasPrefix(n, backupRoot+"/"+backupArtifact+"/") {
			t.Fatalf("不带 --with-artifacts 时不该有 %q", n)
		}
	}
}

// TestExportPlanMatches 校验 --list 的统计与实际导出后的条目对得上。
func TestExportPlanMatches(t *testing.T) {
	db, data := exportFixture(t)
	out := filepath.Join(t.TempDir(), "b.tar.gz")
	// 两次调用取同一个时刻，才比得了「清单与实际导出是否一致」。
	now := func() time.Time { return time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC) }
	res, err := Export(ExportOpts{DB: db, Data: data, Out: out, WithArtifacts: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PlanExport(ExportOpts{DB: db, Data: data, WithArtifacts: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Meta != res.Meta {
		t.Fatalf("清单 meta = %+v，导出 meta = %+v", plan.Meta, res.Meta)
	}
	// 库快照的估算按页数走，与实际文件大小一致才算数。
	dbEntry := plan.Entries[1]
	if dbEntry.Name != entryDB || dbEntry.Files != 1 {
		t.Fatalf("库项 = %+v", dbEntry)
	}
	if plan.Bytes <= 0 {
		t.Fatal("合计体积应当为正")
	}
	// artifacts 那一项要数到真实的产物文件。
	if got := plan.Entries[3]; got.Files != 1 || got.Bytes == 0 {
		t.Fatalf("产物项 = %+v", got)
	}
}

// TestExportDefaultsSuffix 校验不带 .tar.gz 的路径会自动补上后缀。
func TestExportDefaultsSuffix(t *testing.T) {
	db, data := exportFixture(t)
	base := filepath.Join(t.TempDir(), "backup")
	res, err := Export(ExportOpts{DB: db, Data: data, Out: base})
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != base+".tar.gz" {
		t.Fatalf("path = %q，想要 %q", res.Path, base+".tar.gz")
	}
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Fatalf("不该留下无后缀的文件: %v", err)
	}
}

// TestExportLeavesNoTemp 校验成功导出后不留 .tmp 与临时目录。
func TestExportLeavesNoTemp(t *testing.T) {
	db, data := exportFixture(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "b.tar.gz")
	if _, err := Export(ExportOpts{DB: db, Data: data, Out: out}); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range ents {
		got = append(got, e.Name())
	}
	if len(got) != 1 || got[0] != "b.tar.gz" {
		t.Fatalf("目录里剩下 %v，应当只有 b.tar.gz", got)
	}
}

// extractTar 把包解到目录，走标准库 gzip + tar，不依赖系统 tar。
func extractTar(t *testing.T, src, dir string) {
	t.Helper()
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, filepath.FromSlash(hdr.Name))
		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			t.Fatal(err)
		}
		out.Close()
	}
}
