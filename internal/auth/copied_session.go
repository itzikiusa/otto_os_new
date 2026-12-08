//go:build darwin || linux

package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"syscall"

	"github.com/mattn/go-sqlite3"
	"otto/internal/chronotime"
)

type copiedSessionConnector struct {
	dsn    string
	driver *sqlite3.SQLiteDriver
}

func (c copiedSessionConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.driver.Open(c.dsn)
}
func (c copiedSessionConnector) Driver() driver.Driver { return c.driver }

// ValidateCopiedInteractiveSession reads only an already selected, inactive
// complete SQLite copy. The trusted caller supplies its pinned generation SHA;
// this function never creates auth rows, opens the state/migration engine,
// extends expiry, accesses native credentials or grants an HTTP AuthContext.
func ValidateCopiedInteractiveSession(ctx context.Context, path, expectedSHA, raw, user string) error {
	if ctx == nil || len(expectedSHA) != 64 || raw == "" || user == "" {
		return unauthorized()
	}
	if decoded, err := hex.DecodeString(expectedSHA); err != nil || hex.EncodeToString(decoded) != expectedSHA {
		return unauthorized()
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return unauthorized()
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || canonical != path {
		return unauthorized()
	}
	if err := copiedSessionNoSidecars(path); err != nil {
		return err
	}
	before, err := copiedSessionDigest(ctx, path)
	if err != nil || before != expectedSHA {
		return unauthorized()
	}
	uri := url.URL{Scheme: "file", Path: path}
	uri.RawQuery = url.Values{"mode": {"ro"}, "immutable": {"1"}, "_query_only": {"true"}, "_busy_timeout": {"5000"}}.Encode()
	sqlite := &sqlite3.SQLiteDriver{ConnectHook: func(conn *sqlite3.SQLiteConn) error {
		if _, err := conn.Exec("PRAGMA query_only=ON", nil); err != nil {
			return err
		}
		conn.RegisterAuthorizer(func(action int, _, _, _ string) int {
			if action == sqlite3.SQLITE_SELECT || action == sqlite3.SQLITE_READ {
				return sqlite3.SQLITE_OK
			}
			return sqlite3.SQLITE_DENY
		})
		return nil
	}}
	db := sql.OpenDB(copiedSessionConnector{dsn: uri.String(), driver: sqlite})
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	validation := validateInteractiveSession(ctx, db, raw, user, chronotime.Now())
	closeErr := db.Close()
	after, err := copiedSessionDigest(ctx, path)
	if closeErr != nil || err != nil || after != expectedSHA || copiedSessionNoSidecars(path) != nil {
		return unauthorized()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return validation
}

func copiedSessionNoSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			return unauthorized()
		}
	}
	return nil
}
func copiedSessionDigest(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", unauthorized()
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return "", unauthorized()
	}
	stat, ok := before.Sys().(*syscall.Stat_t)
	if !ok || !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 || stat.Uid != uint32(os.Getuid()) || stat.Nlink != 1 {
		return "", unauthorized()
	}
	hash := sha256.New()
	buffer := make([]byte, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := file.Read(buffer)
		if n > 0 {
			_, _ = hash.Write(buffer[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", unauthorized()
		}
	}
	after, err := file.Stat()
	named, nameErr := os.Lstat(path)
	if err != nil || nameErr != nil || !os.SameFile(before, after) || !os.SameFile(before, named) || before.Mode() != after.Mode() || before.Mode() != named.Mode() || before.Size() != after.Size() || before.Size() != named.Size() || !before.ModTime().Equal(after.ModTime()) || !before.ModTime().Equal(named.ModTime()) {
		return "", unauthorized()
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
