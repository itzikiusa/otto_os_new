package proofhttp

import (
	"strings"
	"testing"
)

func TestProofHTTPCINeverInventsMissingRepoOrPR(t *testing.T) {
	f := actualHTTPFixture(t)
	id := newHTTPPack(t, f, "manual", "ci")
	path := "/api/v1/proof-packs/" + id + "/ci-refresh"
	for _, tc := range []struct {
		body, message string
		status        int
	}{{`{}`, "no repo linked", 400}, {`{"repo_id":"missing"}`, "no PR number linked", 400}, {`{"repo_id":"missing","pr_number":7}`, "not found", 404}} {
		w := f.request(t, "editor", "POST", path, tc.body)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.message) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
