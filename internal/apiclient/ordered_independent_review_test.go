package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"strings"
	"testing"
)

func TestReviewOrderedValueRowMoveKeepsObjectOrder(t *testing.T) {
	var v UpsertRequest
	if e := json.Unmarshal([]byte(`{"name":"n","method":"GET","url":"https://not-contacted.invalid","headers":[{"z":1,"a":2},{"a":3,"z":4}]}`), &v); e != nil {
		t.Fatal(e)
	}
	rows := v.Headers.([]any)
	rows[0], rows[1] = rows[1], rows[0]
	if got, want := requestValueText(v.Headers, v.valueOrder.headers), `[{"a":3,"z":4},{"z":1,"a":2}]`; got != want {
		t.Fatalf("moved objects lost source Value insertion order: %s want %s", got, want)
	}
}
func TestReviewStoredRequestRejectsMalformedValueColumns(t *testing.T) {
	for _, column := range []string{"headers_json", "query_json", "auth_json"} {
		for _, raw := range []string{`{broken`, `{"s":"\ud800"}`, `1e400`} {
			t.Run(column+raw, func(t *testing.T) {
				r := testRepo(t)
				ctx := context.Background()
				v, e := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "n", Method: "GET", URL: "https://not-contacted.invalid"})
				if e != nil {
					t.Fatal(e)
				}
				if _, e = r.store.Writer.Exec("UPDATE api_requests SET "+column+"=? WHERE id=?", raw, v.ID); e != nil {
					t.Fatal(e)
				}
				_, e = r.GetRequest(ctx, "w1", v.ID)
				var c core.Error
				if e == nil || !errors.As(e, &c) || c.Kind != core.Internal || !strings.Contains(e.Error(), "bad json column") {
					t.Fatalf("malformed %s returned %v; source returns Internal bad json column", column, e)
				}
			})
		}
	}
}
func TestReviewOrderedValuesNeverRestoreRemovedAuthMembers(t *testing.T) {
	var v UpsertRequest
	if e := json.Unmarshal([]byte(`{"name":"n","method":"GET","url":"https://not-contacted.invalid","auth":{"type":"bearer","token":"synthetic-review-only","nested":{"z":1,"a":2}},"headers":[{"z":1000000000000000.1,"a":1}]}`), &v); e != nil {
		t.Fatal(e)
	}
	a := v.Auth.(map[string]any)
	delete(a, "token")
	a["type"] = "none"
	a["nested"].(map[string]any)["z"] = json.Number("9")
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(b), "synthetic-review-only") || !strings.Contains(string(b), `"auth":{"type":"none","nested":{"z":9,"a":2}}`) {
		t.Fatal(string(b))
	}
	if got := requestValueText(v.Headers, v.valueOrder.headers); got != `[{"z":1000000000000000.0,"a":1}]` {
		t.Fatalf("source single Value float materialization changed: %s", got)
	}
	v.Auth = nil
	b, e = json.Marshal(v)
	if e != nil || !strings.Contains(string(b), `"auth":null`) {
		t.Fatal(string(b), e)
	}
}
