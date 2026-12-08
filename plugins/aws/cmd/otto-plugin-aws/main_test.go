package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProtocolDiscoverReadsOnlyStandardLocationsAndReportsSampledDuration(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	t.Setenv("AWS_CONFIG_FILE", config)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "absent"))
	if err := os.WriteFile(config, []byte("[profile fixture]\nregion = eu-west-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture := `{"version":1,"input":{},"telemetry":{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}}` + "\n" +
		`{"version":2,"input":{}}` + "\n"
	var output bytes.Buffer
	if err := serve(strings.NewReader(fixture), &output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"profiles":[{"name":"fixture","region":"eu-west-1","source":"config"}]`) ||
		!strings.Contains(lines[0], `"outcome":"ok"`) || strings.Contains(lines[0], "traceparent") ||
		lines[1] != `{"version":1,"error":"invalid worker request"}` {
		t.Fatalf("unexpected protocol replies: %s", output.String())
	}
}
