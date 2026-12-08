package settings

import (
	"context"
	"strings"
	"testing"

	"otto/internal/core"
)

func TestStoredSettingsRequireSourceSerdeValueWithoutChangingRawBytes(t *testing.T) {
	repo, store := fixture(t)
	ctx := context.Background()
	for _, value := range []string{`1e400`, `"\ud800"`, strings.Repeat("[", 129) + strings.Repeat("]", 129)} {
		if _, err := store.Writer.ExecContext(ctx, `INSERT OR REPLACE INTO settings(key,value_json) VALUES('source-value-review',?)`, value); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.Get(ctx, "source-value-review"); err == nil {
			t.Fatal("persisted invalid source Value accepted")
		} else if status, _ := core.AsProblem(err); status != 500 {
			t.Fatal("stored corruption did not map to Internal")
		}
	}
	// Duplicate collapse belongs to callers materializing Value. This raw repo
	// boundary validates without normalizing whitespace, keys or number tokens.
	want := ` {"z":1,"z":2,"a":18446744073709551615} `
	if _, err := store.Writer.ExecContext(ctx, `UPDATE settings SET value_json=? WHERE key='source-value-review'`, want); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, "source-value-review")
	if err != nil || string(got) != want {
		t.Fatal("raw setting changed", err)
	}
}
