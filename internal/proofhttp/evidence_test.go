package proofhttp

import (
	"encoding/json"
	"testing"
)

func TestActualProofHTTPAPIDBAndKafkaEvidenceStatuses(t *testing.T) {
	f := actualHTTPFixture(t)
	id := newHTTPPack(t, f, "manual", "evidence")
	base := "/api/v1/proof-packs/" + id
	cases := []struct{ kind, body, status string }{{"api", `{"title":"HTTP","method":"get","url":"https://example.invalid","status":200}`, "passed"}, {"db", `{"title":"Read","columns":["id"],"row_count":0,"error":""}`, "failed"}, {"kafka", `{"title":"Topic","topic":"synthetic","message_count":0}`, "info"}}
	for _, tc := range cases {
		w := f.request(t, "editor", "POST", base+"/evidence/"+tc.kind, tc.body)
		if w.Code != 200 {
			t.Fatal(tc.kind, w.Code, w.Body.String())
		}
	}
	w := f.request(t, "viewer", "GET", base, "")
	var detail DetailResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &detail) != nil || len(detail.Artifacts) != 3 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range cases {
		found := false
		for _, artifact := range detail.Artifacts {
			if string(artifact.Kind) == tc.kind {
				found = string(artifact.Status) == tc.status
			}
		}
		if !found {
			t.Fatal("status mismatch", tc.kind, detail.Artifacts)
		}
	}
	w = f.request(t, "editor", "POST", base+"/evidence/api", `{"title":"Bad","method":"get","url":"x","status":65536}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "editor", "POST", base+"/evidence/db", `{"title":"Bad","columns":[null]}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
}
