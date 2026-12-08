package daemon

import (
	"testing"
)

func TestFindingAgentsSourceProtectedMountMissing(t *testing.T) {
	f, _, _ := repoRulesPrivateFixture(t)
	for _, action := range []string{"fix", "verify", "regression-test"} {
		w := call(t, f.app.handler, "POST", "/api/v1/findings/source-missing/"+action, "", "", nil)
		if w.Code != 401 {
			t.Fatalf("%s: expected sourceprotected401, got%d", action, w.Code)
		}
	}
}
