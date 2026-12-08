package swarmhttp

import (
	"strings"
	"testing"
)

func TestSwarmRunsQueryValidatesEachKnownFieldInSourceOrder(t *testing.T) {
	w := httpFixture(t)
	path := "/api/v1/workspaces/" + w.workspace.ID + "/swarm/runs?"
	for _, tc := range []struct{ query, message string }{{"lite=maybe&lite=true", "lite: provided string was not `true` or `false`"}, {"lite=true&lite=false", "duplicate field `lite`"}, {"unknown=1&unknown=2&lite=1", "lite: provided string was not `true` or `false`"}} {
		out := w.request(t, "GET", path+tc.query, "", w.root)
		if out.Code != 400 || !strings.Contains(out.Body.String(), tc.message) {
			t.Fatal(tc.query, out.Code, out.Body.String())
		}
	}
}
