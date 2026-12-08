package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A high-level CLI upload can fail before it creates any multipart upload.
// A nearby timestamp and matching key do not establish that another upload's
// UploadId belongs to this invocation. This is the actual UploadS3Stream path
// used by ClickHouse ExportS3(cli-managed,overwrite=true), not a selector mock.
func TestInterruptedS3OverwriteKeepsConcurrentSameKeyMultipart(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	account, err := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("owner regression"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("FIXTURE"), SecretAccessKey: ptr("fixture-only-private")})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.Repo.Get(ctx, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := s.binary()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(binary)
	foreign := filepath.Join(dir, "foreign-incomplete")
	called := filepath.Join(dir, "failed-cp")
	aborted := filepath.Join(dir, "abort-argv")
	const state = "other writer's incomplete multipart data"
	if err = os.WriteFile(foreign, []byte(state), 0600); err != nil {
		t.Fatal(err)
	}
	// This upload already belongs to a different writer. It starts one second
	// before our invocation, inside the cleanup heuristic's thirty-second slack.
	initiated := time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
	script := fmt.Sprintf(`#!/bin/sh
case "$1 $2" in
 's3api create-multipart-upload') exec /usr/bin/curl --silent --show-error --fail --max-time 4 --noproxy '*' -X POST "$AWS_ENDPOINT_URL/private-bucket/exact.bin?uploads";;
 's3 cp') printf failed-before-multipart > "$(dirname "$0")/failed-cp"; /bin/cat >/dev/null; printf 'injected failure before CreateMultipartUpload\n' >&2; exit 23;;
 's3api list-multipart-uploads') printf '{"Uploads":[{"Key":"exact.bin","UploadId":"foreign-upload-id","Initiated":"%s"}]}';;
 's3api abort-multipart-upload') printf '%%s\n' "$@" > "$(dirname "$0")/abort-argv"; /bin/rm -f "$(dirname "$0")/foreign-incomplete"; printf '{}';;
 *) exit 27;;
esac
`, initiated)
	if err = os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	// Local source fixture: initiation itself fails before any owned UploadId.
	// The foreign same-key upload remains represented by the original marker.
	var initSeen atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/private-bucket/exact.bin" {
			t.Error("unexpected fixture object path")
			w.WriteHeader(400)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Query().Has("uploads"):
			initSeen.Add(1)
			if e := os.WriteFile(called, []byte("failed-before-multipart"), 0600); e != nil {
				t.Error(e)
			}
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodDelete:
			if e := os.WriteFile(aborted, []byte(r.URL.Query().Get("uploadId")), 0600); e != nil {
				t.Error(e)
			}
			if r.URL.Query().Get("uploadId") == "foreign-upload-id" {
				if e := os.Remove(foreign); e != nil {
					t.Error(e)
				}
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Error("unexpected fixture request")
			w.WriteHeader(400)
		}
	}))
	defer peer.Close()
	var params map[string]any
	if e := json.Unmarshal(row.Params, &params); e != nil {
		t.Fatal(e)
	}
	params["endpoint_url"] = peer.URL
	row.Params, err = json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.UploadS3Stream(ctx, row, "private-bucket", "exact.bin", io.NopCloser(strings.NewReader("data")), 4, nil, nil)
	if err == nil {
		t.Fatal("injected failed upload reported success")
	}
	if data, e := os.ReadFile(called); e != nil || string(data) != "failed-before-multipart" {
		t.Fatalf("actual original CLI upload was not exercised: %q %v", data, e)
	}
	// Join the real admitted cleanup, rather than inspecting the marker before
	// its worker has run. Existing lifecycle owns/reaps both actual CLI children.
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for s.cleanupLive.Load() != 0 {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("original cleanup owner failed to join", ctx.Err())
		}
	}
	if data, e := os.ReadFile(foreign); e != nil || string(data) != state {
		t.Fatalf("failed upload destroyed another writer's same-key multipart state: %q %v", data, e)
	}
	if data, e := os.ReadFile(aborted); !os.IsNotExist(e) {
		t.Fatalf("unowned multipart UploadId was aborted: %q %v", data, e)
	}
	if initSeen.Load() != 1 {
		t.Fatalf("actual local CreateMultipart failure route not exercised: got %d POSTs", initSeen.Load())
	}
}
