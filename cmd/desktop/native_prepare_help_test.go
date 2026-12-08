package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestNativePrepareHelpExplainsExplicitInactiveCopyWorkflow(t *testing.T) {
	var out, err bytes.Buffer
	if code := run(context.Background(), []string{"--help"}, &out, &err); code != 0 || err.Len() != 0 {
		t.Fatal("ordinary help failed", code, err.String())
	}
	for _, required := range []string{"--prepare-native-continuity", "copied-input request", "does not start the app", "--selected-prepared-dir", "--selected-prepared-sha"} {
		if !strings.Contains(out.String(), required) {
			t.Errorf("help omits %q", required)
		}
	}
}
