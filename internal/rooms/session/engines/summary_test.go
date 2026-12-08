package engines

import (
	"context"
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
)

func TestSourceIsolatedArgvNeverInterpolatesEvidence(t *testing.T) {
	args := summaryArguments("/tmp/schema.json", nil)
	for _, required := range []string{"--ignore-user-config", "--ignore-rules", "--strict-config", "read-only", `approval_policy="never"`, "features.shell_tool=false", "features.apps=false", "features.plugins=false", `web_search="disabled"`} {
		found := false
		for _, a := range args {
			found = found || a == required
		}
		if !found {
			t.Fatalf("missing %s", required)
		}
	}
	if args[len(args)-1] != "-" {
		t.Fatal("stdin marker missing")
	}
	args = summaryArguments("/tmp/schema.json", []string{"/tmp/image $(not a command).jpg"})
	if !reflect.DeepEqual(args[len(args)-3:], []string{"--image", "/tmp/image $(not a command).jpg", "-"}) {
		t.Fatal("image argv changed")
	}
}
func TestSourceInventedEventReferencesNotSaved(t *testing.T) {
	d, e := validateDraft([]byte(`{"overview":"draft","decisions":[],"actions":[],"open_questions":[],"coverage":[],"source_event_ids":[1,99,1]}`), map[uint64]struct{}{1: {}})
	if e != nil || !reflect.DeepEqual(d.SourceEventIDs, []uint64{1}) || !reflect.DeepEqual(d.Coverage, []string{"Some model source references could not be verified and were removed."}) {
		t.Fatal(d, e)
	}
	for _, raw := range []string{`{"overview":"draft"}`, `{"overview":"a","overview":"b","decisions":[],"actions":[],"open_questions":[],"coverage":[],"source_event_ids":[]}`, `{"overview":null,"decisions":[],"actions":[],"open_questions":[],"coverage":[],"source_event_ids":[]}`} {
		if _, e := validateDraft([]byte(raw), nil); e == nil {
			t.Fatal("invalid draft accepted")
		}
	}
}
func TestSourceEmptyOrOversizedContextFailsBeforeAnyModelCall(t *testing.T) {
	ctx := context.Background()
	if _, e := Summarize(ctx, nil, nil); e == nil {
		t.Fatal("empty accepted")
	}
	o := orderedjson.New()
	o.Set("seq", 1)
	o.Set("text", strings.Repeat("x", 24000*128))
	if _, e := Summarize(ctx, []any{o}, nil); e == nil {
		t.Fatal("oversized accepted")
	}
}
func TestTerminalEvidenceUsesSavedBytesAndSourceRemoveOrdering(t *testing.T) {
	v, e := orderedjson.Decode([]byte(`{"seq":1,"payload":{"type":"terminal","data_base64":"aGVsbG8g77+9","after":true}}`))
	if e != nil {
		t.Fatal(e)
	}
	p, e := prepareSummary([]any{v}, nil)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(p.text, `"terminal_text":"hello �"`) || strings.Contains(p.text, "data_base64") {
		t.Fatal("terminal evidence not decoded")
	}
	raw, _ := orderedjson.Marshal(v)
	if !strings.Contains(string(raw), "data_base64") {
		t.Fatal("caller value mutated")
	}
}
func TestTerminalEvidencePreservesRustLossyUTF8Grouping(t *testing.T) {
	v, e := orderedjson.Decode([]byte(`{"seq":1,"payload":{"type":"terminal","data_base64":"//8="}}`))
	if e != nil {
		t.Fatal(e)
	}
	p, e := prepareSummary([]any{v}, nil)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(p.text, `"terminal_text":"��"`) {
		t.Fatal("distinct invalid leading bytes were collapsed")
	}
}
