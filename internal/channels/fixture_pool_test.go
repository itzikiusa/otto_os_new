package channels

import (
	"fmt"
	"os"
	"otto/internal/state/testfixture"
	"testing"
)

// Only bridge feature fixtures borrow this lazy, pristine template. Every
// caller owns a separate clone reopened through production state.Open; live
// stores, WAL handles and rows are never shared. The package owns the template
// until every test and its bridge/store cleanup has completed.
var channelFeatureFixtures = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := channelFeatureFixtures.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned channel feature template:", err)
		code = 1
	}
	os.Exit(code)
}
