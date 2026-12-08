package vaultdocs

import "testing"

func TestSourceDecodedReviewDefaultsAreValid(t *testing.T) {
	req, e := DecodeRunRequest([]byte(`{"prompt":"document everything","agents":[{"provider":"codex"}],"review":{"reviewers":[{"provider":"claude"}]}}`))
	if e != nil || req.Review == nil {
		t.Fatal(req, e)
	}
	if req.Review.MaxIterations != 3 {
		t.Fatal(req.Review)
	}
	if req.Review.Reviewers[0].Skill != "vault-docs-review" {
		t.Fatal(req.Review)
	}
	if e = ValidateReviewRequest(*req.Review); e != nil {
		t.Fatal(e)
	}
}
