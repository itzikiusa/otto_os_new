package activityrepo

import (
	"context"
	"encoding/json"
	"otto/internal/activitymodel"
	"otto/internal/orderedjson"
	"testing"
)

func TestTrailMaterializedDetailRetainsSourceValueBitsAndOrder(t *testing.T) {
	r, s, ids := fixture(t)
	v, e := orderedjson.Decode([]byte(`{"z":8.016964310355091e-172,"a":1.0,"zero":-0.0,"u64":18446744073709551615}`))
	if e != nil {
		t.Fatal(e)
	}
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	detail := json.RawMessage(raw)
	row, e := r.AppendTrail(context.Background(), NewTrail{SessionID: ids["alice"], WorkspaceID: "w", Source: activitymodel.TrailSourceUser, Kind: activitymodel.TrailKindNote, Level: activitymodel.TrailLevelInfo, Summary: "source-captured", Detail: &detail})
	if e != nil {
		t.Fatal(e)
	}
	var stored string
	if e = s.Reader.QueryRow(`SELECT detail_json FROM agent_trail WHERE id=?`, row.ID).Scan(&stored); e != nil {
		t.Fatal(e)
	}
	if stored != string(raw) {
		t.Fatalf("materialized Value drift: got%s want%s", stored, raw)
	}
}

// Source row_to_trail parses persisted JSON into a new Value on every read.
func TestTrailRowMaterializesStoredSourceValueOnce(t *testing.T) {
	r, s, ids := fixture(t)
	detail := json.RawMessage(`{"seed":0}`)
	row, e := r.AppendTrail(context.Background(), NewTrail{SessionID: ids["alice"], WorkspaceID: "w", Source: activitymodel.TrailSourceUser, Kind: activitymodel.TrailKindNote, Level: activitymodel.TrailLevelInfo, Detail: &detail})
	if e != nil {
		t.Fatal(e)
	}
	original := `{"z":8.016964310355091e-172,"a":1.0,"zero":-0.0,"u64":18446744073709551615}`
	if _, e = s.Writer.Exec(`UPDATE agent_trail SET detail_json=? WHERE id=?`, original, row.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.GetTrail(context.Background(), row.ID)
	if e != nil {
		t.Fatal(e)
	}
	want := `{"z":8.016964310355092e-172,"a":1.0,"zero":-0.0,"u64":18446744073709551615}`
	if got.Detail == nil || string(*got.Detail) != want {
		t.Fatalf("source once row Value: got%s want%s", *got.Detail, want)
	}
}
