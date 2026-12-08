package swarmrepo

import (
	"context"
	"encoding/json"
	"testing"
)

func TestTrustedSwarmConfigKeepsMaterializedBitsKindsAndOrder(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	s := activeSourceSwarm(t, r)
	projection := json.RawMessage(`{"z":1.0,"n":8.016964310355092e-172,"u":18446744073709551615,"negative":-0.0}`)
	limit := int64(7)
	_, e := r.UpdateSwarmMaterializedConfig(ctx, s.ID, SwarmPatch{Name: ptr("renamed"), Config: &projection, MaxTotalRuns: ptr(&limit)})
	sourceOK(t, e)
	var raw, name string
	var storedLimit int64
	sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT config_json,name,max_total_runs FROM swarms WHERE id=?", s.ID).Scan(&raw, &name, &storedLimit))
	sourceEq(t, raw, string(projection))
	sourceEq(t, name, "renamed")
	sourceEq(t, storedLimit, int64(7))
	// The original API retains fresh-input semantics; selecting the trusted entry
	// is explicit at the caller that already owns a source Value projection.
	_, e = r.UpdateSwarm(ctx, s.ID, SwarmPatch{Config: &projection})
	sourceOK(t, e)
	sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT config_json FROM swarms WHERE id=?", s.ID).Scan(&raw))
	sourceEq(t, raw, `{"z":1.0,"n":8.016964310355093e-172,"u":18446744073709551615,"negative":-0.0}`)
}
func TestTrustedSwarmConfigRejectsMalformedBeforeOtherFieldsWrite(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	s := activeSourceSwarm(t, r)
	bad := json.RawMessage(`{"n":1e400}`)
	if _, e := r.UpdateSwarmMaterializedConfig(ctx, s.ID, SwarmPatch{Name: ptr("must not land"), Config: &bad}); e == nil {
		t.Fatal("malformed projection accepted")
	}
	after, e := r.GetSwarm(ctx, s.ID)
	sourceOK(t, e)
	sourceEq(t, after.Name, s.Name)
}
