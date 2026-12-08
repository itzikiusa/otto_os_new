package adoption

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	sqlite3 "github.com/mattn/go-sqlite3"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

func idbCaptureOpenSQLite(ctx context.Context, path string, readOnly bool) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path}
	query := url.Values{"_busy_timeout": {"1000"}}
	if readOnly {
		query.Set("mode", "ro")
		query.Set("_query_only", "1")
	}
	u.RawQuery = query.Encode()
	db, e := sql.Open("sqlite3", u.String())
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	if e = db.PingContext(ctx); e != nil {
		db.Close()
		return nil, e
	}
	return db, nil
}
func (c indexedDBCapturer) backup(ctx context.Context, source, target string) error {
	incoming, e := c.open(ctx, source, true)
	if e != nil {
		return e
	}
	defer incoming.Close()
	f, e := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	outgoing, e := c.open(ctx, target, false)
	if e != nil {
		return e
	}
	defer outgoing.Close()
	src, e := incoming.Conn(ctx)
	if e != nil {
		return e
	}
	defer src.Close()
	dst, e := outgoing.Conn(ctx)
	if e != nil {
		return e
	}
	defer dst.Close()
	e = src.Raw(func(s any) error {
		return dst.Raw(func(d any) (resultErr error) {
			sourceConn, ok := s.(*sqlite3.SQLiteConn)
			if !ok {
				return idbCaptureFailure("private_sqlite_driver")
			}
			targetConn, ok := d.(*sqlite3.SQLiteConn)
			if !ok {
				return idbCaptureFailure("private_sqlite_driver")
			}
			backup, e := targetConn.Backup("main", sourceConn, "main")
			if e != nil {
				return e
			}
			defer func() { resultErr = errors.Join(resultErr, backup.Close()) }()
			previous := -1
			for {
				if e := ctx.Err(); e != nil {
					return e
				}
				done, e := backup.Step(128)
				if e != nil {
					return e
				}
				if done {
					return nil
				}
				remaining := backup.Remaining()
				if remaining == previous {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(10 * time.Millisecond):
					}
				}
				previous = remaining
			}
		})
	})
	if e != nil {
		return e
	}
	// Release the dedicated connection before using database/sql's sole slot.
	if e = dst.Close(); e != nil {
		return e
	}
	var mode string
	if e = outgoing.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode); e != nil {
		return e
	}
	if mode != "delete" {
		return idbCaptureFailure("private_backup_not_normalized")
	}
	return nil
}
func idbCaptureText(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case int64:
		return strconv.FormatInt(v, 10), true
	default:
		return "", false
	}
}
func (c indexedDBCapturer) metadata(ctx context.Context, path, expected, endian string) ([]string, uint64, error) {
	db, e := c.open(ctx, path, true)
	if e != nil {
		return nil, 0, e
	}
	defer db.Close()
	rows, e := db.QueryContext(ctx, "SELECT key,value FROM IDBDatabaseInfo WHERE key IN ('MetadataVersion','DatabaseName','DatabaseVersion')")
	if e != nil {
		return nil, 0, e
	}
	info := map[string]any{}
	for rows.Next() {
		var key string
		var value any
		if e = rows.Scan(&key, &value); e != nil {
			rows.Close()
			return nil, 0, e
		}
		if _, exists := info[key]; exists {
			rows.Close()
			return nil, 0, idbCaptureFailure("duplicate_identity_metadata")
		}
		info[key] = value
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, 0, e
	}
	if len(info) != 3 {
		return nil, 0, idbCaptureFailure("identity_metadata_missing")
	}
	version, ok := idbCaptureText(info["MetadataVersion"])
	if !ok || (version != "1" && version != "2") {
		return nil, 0, idbCaptureFailure("unsupported_metadata_version")
	}
	nameOK := false
	if version == "1" {
		name, ok := info["DatabaseName"].(string)
		nameOK = ok && name == expected
	} else {
		raw, ok := info["DatabaseName"].([]byte)
		var want []byte
		for _, r := range expected {
			if endian == "little" {
				want = append(want, byte(r), 0)
			} else {
				want = append(want, 0, byte(r))
			}
		}
		nameOK = ok && bytes.Equal(raw, want)
	}
	if !nameOK {
		return nil, 0, idbCaptureFailure("selected_database_name_mismatch")
	}
	rawVersion, ok := idbCaptureText(info["DatabaseVersion"])
	if !ok || rawVersion == "" || strings.IndexFunc(rawVersion, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return nil, 0, idbCaptureFailure("invalid_database_version")
	}
	databaseVersion, e := strconv.ParseUint(rawVersion, 10, 64)
	if e != nil || databaseVersion == 0 || expected == "otto-clip-history" && databaseVersion != 1 {
		return nil, 0, idbCaptureFailure("invalid_database_version")
	}
	rows, e = db.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE type='table'")
	if e != nil {
		return nil, 0, e
	}
	tables := map[string]bool{}
	for rows.Next() {
		var name string
		if e = rows.Scan(&name); e != nil {
			rows.Close()
			return nil, 0, e
		}
		tables[name] = true
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, 0, e
	}
	for _, name := range []string{"BlobFiles", "BlobRecords", "Records", "ObjectStoreInfo"} {
		if !tables[name] {
			return nil, 0, idbCaptureFailure("unsupported_IDB_schema")
		}
	}
	if tables["FileSystemHandleRecords"] {
		var count int64
		if e = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM FileSystemHandleRecords").Scan(&count); e != nil {
			return nil, 0, e
		}
		if count != 0 {
			return nil, 0, idbCaptureFailure("filesystem_handles_unsupported")
		}
	}
	rows, e = db.QueryContext(ctx, "SELECT fileName FROM BlobFiles")
	if e != nil {
		return nil, 0, e
	}
	files := []string{}
	seen := map[string]bool{}
	for rows.Next() {
		var name string
		if e = rows.Scan(&name); e != nil {
			rows.Close()
			return nil, 0, e
		}
		if !idbCaptureBlob.MatchString(name) || seen[name] {
			rows.Close()
			return nil, 0, idbCaptureFailure("unsafe_or_duplicate_blob_reference")
		}
		seen[name] = true
		files = append(files, name)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, 0, e
	}
	var missing int64
	if e = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM BlobRecords WHERE blobURL NOT IN (SELECT blobURL FROM BlobFiles)").Scan(&missing); e != nil {
		return nil, 0, e
	}
	if missing != 0 {
		return nil, 0, idbCaptureFailure("missing_blob_association")
	}
	sort.Strings(files)
	return files, databaseVersion, nil
}
