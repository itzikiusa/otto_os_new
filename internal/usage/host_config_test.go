package usage

import (
	"context"
	"database/sql"
	"otto/internal/settings"
	"reflect"
	"strings"
	"testing"
)

func TestSourceHostConfigStartupErrorsAndWholeDefaults(t *testing.T) {
	_, store := hostSessions(t)
	repo := settings.New(store)
	ctx := context.Background()
	cfg, err := LoadHostConfig(ctx, repo)
	if err != nil || !reflect.DeepEqual(cfg, DefaultConfig()) {
		t.Fatal(cfg, err)
	}
	for _, raw := range []string{`{}`, `null`, `"bad"`} {
		if err = repo.Put(ctx, "usage", []byte(raw)); err != nil {
			t.Fatal(err)
		}
		cfg, err = LoadHostConfig(ctx, repo)
		if err != nil || !reflect.DeepEqual(cfg, DefaultConfig()) {
			t.Fatal(raw, cfg, err)
		}
	}
	if err = repo.Put(ctx, "usage", []byte(`{"enabled":false,"retention_days":7,"metrics_interval_secs":9}`)); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadHostConfig(ctx, repo)
	if err != nil || cfg.Enabled || cfg.RetentionDays != 7 || cfg.MetricsIntervalSecs != 9 {
		t.Fatal(cfg, err)
	}
	for _, raw := range []string{`{bad`, `"\ud800"`} {
		if err = store.WithWrite(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE settings SET value_json=? WHERE key='usage'", raw)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err = LoadHostConfig(ctx, repo); err == nil || !strings.Contains(err.Error(), "read usage setting") {
			t.Fatal("startup silently defaulted stored corruption", raw, err)
		}
	}
}
