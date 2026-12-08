package vault

import (
	"fmt"
	"os"
	"otto/internal/state/testfixture"
	"testing"
)

// Capture temporary-directory authority before any test changes HOME/TMPDIR.
// Each feature fixture still owns a unique production-opened Store and WAL;
// only the immutable, production-initialized pristine schema is shared.
var sealedPool = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := sealedPool.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned feature template:", err)
		code = 1
	}
	os.Exit(code)
}
