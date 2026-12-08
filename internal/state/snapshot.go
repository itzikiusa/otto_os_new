package state

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func snapshotBeforeMigrations(ctx context.Context, d *sql.DB, path string, ms []migration) {
	if e := snapshot(ctx, d, path, ms); e != nil {
		slog.Error("migration snapshot failed; migrating WITHOUT snapshot", "error", e)
	}
}
func snapshot(ctx context.Context, d *sql.DB, path string, ms []migration) error {
	dir := filepath.Join(filepath.Dir(path), "backups")
	base := filepath.Base(path)
	prefix := base + ".pre-"
	entries, _ := os.ReadDir(dir)
	for _, f := range entries {
		if !f.IsDir() && strings.HasPrefix(f.Name(), prefix) && strings.HasSuffix(f.Name(), ".partial") {
			if e := os.Remove(filepath.Join(dir, f.Name())); e != nil {
				slog.Warn("remove interrupted migration snapshot", "error", e)
			}
		}
	}
	if st, e := os.Stat(dir); e == nil && st.IsDir() {
		if e = os.Chmod(dir, 0700); e != nil {
			return e
		}
	}
	exists, e := tableExists(ctx, d, "_sqlx_migrations")
	if e != nil || !exists {
		return e
	}
	rows, e := d.QueryContext(ctx, "SELECT version FROM _sqlx_migrations WHERE success=1")
	if e != nil {
		return e
	}
	applied := map[int64]bool{}
	var last int64
	for rows.Next() {
		var v int64
		if e = rows.Scan(&v); e != nil {
			rows.Close()
			return e
		}
		applied[v] = true
		if v > last {
			last = v
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	if len(applied) == 0 {
		return nil
	}
	pending := false
	for _, m := range ms {
		if !applied[m.version] {
			pending = true
			break
		}
	}
	if !pending {
		return nil
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	if e = os.Chmod(dir, 0700); e != nil {
		return e
	}
	target := filepath.Join(dir, fmt.Sprintf("%s.pre-%d-%s", base, last, time.Now().UTC().Format("20060102T150405Z")))
	partial := target + ".partial"
	if _, e = os.Stat(target); e == nil {
		return fmt.Errorf("snapshot target already exists: %s", target)
	}
	if _, e = d.ExecContext(ctx, "VACUUM INTO ?", partial); e != nil {
		_ = os.Remove(partial)
		return e
	}
	if e = os.Chmod(partial, 0600); e != nil {
		_ = os.Remove(partial)
		return e
	}
	if e = os.Rename(partial, target); e != nil {
		_ = os.Remove(partial)
		return e
	}
	slog.Info("saved database before migrations", "path", target)
	entries, e = os.ReadDir(dir)
	if e != nil {
		return e
	}
	names := []string{}
	for _, f := range entries {
		if !f.IsDir() && validSnapshotName(base, f.Name()) {
			names = append(names, f.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool { return names[i][len(names[i])-16:] > names[j][len(names[j])-16:] })
	for i := 3; i < len(names); i++ {
		if e = os.Remove(filepath.Join(dir, names[i])); e != nil {
			slog.Warn("prune migration snapshot", "error", e)
		}
	}
	return nil
}
func validSnapshotName(base, name string) bool {
	rest, ok := strings.CutPrefix(name, base+".pre-")
	if !ok {
		return false
	}
	i := strings.LastIndexByte(rest, '-')
	if i < 0 {
		return false
	}
	if _, e := strconv.ParseInt(rest[:i], 10, 64); e != nil {
		return false
	}
	stamp := rest[i+1:]
	return len(stamp) == 16 && stamp[8] == 'T' && stamp[15] == 'Z'
}
