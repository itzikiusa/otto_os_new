package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeExportCLIReachesOwnRequestBeforeDaemonOrUI(t *testing.T) {
	directory := t.TempDir()
	request := filepath.Join(directory, "absent-native-export-request.json")
	var out, diagnostic bytes.Buffer
	code := run(context.Background(), []string{"--native-continuity-export", request}, &out, &diagnostic)
	if code != 1 || !strings.Contains(diagnostic.String(), "native export request") {
		t.Fatalf("dedicated export did not reach guarded request loader before normalUI/daemon: code%d diagnostic%q", code, diagnostic.String())
	}
}
func TestNativeExportCLIRejectsMixedAndDuplicateSelectors(t *testing.T) {
	for _, args := range [][]string{{"--native-continuity-export", "/absolute/request", "--data-dir", "/absolute/other"}, {"--native-continuity-export", "/absolute/request", "--native-continuity-export", "/absolute/other"}, {"--native-continuity-export"}, {"--native-continuity-export", "relative/request"}} {
		var out, diagnostic bytes.Buffer
		code := run(context.Background(), args, &out, &diagnostic)
		if code != 2 || !strings.Contains(diagnostic.String(), "native export selector") {
			t.Fatalf("invalid internal native export selection not rejected before normal path: %q code%d diagnostic%q", args, code, diagnostic.String())
		}
	}
}
