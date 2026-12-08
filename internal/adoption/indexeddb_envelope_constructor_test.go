package adoption

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const constructorSnapshot = `{"version":1,"editor":{"version":1,"rows":[]},"clip":{"version":1,"entries":[{"text16":[55296,0,128],"source16":[69],"at":1e-7,"pinned":true}]}}`

func TestIndexedDBEnvelopeConstructorBindsExactNativeWireAndCompositePlan(t *testing.T) {
	generation := strings.Repeat("a", 64)
	scalar := []byte(`{"generation":"` + generation + `","records":[{"storage":"localStorage","key":"otto_theme","value":"warm"}]}`)
	before := string(scalar)
	artifact, e := NewIndexedDBEnvelope(scalar, generation, "http://127.0.0.1:7700", "http://127.0.0.1:17700", constructorSnapshot)
	if e != nil {
		t.Fatal(e)
	}
	if string(scalar) != before || artifact.EnvelopeSHA256 != digest(artifact.EnvelopeJSON) || artifact.IndexedDBSHA256 != digest([]byte("otto-continuity-indexeddb-v1\x00"+constructorSnapshot)) {
		t.Fatal("source bytes mutated or exact wire not bound")
	}
	version, bound, e := envelopeIndexedDB(artifact.EnvelopeJSON, generation)
	if e != nil || version != 2 || bound.SnapshotJSON != constructorSnapshot {
		t.Fatal("exact native snapshot wire reencoded/lost", e)
	}
	if e = ValidateContinuitySelection(HostSelection{Generation: generation, ContinuityVersion: 2, EnvelopeJSON: string(artifact.EnvelopeJSON), EnvelopeSHA256: artifact.EnvelopeSHA256, TypedPlanSHA256: artifact.TypedPlanSHA256, IndexedDBSHA256: artifact.IndexedDBSHA256, SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700"}); e != nil {
		t.Fatal(e)
	}
}
func TestIndexedDBEnvelopeConstructorRejectsConflictingOrMissingInputs(t *testing.T) {
	generation := strings.Repeat("a", 64)
	valid := `{"generation":"` + generation + `","records":[]}`
	for _, tc := range []struct{ name, scalar, generation, snapshot string }{
		{"generation", valid, strings.Repeat("b", 64), constructorSnapshot}, {"bad-generation", valid, "bad", constructorSnapshot}, {"missing-records", `{"generation":"` + generation + `"}`, generation, constructorSnapshot}, {"null-records", `{"generation":"` + generation + `","records":null}`, generation, constructorSnapshot}, {"existing-selected", `{"version":2,"generation":"` + generation + `","records":[],"indexed_db":{}}`, generation, constructorSnapshot}, {"malformed", `{`, generation, constructorSnapshot}, {"missing-snapshot", valid, generation, ""}, {"foreign-snapshot-version", valid, generation, `{"version":2,"editor":null,"clip":null}`}, {"unknown-snapshot-root", valid, generation, `{"version":1,"editor":null,"clip":null,"other":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, e := NewIndexedDBEnvelope([]byte(tc.scalar), tc.generation, "http://127.0.0.1:7700", "http://127.0.0.1:17700", tc.snapshot); e == nil {
				t.Fatal("unbound input accepted")
			}
		})
	}
}
func TestIndexedDBEnvelopeConstructorPlanChangesWithScalarAndNativePayload(t *testing.T) {
	generation := strings.Repeat("a", 64)
	scalar := []byte(`{"generation":"` + generation + `","records":[{"storage":"localStorage","key":"otto_theme","value":"warm"}]}`)
	a, e := NewIndexedDBEnvelope(scalar, generation, "http://127.0.0.1:7700", "http://127.0.0.1:17700", constructorSnapshot)
	if e != nil {
		t.Fatal(e)
	}
	b, e := NewIndexedDBEnvelope(scalar, generation, "http://127.0.0.1:7700", "http://127.0.0.1:17700", strings.Replace(constructorSnapshot, `"pinned":true`, `"pinned":false`, 1))
	if e != nil {
		t.Fatal(e)
	}
	c, e := NewIndexedDBEnvelope([]byte(strings.Replace(string(scalar), "warm", "pro-dark", 1)), generation, "http://127.0.0.1:7700", "http://127.0.0.1:17700", constructorSnapshot)
	if e != nil {
		t.Fatal(e)
	}
	if a.TypedPlanSHA256 == b.TypedPlanSHA256 || a.TypedPlanSHA256 == c.TypedPlanSHA256 || a.IndexedDBSHA256 == b.IndexedDBSHA256 || a.IndexedDBSHA256 != c.IndexedDBSHA256 {
		t.Fatal("composite/native/scalar digest confusion")
	}
}
func TestIndexedDBEnvelopeConstructorReachesActualPrepareReload(t *testing.T) {
	f := fixture(t)
	scalar, e := os.ReadFile(f.input.Envelope.Path)
	if e != nil {
		t.Fatal(e)
	}
	a, e := NewIndexedDBEnvelope(scalar, f.input.Generation, f.input.SourceAPIOrigin, f.input.TargetAPIOrigin, constructorSnapshot)
	if e != nil {
		t.Fatal(e)
	}
	mustWrite(t, f.input.Envelope.Path, a.EnvelopeJSON)
	f.input.Envelope.SHA256 = a.EnvelopeSHA256
	f.input.TypedPlanSHA256 = a.TypedPlanSHA256
	prepared := prepare(t, f)
	loaded, e := LoadPrepared(context.Background(), prepared.directory, prepared.receiptSHA)
	if e != nil {
		t.Fatal(e)
	}
	selection, e := loaded.ContinuitySelection()
	if e != nil {
		t.Fatal(e)
	}
	var envelope map[string]json.RawMessage
	if e = json.Unmarshal([]byte(selection.EnvelopeJSON), &envelope); e != nil {
		t.Fatal(e)
	}
	if selection.ContinuityVersion != 2 || selection.IndexedDBSHA256 != a.IndexedDBSHA256 || selection.TypedPlanSHA256 != a.TypedPlanSHA256 || string(selection.EnvelopeJSON) != string(a.EnvelopeJSON) {
		t.Fatal("normal Prepared caller downgraded constructor output")
	}
}
