package apiclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Pinned engine/execute.rs:483-496 scrubs agent replies and removes raw-byte
// handles; it does not apply the separate persisted-history 64KiB display cap.
func TestAgentLiveReplyPreservesSource512KiBWhileHistoryCaps64KiB(t *testing.T) {
	repo := testRepo(t)
	allowLocal(t, repo, "w1")
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		http.SetCookie(w, &http.Cookie{Name: "private", Value: "fixture-secret", Path: "/"})
		io.WriteString(w, strings.Repeat("x", 600*1024))
	}))
	defer peer.Close()
	executor := newTestExecutor(t, repo, &memorySecrets{values: map[string]string{}})
	defer executor.Close()
	response, e := executor.ExecuteFor(context.Background(), "w1", Actor{UserID: "alice", Agent: true}, ExecuteRequest{Method: "GET", URL: peer.URL})
	if e != nil {
		t.Fatal(e)
	}
	if len(response.Body) != 512*1024 || !response.Truncated || response.TooLarge || response.BodyBase64 != "" || response.BodyID != nil {
		t.Fatal("source live/agent response changed", len(response.Body), response.Truncated, response.TooLarge, response.BodyID)
	}
	for _, h := range response.Headers.([]any) {
		m := h.(map[string]any)
		if m["key"] == "set-cookie" && m["value"] != SecretMask {
			t.Fatal("agent cookie not scrubbed", m)
		}
	}
	var raw string
	if e = repo.store.Reader.QueryRow("SELECT response_json FROM api_history WHERE workspace_id='w1'").Scan(&raw); e != nil {
		t.Fatal(e)
	}
	var stored Response
	if e = json.Unmarshal([]byte(raw), &stored); e != nil {
		t.Fatal(e)
	}
	if len(stored.Body) != 64*1024 || !stored.Truncated {
		t.Fatal("history cap changed", len(stored.Body), stored.Truncated)
	}
}
