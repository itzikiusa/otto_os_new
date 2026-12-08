package proofhttp

import (
	"strings"
	"testing"
)

func TestSourceProofQueryExtractorOrderDuplicatesAndNumbers(t *testing.T) {
	f := actualHTTPFixture(t)
	for _, tc := range []struct{ path, want string }{
		{"/workspaces/ws/proof-packs?status=a&status=b", "duplicate field `status`"},
		{"/workspaces/ws/proof-packs?limit=x&limit=2", "limit: invalid digit found in string"},
		{"/workspaces/ws/proof-packs?limit=2&limit=x", "duplicate field `limit`"},
		{"/workspaces/other/proof-packs?limit=", "limit: cannot parse integer from empty string"},
		{"/workspaces/ws/proof-packs?limit=4294967296", "limit: number too large to fit in target type"},
		{"/workspaces/ws/proof-packs?include_archived=TRUE", "include_archived: provided string was not `true` or `false`"},
		{"/workspaces/other/proof-summary?work_items=a&work_items=b", "duplicate field `work_items`"},
		{"/proof-packs/absent/report?format=html&format=md", "duplicate field `format`"},
	} {
		w := f.request(t, "editor", "GET", "/api/v1"+tc.path, "")
		if w.Code != 400 || w.Body.String() != "Failed to deserialize query string: "+tc.want {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
	w := f.request(t, "editor", "POST", "/api/v1/proof-packs/absent/media?title=x&title=y", "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "duplicate field `title`") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, q := range []string{"limit=%2B2", "status=%QQ", "status=%FF", "status=a;b", "unknown=a&unknown=b"} {
		w = f.request(t, "viewer", "GET", "/api/v1/workspaces/ws/proof-packs?"+q, "")
		if w.Code != 200 {
			t.Fatal(q, w.Code, w.Body.String())
		}
	}
}
