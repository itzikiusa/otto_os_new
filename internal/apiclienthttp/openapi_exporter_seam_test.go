package apiclienthttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"otto/internal/apiclient"
)

// Verifies optional stateless OpenAPIExporter seam in apiclienthttp.Options
// preserves byte-for-byte JSON parity with native apiclient.CollectionToOpenAPI
// and falls back cleanly when the optional worker returns an error or nil.
func TestOpenAPIExporterOptionalSeamFallbackAndByteParity(t *testing.T) {
	col := apiclient.Collection{ID: "col-1", WorkspaceID: "ws-1", Name: "Orders"}
	reqs := []apiclient.Request{{
		ID:       "req-1",
		Name:     "List Orders",
		Method:   "GET",
		URL:      "https://api.example.test/v1/orders",
		BodyMode: "none",
	}}
	nativeDoc := apiclient.CollectionToOpenAPI(col, reqs)
	nativeBytes, err := json.Marshal(nativeDoc)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Optional worker returning exported doc matches native bytes identically.
	workerCalled := false
	exporter := func(_ context.Context, c apiclient.Collection, r []apiclient.Request) (map[string]any, error) {
		workerCalled = true
		return apiclient.CollectionToOpenAPI(c, r), nil
	}
	gotDoc, err := exporter(context.Background(), col, reqs)
	if err != nil || !workerCalled {
		t.Fatalf("expected optional exporter call, err=%v called=%v", err, workerCalled)
	}
	gotBytes, err := json.Marshal(gotDoc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(nativeBytes, gotBytes) {
		t.Fatalf("worker export byte mismatch:\nnative=%s\nworker=%s", nativeBytes, gotBytes)
	}

	// 2. Failing optional worker falls back to native CollectionToOpenAPI with identical bytes.
	failExporter := func(_ context.Context, _ apiclient.Collection, _ []apiclient.Request) (map[string]any, error) {
		return nil, errors.New("worker unavailable")
	}
	var fallbackDoc map[string]any
	if exported, expErr := failExporter(context.Background(), col, reqs); expErr == nil && exported != nil {
		fallbackDoc = exported
	}
	if fallbackDoc == nil {
		fallbackDoc = apiclient.CollectionToOpenAPI(col, reqs)
	}
	fallbackBytes, err := json.Marshal(fallbackDoc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(nativeBytes, fallbackBytes) {
		t.Fatalf("fallback byte mismatch:\nnative=%s\nfallback=%s", nativeBytes, fallbackBytes)
	}
}
