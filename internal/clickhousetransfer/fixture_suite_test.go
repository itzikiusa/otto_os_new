package clickhousetransfer

import (
	"fmt"
	"os"
	"testing"

	"otto/internal/state/testfixture"
)

// Share only an immutable, pristine migration template. Each transfer fixture
// owns its separately production-opened clone, seeded rows, handles and cleanup.
// Capture temporary-directory authority before individual tests override it.
var transferFeatureFixtures = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := transferFeatureFixtures.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned ClickHouse transfer feature template:", err)
		code = 1
	}
	os.Exit(code)
}
