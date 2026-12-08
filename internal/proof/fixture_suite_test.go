package proof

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
var proofFeatureFixtures = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := proofFeatureFixtures.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned proof feature template:", err)
		code = 1
	}
	os.Exit(code)
}
func proofFeatureOpen(ctx context.Context, parent string) (*state.Store, error) {
	return proofFeatureFixtures.Clone(ctx, parent)
}
