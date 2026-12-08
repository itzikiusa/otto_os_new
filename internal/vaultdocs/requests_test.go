package vaultdocs

import (
	"strings"
	"testing"
)

func TestSourceReviewRequestDefaultsAndStrictTypes(t *testing.T) {
	v, e := DecodeRunRequest([]byte(`{"prompt":"p","agents":[{"provider":"claude"}],"review":{"reviewers":[{"provider":"codex"}]}}`))
	if e != nil || v.Review == nil || v.Review.MaxIterations != 3 || v.Review.Reviewers[0].Skill != "vault-docs-review" || v.Skills == nil {
		t.Fatal(v, e)
	}
	for _, raw := range []string{`{"prompt":"p"}`, `{"prompt":"p","agents":null}`, `{"prompt":"p","agents":[],"review":{"reviewers":[],"max_iterations":256}}`, `{"prompt":"p","agents":[],"skills":null}`, `{"prompt":"p","agents":[{"provider":1}]}`, `{"prompt":"p","agents":[],"review":{"reviewers":[{"provider":"x","skill":null}]}}`} {
		if _, e = DecodeRunRequest([]byte(raw)); e == nil {
			t.Fatal("accepted invalid source request", raw)
		}
	}
	if _, e = DecodeRunRequest([]byte(`{"prompt":"a","prompt":"b","agents":[]}`)); e == nil || !strings.Contains(e.Error(), "duplicate field") {
		t.Fatal(e)
	}
	v, e = DecodeRunRequest([]byte(`{"prompt":"p","agents":[],"unknown":true,"review":{"reviewers":[],"max_iterations":0}}`))
	if e != nil || v.Review.MaxIterations != 0 {
		t.Fatal(v, e)
	}
}
func TestSourceRefineRequestRequiredAndNullableOptional(t *testing.T) {
	v, e := DecodeRefineRequest([]byte(`{"path":"a.md","prompt":"fix","provider":null,"model":""}`))
	if e != nil || v.Path != "a.md" || v.Provider != nil || v.Model == nil || *v.Model != "" {
		t.Fatal(v, e)
	}
	for _, raw := range []string{`{}`, `{"path":null,"prompt":"p"}`, `{"path":"a","prompt":"p","model":false}`} {
		if _, e = DecodeRefineRequest([]byte(raw)); e == nil {
			t.Fatal(raw)
		}
	}
}
