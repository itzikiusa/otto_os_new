package adoption

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func selectedIDBFixture(t *testing.T) preparedFixture {
	t.Helper()
	f := fixture(t)
	raw, err := os.ReadFile(f.input.Envelope.Path)
	if err != nil {
		t.Fatal(err)
	}
	var envelope map[string]any
	if err = json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	snapshot := `{"version":1,"editor":{"version":1,"rows":[{"key16":[100],"text16":[55296],"scrollTop":12.5,"at":123}]},"clip":{"version":1,"entries":[]}}`
	selected := &IndexedDBBinding{SourceGeneration: f.input.Generation, SnapshotJSON: snapshot, SnapshotSHA256: digest([]byte("otto-continuity-indexeddb-v1\x00" + snapshot))}
	envelope["version"] = 2
	envelope["indexed_db"] = selected
	raw, err = json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, f.input.Envelope.Path, raw)
	f.input.Envelope.SHA256 = digest(raw)
	f.input.TypedPlanSHA256, err = indexedDBPlanDigest(raw, f.input.Generation, f.input.SourceAPIOrigin, f.input.TargetAPIOrigin, selected)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestIndexedDBSelectionSurvivesPrepareAndReloadWithExactWire(t *testing.T) {
	f := selectedIDBFixture(t)
	p := prepare(t, f)
	selected, err := p.ContinuitySelection()
	if err != nil {
		t.Fatal(err)
	}
	if selected.ContinuityVersion != 2 || selected.IndexedDBSHA256 == "" || selected.TypedPlanSHA256 == exactRecordsDigest() {
		t.Fatal("IDB not bound to composite plan")
	}
	if err = ValidateContinuitySelection(selected); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPrepared(context.Background(), p.directory, p.receiptSHA)
	if err != nil {
		t.Fatal(err)
	}
	again, err := loaded.ContinuitySelection()
	if err != nil {
		t.Fatal(err)
	}
	if again.EnvelopeJSON != selected.EnvelopeJSON || again.IndexedDBSHA256 != selected.IndexedDBSHA256 {
		t.Fatal("selected wire changed across reload")
	}
}

func TestIndexedDBSelectionRejectsGenerationDigestDowngradeAndScalarPlan(t *testing.T) {
	for _, mutation := range []string{"generation", "snapshot", "downgrade", "missing", "scalar_plan"} {
		t.Run(mutation, func(t *testing.T) {
			f := selectedIDBFixture(t)
			raw, _ := os.ReadFile(f.input.Envelope.Path)
			var envelope map[string]any
			if err := json.Unmarshal(raw, &envelope); err != nil {
				t.Fatal(err)
			}
			selected := envelope["indexed_db"].(map[string]any)
			switch mutation {
			case "generation":
				selected["source_generation"] = strings.Repeat("f", 64)
			case "snapshot":
				selected["snapshot_json"] = `{"version":1,"editor":null,"clip":null}`
			case "downgrade":
				envelope["version"] = 1
			case "missing":
				delete(envelope, "indexed_db")
			case "scalar_plan":
				f.input.TypedPlanSHA256 = exactRecordsDigest()
			}
			raw, _ = json.Marshal(envelope)
			mustWrite(t, f.input.Envelope.Path, raw)
			f.input.Envelope.SHA256 = digest(raw)
			if _, err := Prepare(context.Background(), f.input); err == nil {
				t.Fatal("unbound IDB selection accepted")
			}
		})
	}
}

func TestIndexedDBJournalRequiresCompositeReadbackAndV2TargetReceipt(t *testing.T) {
	f := selectedIDBFixture(t)
	p := prepare(t, f)
	j := p.Journal()
	ctx := context.Background()
	if err := j.Begin(ctx, f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	selected, err := p.ContinuitySelection()
	if err != nil {
		t.Fatal(err)
	}
	store := "11111111-2222-4333-8444-555555555555"
	v2 := TargetContinuityReceiptDigest(selected, store)
	old := selected
	old.ContinuityVersion = 0
	old.IndexedDBSHA256 = ""
	if v2 == TargetContinuityReceiptDigest(old, store) {
		t.Fatal("receipt did not bind version and IDB")
	}
	if err := j.DataReady(ctx, f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, exactRecordsDigest(), v2, store); err == nil {
		t.Fatal("scalar-only readback accepted")
	}
	if err := j.DataReady(ctx, f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, f.input.TypedPlanSHA256, TargetContinuityReceiptDigest(old, store), store); err == nil {
		t.Fatal("legacy receipt accepted")
	}
	if err := j.DataReady(ctx, f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, f.input.TypedPlanSHA256, v2, store); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyTargetReceiptRemainsByteExact(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	s, err := p.ContinuitySelection()
	if err != nil {
		t.Fatal(err)
	}
	if s.ContinuityVersion != 0 || s.IndexedDBSHA256 != "" {
		t.Fatal("legacy selection changed")
	}
	if TargetContinuityReceiptDigest(s, "11111111-2222-4333-8444-555555555555") != receiptDigest(f.input) {
		t.Fatal("legacy receipt bytes changed")
	}
}
