package daemon

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"otto/internal/secrets"
)

func TestMCPMountedAdoptedLegacySSE(t *testing.T) {
	testMCPMountedSavedRegistryScopeAndDefault(t, "sse")
}

// The existing mounted registry fixture supplies all RPC envelopes. This
// peer moves only their replies onto a separate authenticated legacy stream.
func newAdoptedMCPEventPeer(t *testing.T, rpc http.Handler, header, value string, seen *atomic.Int32) *httptest.Server {
	t.Helper()
	replies := make(chan []byte, 4)
	var streamOpen atomic.Bool
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			seen.Add(1)
			if r.Header.Get("Accept") != "text/event-stream" || r.Header.Get(header) != value ||
				!streamOpen.CompareAndSwap(false, true) {
				t.Error("adopted SSE did not open a single authenticated event stream")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer streamOpen.Store(false)
			flush := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "event: endpoint\ndata: /message\n\n")
			flush.Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case reply := <-replies:
					if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", reply); err != nil {
						return
					}
					flush.Flush()
				}
			}
		case r.Method == http.MethodPost && r.URL.Path == "/message" && streamOpen.Load():
			capture := httptest.NewRecorder()
			rpc.ServeHTTP(capture, r)
			if capture.Code != http.StatusOK {
				w.WriteHeader(capture.Code)
				return
			}
			select {
			case replies <- bytes.TrimSpace(capture.Body.Bytes()):
				w.WriteHeader(http.StatusAccepted)
			default:
				t.Error("adopted SSE reply queue was full")
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		default:
			seen.Add(1)
			t.Error("adopted SSE received an unexpected request")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
}

func adoptedMCPEncryptedHeader(t *testing.T, profile, ref, blob string) (secrets.SecretStore, func()) {
	t.Helper()
	var key secrets.MasterKey
	for i := range key {
		key[i] = byte(i + 1)
	}
	copied, err := secrets.Seal(key, map[string]string{ref: blob})
	if err != nil {
		t.Fatal(err)
	}
	encrypted := filepath.Join(profile, secrets.EncryptedFile)
	if err := os.WriteFile(encrypted, copied, 0600); err != nil {
		t.Fatal(err)
	}
	backend := &adoptionQualificationBackend{key: key}
	credentials, control := ownedCredentialBundleFromEnvironmentWithBackend(profile, []string{}, backend)
	if control.Status().Mode != secrets.Encrypted {
		t.Fatal("copied MCP credential did not use the ordinary encrypted mode")
	}
	return credentials, func() {
		t.Helper()
		backend.mu.Lock()
		defer backend.mu.Unlock()
		if backend.gets != 1 || backend.writes != 0 || backend.unexpected {
			t.Fatal("adopted SSE changed credential authority or wrote a credential")
		}
		after, err := os.ReadFile(encrypted)
		if err != nil || !bytes.Equal(copied, after) {
			t.Fatal("adopted SSE rewrote the copied encrypted generation", err)
		}
		if _, err := os.Lstat(filepath.Join(profile, secrets.PlaintextFile)); !os.IsNotExist(err) {
			t.Fatal("adopted SSE created a plaintext credential store")
		}
	}
}
