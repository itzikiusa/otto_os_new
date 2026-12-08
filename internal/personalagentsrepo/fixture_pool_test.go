package personalagentsrepo

import (
	"fmt"
	"os"
	"otto/internal/state/testfixture"
	"testing"
)

// Capture temp authority before tests; keep production migration setup lazy.
// Each clone retains distinct production-opened handles, WAL and mutable rows.
var featureTemplate = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := featureTemplate.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned feature template:", err)
		code = 1
	}
	os.Exit(code)
}
