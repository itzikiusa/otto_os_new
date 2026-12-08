package proof

import (
	"context"
	"strings"
	"testing"
)

func TestSourceProofLocksPruneUnheldEntries(t *testing.T) {
	s, _, _ := proofFixture(t)
	one, err := s.lock(context.Background(), "p1")
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	identity := s.locks["p1"]
	s.mu.Unlock()
	two, err := s.lock(context.Background(), "p2")
	if err != nil {
		t.Fatal(err)
	}
	two()
	s.mu.Lock()
	if len(s.locks) != 1 || s.locks["p1"] != identity {
		t.Error("held lock lost or released lock retained")
	}
	s.mu.Unlock()
	one()
	s.mu.Lock()
	if len(s.locks) != 0 {
		t.Error("unheld lock retained")
	}
	s.mu.Unlock()
}

func TestSourcePrepareContentCapsAndRedacts(t *testing.T) {
	stored, metadata := prepareContent("hello")
	if stored != "hello" {
		t.Fatal(stored)
	}
	art := Artifact{Metadata: metadata}
	if flag, _ := meta(art, "truncated"); flag == true {
		t.Fatal("small content truncated")
	}
	stored, metadata = prepareContent(strings.Repeat("x", StoreCap+1000))
	if len(stored) > StoreCap+32 {
		t.Fatal("source cap exceeded", len(stored))
	}
	if flag, _ := meta(Artifact{Metadata: metadata}, "truncated"); flag != true {
		t.Fatal("large content flag missing")
	}
	secret := "abcdef0123456789ABCDEF0123456789"
	stored, metadata = prepareContent("running with Authorization: Bearer " + secret + " in the log")
	if strings.Contains(stored, secret) {
		t.Fatal("source bearer was retained")
	}
	if n := metaUint(Artifact{Metadata: metadata}, "redactions"); n < 1 {
		t.Fatal("source redaction count missing")
	}
}

func TestSourceRiskyFileSegmentsNotSubstrings(t *testing.T) {
	for _, path := range []string{"migrations/0077.sql", "server/policy.rs", "rbac/auth.rs", ".github/workflows/ci.yml", "ui/package-lock.json", "Cargo.lock"} {
		if !IsRiskyFile(path) {
			t.Errorf("source risky path %q", path)
		}
	}
	for _, path := range []string{"author.rs", "tokenizer.ts", "modules.rs", "oauth_config.ts", "other/migrations_extra/a.txt"} {
		if IsRiskyFile(path) {
			t.Errorf("source non-risky path %q", path)
		}
	}
}

func TestSourceClassifyCommandKinds(t *testing.T) {
	for _, tc := range []struct{ cmd, want string }{{"cargo clippy --workspace", "lint"}, {"go vet ./...", "lint"}, {"npm run build", "build"}, {"cargo test --workspace", "test"}, {"SVELTE-CHECK build", "lint"}, {"compile", "build"}} {
		if got := ClassifyTestKind(tc.cmd); got != tc.want {
			t.Errorf("%q: %q != %q", tc.cmd, got, tc.want)
		}
	}
}

func TestSourcePRGateDecision(t *testing.T) {
	for _, status := range []ProofStatus{StatusFailed, StatusMissing, StatusPartial} {
		if !PRShouldBlock(status, false) {
			t.Errorf("must block %s", status)
		}
	}
	for _, status := range []ProofStatus{StatusPassed, StatusWaived} {
		if PRShouldBlock(status, false) {
			t.Errorf("must permit %s", status)
		}
	}
	if PRShouldBlock(StatusFailed, true) {
		t.Fatal("source explicit unproven override")
	}
}
