package sharemanagement

import (
	"context"
	"fmt"
	"os"
	"testing"

	"otto/internal/state"
	"otto/internal/state/testfixture"
)

// Only feature fixture consumers use the existing immutable migration template.
// Every clone is reopened by production state.Open and owns its DB/WAL/rows.
// Capture package temporary authority before an individual test changes TMPDIR.
var shareFeatureFixtures = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := shareFeatureFixtures.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned share feature template:", err)
		code = 1
	}
	os.Exit(code)
}
func shareFeatureStore(t *testing.T) *state.Store {
	t.Helper()
	store, err := shareFeatureFixtures.Clone(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}
