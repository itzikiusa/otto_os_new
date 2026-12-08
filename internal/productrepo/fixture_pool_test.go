package productrepo

import (
	"fmt"
	"os"
	"otto/internal/state/testfixture"
	"testing"
)

// Only feature tests use this lazy pristine template; each clone has its own
// production-opened store, WAL and rows. TestMain releases the template last.
var featureTemplate = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := featureTemplate.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned feature template:", err)
		code = 1
	}
	os.Exit(code)
}
