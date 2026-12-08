package apiclienthttp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/apiclient"
)

func TestInstalledAPIWorkerRealBinaryOpenAPIWitness(t *testing.T) {
	versionDir := os.Getenv("OTTO_TEST_API_WORKER_VERSION_DIR")
	if versionDir == "" {
		versionDir = "/private/tmp/otto-pa70-git-api.M2ctlFws/generated/active/api/versions/v0.9.6-rc.4"
	}
	if _, err := os.Stat(filepath.Join(versionDir, "otto-plugin.json")); err != nil {
		t.Fatalf("pinned installed api worker version dir missing: %v", err)
	}
	col := apiclient.Collection{ID: "col-real", WorkspaceID: "ws-real", Name: "Real Worker Witness"}
	reqs := []apiclient.Request{
		{
			ID:       "req-1",
			Name:     "Fetch Status",
			Method:   "GET",
			URL:      "https://api.example.test/v1/status?verbose=true",
			Query:    []any{map[string]any{"key": "verbose", "value": "true", "enabled": true}},
			Headers:  []any{map[string]any{"key": "X-Trace", "value": "abc", "enabled": true}},
			BodyMode: "none",
			Auth:     map[string]any{"type": "bearer", "token": "real-worker-secret-never-sent"},
		},
	}
	exp := NewValidatedPackageOpenAPIExporter(versionDir, 3*time.Second)
	gotDoc, err := exp(context.Background(), col, reqs)
	if err != nil || gotDoc == nil {
		t.Fatalf("real installed worker export failed: err=%v doc=%v", err, gotDoc)
	}
	gotBytes, err := json.Marshal(gotDoc)
	if err != nil {
		t.Fatal(err)
	}
	nativeBytes, err := json.Marshal(apiclient.CollectionToOpenAPI(col, reqs))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotBytes, nativeBytes) {
		t.Fatalf("real worker output differs from native CollectionToOpenAPI:\nworker=%s\nnative=%s", gotBytes, nativeBytes)
	}
	if bytes.Contains(gotBytes, []byte("real-worker-secret-never-sent")) {
		t.Fatalf("real worker output leaked secret auth token: %s", gotBytes)
	}
}
