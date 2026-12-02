package weave

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// RestoreOpts describes a backup check or a restore into a new data directory.
type RestoreOpts struct {
	Archive   string
	Data      string
	CheckOnly bool
}

type RestoreResult struct {
	Path string     `json:"path,omitempty"`
	Meta BackupMeta `json:"meta"`
}

// Restore validates a backup in a temporary directory before publishing it.
func Restore(o RestoreOpts) (RestoreResult, error) {
	var res RestoreResult
	var dest, parent string
	if !o.CheckOnly {
		if o.Data == "" {
			return res, errors.New("恢复需要指定一个新目录 --data")
		}
		var err error
		dest, err = filepath.Abs(o.Data)
		if err != nil {
			return res, err
		}
		if _, err := os.Lstat(dest); err == nil {
			return res, fmt.Errorf("恢复目录已存在: %s", dest)
		} else if !os.IsNotExist(err) {
			return res, err
		}
		parent = filepath.Dir(dest)
	}
	f, err := os.Open(o.Archive)
	if err != nil {
		return res, err
	}
	defer f.Close()
	if parent != "" {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return res, err
		}
	}
	stage, err := os.MkdirTemp(parent, ".weave-restore-*")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(stage)
	if err := unpackBackup(f, stage); err != nil {
		return res, fmt.Errorf("读取备份: %w", err)
	}
	meta, err := validateBackup(stage, dest)
	if err != nil {
		return res, err
	}
	if !o.CheckOnly {
		// Claim the destination, then atomically replace our empty directory.
		// os.Rename rejects an existing directory even when it is empty.
		if err := os.Mkdir(dest, 0o700); err != nil {
			return res, err
		}
		if err := syscall.Rename(stage, dest); err != nil {
			return res, errors.Join(err, os.Remove(dest))
		}
	}
	return RestoreResult{Path: dest, Meta: meta}, nil
}

func unpackBackup(src io.Reader, stage string) error {
	gz, err := gzip.NewReader(src)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	seen := make(map[string]bool)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		if name == backupRoot && h.Typeflag == tar.TypeDir {
			continue
		}
		rel, ok := strings.CutPrefix(name, backupRoot+"/")
		local, err := filepath.Localize(rel)
		if !ok || err != nil || seen[local] || !validBackupEntry(rel, h.Typeflag) {
			return fmt.Errorf("无效的备份条目 %q", h.Name)
		}
		seen[local] = true
		if err := unpackBackupEntry(tr, h, filepath.Join(stage, local)); err != nil {
			return fmt.Errorf("解包 %q: %w", h.Name, err)
		}
	}
	if !seen[backupDBName] || !seen[backupMetaName] {
		return errors.New("备份缺少 weave.db 或 meta.json")
	}
	// Read the gzip footer so checksum errors surface after the tar end marker.
	_, err = io.Copy(io.Discard, gz)
	return err
}

func validBackupEntry(rel string, kind byte) bool {
	regular := kind == tar.TypeReg
	top, _, nested := strings.Cut(rel, "/")
	switch top {
	case backupDBName, backupMetaName:
		return !nested && regular
	case backupWikiDir, backupArtifact, backupRawDir:
		return kind == tar.TypeDir || (nested && regular)
	default:
		return false
	}
}

func unpackBackupEntry(src io.Reader, h *tar.Header, dst string) error {
	if h.Typeflag == tar.TypeDir {
		return os.MkdirAll(dst, 0o700)
	}
	if h.Name == backupRoot+"/"+backupMetaName && h.Size > 1<<20 {
		return errors.New("meta.json exceeds 1 MiB")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, src)
	return errors.Join(err, f.Close())
}

func openBackupDB(filename, mode string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(filename), RawQuery: "mode=" + mode}
	return sql.Open("sqlite", u.String())
}

func validateBackup(stage, dest string) (meta BackupMeta, err error) {
	body, err := os.ReadFile(filepath.Join(stage, backupMetaName))
	if err != nil {
		return meta, err
	}
	if err := json.Unmarshal(body, &meta); err != nil {
		return meta, fmt.Errorf("无效的 meta.json: %w", err)
	}
	if meta.Version == "" || meta.At == "" {
		return meta, errors.New("meta.json 缺少 version 或 at")
	}
	mode := "ro"
	if dest != "" && meta.RawRoot != "" {
		mode = "rw"
	}
	db, err := openBackupDB(filepath.Join(stage, backupDBName), mode)
	if err != nil {
		return meta, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var check string
	if err := db.QueryRow(`PRAGMA quick_check`).Scan(&check); err != nil {
		return meta, fmt.Errorf("检查 SQLite 快照: %w", err)
	}
	if check != "ok" {
		return meta, fmt.Errorf("SQLite 快照完整性检查失败: %s", check)
	}
	// Older exporters counted sessions on the live database after taking the snapshot.
	meta.Events, meta.Sessions, err = Count(db)
	if err != nil {
		return meta, fmt.Errorf("读取备份会话: %w", err)
	}
	if mode == "rw" {
		err = relocateBackupRawPaths(db, meta.RawRoot, stage, dest)
	}
	return meta, err
}

func relocateBackupRawPaths(db *sql.DB, oldRoot, stage, dest string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, src_path FROM sessions WHERE src_path IS NOT NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	paths := make(map[int64]string)
	for rows.Next() {
		var id int64
		var src string
		if err := rows.Scan(&id, &src); err != nil {
			return err
		}
		rel, err := filepath.Rel(oldRoot, src)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			continue
		}
		info, err := os.Stat(filepath.Join(stage, backupRawDir, rel))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			paths[id] = rel
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for id, rel := range paths {
		if _, err := tx.Exec(`UPDATE sessions SET src_path=? WHERE id=?`, filepath.Join(dest, backupRawDir, rel), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
