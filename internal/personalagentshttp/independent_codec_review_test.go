package personalagentshttp

import (
	"strings"
	"testing"
)

// Source autonomy.rs:415 EditMemoryReq.line is usize, whose typed Serde error
// names usize (not u64) even though both have the same Darwin64 value domain.
func TestReviewMemoryLineUsesSourceUsizeDiagnostic(t *testing.T) {
	f := httpFixtureNew(t)
	response := f.call(t, "POST", "/api/v1/personal-agents/"+f.agent.ID+"/memories/edit", `{"version":"v","line":1.5,"raw":"x"}`, f.token)
	expect(t, response, 422)
	if !strings.Contains(response.Body.String(), "expected usize") {
		t.Fatalf("source usize diagnostic missing: %s", response.Body.String())
	}
}
