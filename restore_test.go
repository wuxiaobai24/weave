package weave

import (
	"archive/tar"
	"compress/gzip"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestoreBackupRoundTrip(t *testing.T) {
	db, data := exportFixture(t)
	srv := &Server{DB: db, Data: data, Token: "s3cret"}
	if code, body := ingestDo(t, srv, ingestReq(t, "m1", "pi", srcPath, 0, int64(len(piBlockA)), piBlockA)); code != http.StatusOK {
		t.Fatalf("ingest = %d %v", code, body)
	}
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	if _, err := Export(ExportOpts{DB: db, Data: data, Out: archive, WithRaw: true, WithArtifacts: true}); err != nil {
		t.Fatal(err)
	}
	checked, err := Restore(RestoreOpts{Archive: archive, CheckOnly: true})
	if err != nil || checked.Path != "" || checked.Meta.Sessions != 3 || checked.Meta.RawFiles != 1 {
		t.Fatalf("check = %+v, %v", checked, err)
	}
	dest := filepath.Join(t.TempDir(), "new-data")
	res, err := Restore(RestoreOpts{Archive: archive, Data: dest})
	if err != nil || res.Path != dest {
		t.Fatalf("restore = %+v, %v", res, err)
	}
	restored, err := Open(DbPath(dest))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	hits, err := Search(restored, SearchOpts{Query: "采集链路连通性检查", Limit: 1})
	if err != nil || len(hits) != 1 || hits[0].Path != RawPath(dest, "m1", "pi", srcPath) {
		t.Fatalf("restored search = %+v, %v", hits, err)
	}
	if raw, err := os.ReadFile(hits[0].Path); err != nil || string(raw) != piBlockA {
		t.Fatalf("restored raw = %q, %v", raw, err)
	}
	if history, err := wikiFileHistory(WikiDir(dest), "topics/x.md"); err != nil || len(history) == 0 {
		t.Fatalf("restored Wiki history = %+v, %v", history, err)
	}
	artifacts := &ArtifactStore{DB: restored, Data: dest}
	list, err := artifacts.List(t.Context(), 0, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("restored artifacts = %+v, %v", list, err)
	}
	if contents, err := os.ReadFile(artifacts.FilePath(list[0])); err != nil || string(contents) != "产物内容\n" {
		t.Fatalf("restored artifact = %q, %v", contents, err)
	}
	ix := &Indexer{DB: restored, Home: t.TempDir(), Data: dest, Force: true}
	if st, err := ix.Index(); err != nil || st.Indexed != 1 || st.Events != 1 {
		t.Fatalf("index restored data directory = %+v, %v", st, err)
	}
	if _, err := Restore(RestoreOpts{Archive: archive, Data: dest}); err == nil {
		t.Fatal("restore accepted an existing directory")
	}
}

func TestRestoreRejectsTruncatedArchive(t *testing.T) {
	db, data := exportFixture(t)
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	if _, err := Export(ExportOpts{DB: db, Data: data, Out: archive}); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(RestoreOpts{Archive: archive, CheckOnly: true}); err != nil {
		t.Fatalf("backup without raw/artifacts: %v", err)
	}
	info, err := os.Stat(archive)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(archive, info.Size()-4); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	dest := filepath.Join(parent, "restore")
	if _, err := Restore(RestoreOpts{Archive: archive, Data: dest}); err == nil {
		t.Fatal("restore accepted a truncated archive")
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 0 {
		t.Fatalf("restore left files on failure: %v, %v", entries, err)
	}
}

func TestRestoreRejectsArchiveLinks(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "link.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: backupRoot + "/wiki/link", Typeflag: tar.TypeSymlink, Linkname: "page.md"}); err != nil {
		t.Fatal(err)
	}
	for _, close := range []func() error{tw.Close, gz.Close, f.Close} {
		if err := close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Restore(RestoreOpts{Archive: archive, CheckOnly: true}); err == nil || !strings.Contains(err.Error(), "wiki/link") {
		t.Fatalf("restore rejected archive for wrong reason: %v", err)
	}
}
