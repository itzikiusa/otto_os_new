package runwithotto

import "testing"

func TestSourceLaunchRequestKeepsSerdeEnumAndNullableSemantics(t *testing.T) {
	req, e := ParseLaunchRequest([]byte(`{"source_kind":{"finding":null},"mode":{"goal_loop":null},"auto_open_pr":false,"source_ref":"f1"}`))
	if e != nil || req.SourceKind == nil || *req.SourceKind != SourceFinding || req.Mode == nil || *req.Mode != GoalLoop || req.AutoOpenPR == nil || *req.AutoOpenPR || req.SourceRef == nil || *req.SourceRef != "f1" {
		t.Fatal(req, e)
	}
	req, e = ParseLaunchRequest([]byte(`{"source_kind":null,"mode":null,"unknown":{"ignored":true}}`))
	if e != nil || req.SourceKind != nil || req.Mode != nil {
		t.Fatal(req, e)
	}
	for _, raw := range []string{`{"mode":"other"}`, `{"title":"a","title":"b"}`, `{"source_kind":3}`, `{"auto_open_pr":"false"}`} {
		if _, e := ParseLaunchRequest([]byte(raw)); e == nil {
			t.Fatal("invalid source request accepted", raw)
		}
	}
}
func TestSourceApproveRequestRequiresDecisionAndKeepsNote(t *testing.T) {
	req, e := ParseApproveRequest([]byte(`{"decision":"approve","note":"reviewed"}`))
	if e != nil || req.Decision != "approve" || req.Note == nil || *req.Note != "reviewed" {
		t.Fatal(req, e)
	}
	for _, raw := range []string{`{}`, `{"decision":null}`, `{"decision":"approve","note":false}`, `{"decision":"approve","decision":"reject"}`} {
		if _, e := ParseApproveRequest([]byte(raw)); e == nil {
			t.Fatal(raw)
		}
	}
}
