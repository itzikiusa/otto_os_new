package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativePrepareCLIReachesExplicitRequestBeforeNormalBoot(t *testing.T) {
	root := t.TempDir()
	request := filepath.Join(root, "absent-copied-inputs.json")
	var out, diagnostic bytes.Buffer
	code := run(context.Background(), []string{"--prepare-native-continuity", request}, &out, &diagnostic)
	if code != 1 || !strings.Contains(diagnostic.String(), "native preparation request") {
		t.Fatalf("preparation did not reach private copied-input loader before daemon/UI: code%d diagnostic%q", code, diagnostic.String())
	}
	if out.Len() != 0 {
		t.Fatal("failed preparation printed a success/activation receipt")
	}
}
func TestNativePrepareCLIRejectsMixedDuplicateMissingAndRelativeSelection(t *testing.T) {
	for _, args := range [][]string{{"--prepare-native-continuity", "/absolute/copy.json", "--data-dir", "/absolute/other"}, {"--prepare-native-continuity", "/absolute/copy.json", "--prepare-native-continuity", "/absolute/other"}, {"--prepare-native-continuity"}, {"--prepare-native-continuity", "relative.json"}, {"--prepare-native-continuity", "/absolute/copy.json", "--selected-prepared-dir", "/absolute/existing"}} {
		var out, diagnostic bytes.Buffer
		code := run(context.Background(), args, &out, &diagnostic)
		if code != 2 || !strings.Contains(diagnostic.String(), "native preparation selector") {
			t.Fatalf("ambiguous source/activation selector accepted or fell through: %q code%d diagnostic%q", args, code, diagnostic.String())
		}
	}
}
func TestNativePrepareCLILeavesOrdinaryHelpSelectionUnchanged(t *testing.T) {
	var out, diagnostic bytes.Buffer
	if code := run(context.Background(), []string{"--help"}, &out, &diagnostic); code != 0 || !strings.Contains(out.String(), "Usage:") {
		t.Fatal("ordinary no-import help changed", code, diagnostic.String())
	}
}
