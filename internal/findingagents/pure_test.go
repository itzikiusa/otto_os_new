package findingagents

import (
	"os"
	"otto/internal/findingmodel"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceCargoPlanMapsFilesAndNames(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "crates/foo/tests"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "crates/foo/src"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"Cargo.toml", "crates/foo/Cargo.toml"} {
		if err := os.WriteFile(filepath.Join(root, p), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		input, manifest string
		args            []string
		ok              bool
	}{
		{"crates/foo/tests/regress_test.rs", "crates/foo/Cargo.toml", []string{"--test", "regress_test"}, true},
		{"crates/foo/tests/db_test.rs::no_injection", "crates/foo/Cargo.toml", []string{"--test", "db_test", "no_injection"}, true},
		{"crates/foo/src/parser.rs", "crates/foo/Cargo.toml", []string{"parser"}, true},
		{"tests/top.rs", "", []string{"--test", "top"}, true},
		{"db::tests::no_injection", "", []string{"no_injection"}, true},
		{"ui/e2e/login.spec.ts", "", nil, false},
		{"./tests/top.rs", "./Cargo.toml", []string{"--test", "top"}, true},
		{filepath.Join(root, "crates/foo/tests/db_test.rs"), filepath.Join(root, "crates/foo/Cargo.toml"), []string{"--test", "db_test"}, true},
	} {
		got, ok := CargoTestPlan(root, c.input)
		if ok != c.ok || got.Manifest != c.manifest || !reflect.DeepEqual(got.Args, c.args) {
			t.Fatalf("%q: %#v %v", c.input, got, ok)
		}
	}
}

func TestSourceCargoZeroAndMultipleBinaries(t *testing.T) {
	if n := CargoTestsPassed("running 0 tests\n\ntest result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 12 filtered out; finished in 0.00s\n"); n != 0 {
		t.Fatal(n)
	}
	if n := CargoTestsPassed("test result: ok. 2 passed; 0 failed; 0 ignored\n   Doc-tests x\ntest result: ok. 1 passed; 0 failed\n"); n != 3 {
		t.Fatal(n)
	}
	if n := CargoTestsPassed(" test result: ok. 7 passed; 0 failed\nnot test result: 99 passed\ntest result: ok. 18446744073709551616 passed\n"); n != 7 {
		t.Fatal(n)
	}
}

func TestSourceTestPathHeuristicAndLexicalAddition(t *testing.T) {
	for _, p := range []string{"tests/foo_test.rs", "ui/e2e/login.spec.ts", "src/__tests__/x.js", "Go/TEST.go", "contest.java"} {
		if !IsTestPath(p) {
			t.Fatal(p)
		}
	}
	for _, p := range []string{"src/main.rs", "README.md", "tests/example.txt", "teſt.go"} {
		if IsTestPath(p) {
			t.Fatal(p)
		}
	}
	if got := NewTest([]string{"tests/old.rs"}, []string{"tests/z.rs", "tests/old.rs", "tests/a.rs"}); got == nil || *got != "tests/a.rs" {
		t.Fatal(got)
	}
	if got := StampFix(ptr("a"), ptr("a")); got != nil {
		t.Fatal(got)
	}
	if got := StampFix(ptr("a"), ptr("b")); got == nil || *got != "b" {
		t.Fatal(got)
	}
}

func TestSourcePromptsRetainAllFindingFields(t *testing.T) {
	f := findingmodel.Finding{Title: "Title", Severity: findingmodel.SeverityHigh, Path: ptr("a.rs"), Evidence: "proof", AgentReasoningSummary: "reason", SuggestedFix: ptr("patch")}
	if got := FixPrompt(f); got != "You are fixing a code-review finding in this repository.\n\nTitle: Title\nSeverity: high\nLocation: a.rs\n\nEvidence:\nproof\n\nWhy it's a problem: reason\n\nSuggested fix: patch\n\nMake the MINIMAL change that resolves it, then commit it with a clear message. Do not change unrelated code." {
		t.Fatal(got)
	}
	if !strings.Contains(VerifyPrompt(f), "Original evidence:\nproof") || !strings.Contains(RegressionPrompt(f), "PASSES once it is fixed.") {
		t.Fatal("lost prompt source")
	}
}

func ptr(s string) *string { return &s }
