// Capture-only fixture preparation. This is not a production ottod command and
// never composes a daemon, Usage engine, native runtime or provider.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/usage"
)

type initialization struct {
	Schema       int   `json:"schema"`
	UsageEnabled bool  `json:"usage_enabled"`
	Users        int64 `json:"users"`
	Workspaces   int64 `json:"workspaces"`
	Migrations   int64 `json:"migrations"`
	StateClosed  bool  `json:"state_closed"`
}

// initialize has no default/environment path. Atomic directory creation refuses
// an existing data path before state.Open can inspect or mutate a database.
func initialize(ctx context.Context, dir string) (out initialization, err error) {
	if ctx == nil {
		return out, errors.New("explicit initializer lifetime required")
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || filepath.Base(dir) != "data" {
		return out, errors.New("explicit absolute fresh capture data path required")
	}
	parent := filepath.Dir(dir)
	if !strings.HasPrefix(filepath.Base(parent), "otto-feature-capture-") {
		return out, errors.New("data parent must be the generated private capture directory")
	}
	st, e := os.Lstat(parent)
	if e != nil {
		return out, fmt.Errorf("capture parent: %w", e)
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm() != 0700 {
		return out, errors.New("capture parent must be a real private0700 directory")
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return out, fmt.Errorf("refuse nonfresh capture data path: %w", err)
	}
	store, e := state.Open(ctx, filepath.Join(dir, "otto.db"))
	if e != nil {
		return out, e
	}
	closed := false
	defer func() {
		if !closed {
			err = errors.Join(err, store.Close())
		}
	}()
	raw := json.RawMessage(`{"enabled":false,"retention_days":180,"metrics_interval_secs":60,"clickhouse_path":null}`)
	repo := settings.New(store)
	if err = repo.Put(ctx, "usage", raw); err != nil {
		return out, err
	}
	actual, e := usage.LoadHostConfig(ctx, repo)
	if e != nil {
		return out, e
	}
	if actual.Enabled || actual.RetentionDays != 180 || actual.MetricsIntervalSecs != 60 || actual.ClickHousePath != nil {
		return out, errors.New("actual usage settings did not retain disabled configuration")
	}
	if err = store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&out.Users); err != nil {
		return out, err
	}
	if err = store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM workspaces").Scan(&out.Workspaces); err != nil {
		return out, err
	}
	if err = store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM _sqlx_migrations WHERE success=1").Scan(&out.Migrations); err != nil {
		return out, err
	}
	if out.Users != 0 || out.Workspaces != 0 || out.Migrations < 1 {
		return out, errors.New("capture state is not a fresh migrated empty profile")
	}
	err = store.Close()
	closed = true
	if err != nil {
		return out, err
	}
	out.Schema = 1
	out.UsageEnabled = actual.Enabled
	out.StateClosed = true
	return out, nil
}
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("feature-capture-init", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("data-dir", "", "explicit new data directory under generated private capture root")
	if e := flags.Parse(args); e != nil {
		return 2
	}
	if flags.NArg() != 0 || *dir == "" {
		fmt.Fprintln(stderr, "explicit --data-dir is required; no environment fallback")
		return 2
	}
	out, e := initialize(ctx, *dir)
	if e != nil {
		fmt.Fprintln(stderr, "feature capture initialization:", e)
		return 1
	}
	if e = json.NewEncoder(stdout).Encode(out); e != nil {
		fmt.Fprintln(stderr, "encode initialization report:", e)
		return 1
	}
	return 0
}
func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}
