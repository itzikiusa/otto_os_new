package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestNativeFileDetachedGenerationPreservesAdapterAndPreflight(t *testing.T) {
	d, root := nativeFileDriver(t)
	captured := d.Detach("owned-detached-generation")
	transfer, ok := captured.(TransferDriver)
	if !ok {
		t.Fatal("detached generation lost concrete transfer interface")
	}
	cfg := fixtureConfig(1)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	input := &nativeFileOwnedInput{Reader: bytes.NewReader(manualNativeFile()[:10])}
	out, err := transfer.RawImport(context.Background(), cfg, RawImportRequest{Table: "t", Options: RawOptions{Format: "Native"}}, input)
	if err == nil || strings.Contains(err.Error(), "HTTP") || strings.Contains(err.Error(), "connect") || input.Len() != 0 || input.closes != 1 || out.Completion != "" {
		t.Fatalf("detached adapter did not retain owned Native preflight: result=%+v remaining=%d closes=%d err=%v", out, input.Len(), input.closes, err)
	}
	assertNativeFileSpoolEmpty(t, root)
}
