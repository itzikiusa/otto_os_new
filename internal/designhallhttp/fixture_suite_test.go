package designhallhttp

import (
	"context"
	"fmt"
	"os"
	"testing"

	"otto/internal/state"
	"otto/internal/state/testfixture"
)

// Reuse the existing sealed migration template for this test binary only.
// Capture temporary-directory authority before per-test environment overrides;
// clones own their database, WAL and rows and reopen through state.Open.
var designHTTPFeatureFixtures = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := designHTTPFeatureFixtures.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned designhallhttp feature template:", err)
		code = 1
	}
	os.Exit(code)
}
func designHTTPFeatureOpen(ctx context.Context, parent string) (*state.Store, error) {
	return designHTTPFeatureFixtures.Clone(ctx, parent)
}
