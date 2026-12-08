package apiclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExecutorCredentialedRedirectStopsCrossHostAndFollowsSameSite(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	const apiKeyVal = "synthetic-api-key-99"
	const envSecretVal = "synthetic-env-secret-88"

	var foreignHits atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		foreignHits.Add(1)
		if q.Header.Get("X-API-Key") != "" {
			t.Errorf("foreign host received leaked X-API-Key header")
		}
		_, _ = io.WriteString(w, "foreign-ok")
	}))
	defer foreign.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/same-hop":
			http.Redirect(w, q, "/same-final", http.StatusFound)
		case "/same-final":
			if q.Header.Get("X-API-Key") != apiKeyVal {
				t.Errorf("same-site redirect lost X-API-Key: %q", q.Header.Get("X-API-Key"))
			}
			_, _ = io.WriteString(w, "same-ok")
		case "/cross-api-key":
			http.Redirect(w, q, foreign.URL+"/leak", http.StatusFound)
		case "/cross-env-secret":
			http.Redirect(w, q, foreign.URL+"/leak307", http.StatusTemporaryRedirect)
		case "/cross-plain":
			http.Redirect(w, q, foreign.URL+"/ok", http.StatusFound)
		}
	}))
	defer origin.Close()

	vault := &memorySecrets{values: map[string]string{}}
	envKeys := []string{"API_SECRET"}
	env, err := r.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{
		Name:         "Local",
		SecretKeys:   &envKeys,
		SecretValues: map[string]string{"API_SECRET": envSecretVal},
	}, vault)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.ActivateEnvironment(ctx, "w1", env.ID); err != nil {
		t.Fatal(err)
	}
	// Bind environment secret to origin host via a human-authored request.
	if _, err = r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "BindOrigin", Method: "GET", URL: origin.URL + "/bind"}); err != nil {
		t.Fatal(err)
	}

	e := newTestExecutor(t, r, vault)
	apiKeyAuth := map[string]any{"type": "api_key", "in": "header", "key": "X-API-Key", "value": apiKeyVal}

	// 1. Same-site redirect with api_key header follows cleanly.
	sameResp, err := e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: origin.URL + "/same-hop", Auth: apiKeyAuth})
	if err != nil || sameResp.Status != 200 || sameResp.Body != "same-ok" {
		t.Fatalf("same-site credentialed redirect failed: resp=%+v err=%v", sameResp, err)
	}

	// 2. Cross-host redirect with api_key header stops at 302 with trace note and 0 foreign hits.
	stopKeyResp, err := e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: origin.URL + "/cross-api-key", Auth: apiKeyAuth})
	if err != nil || stopKeyResp.Status != 302 || foreignHits.Load() != 0 {
		t.Fatalf("cross-host api_key redirect was not stopped: resp=%+v err=%v foreignHits=%d", stopKeyResp, err, foreignHits.Load())
	}
	foundNote := false
	for _, step := range stopKeyResp.Trace {
		if step.Label == "Redirect not followed" && strings.Contains(step.Detail, "carries credentials") {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("missing credential redirect stop trace: %+v", stopKeyResp.Trace)
	}

	// 3. Cross-host 307 redirect carrying environment secret in form body stops at 307 with 0 foreign hits.
	stopEnvResp, err := e.Execute(ctx, "w1", "alice", ExecuteRequest{
		Method:   "POST",
		URL:      origin.URL + "/cross-env-secret",
		BodyMode: "form",
		Body:     "token=%7B%7BAPI_SECRET%7D%7D",
	})
	if err != nil || stopEnvResp.Status != 307 || foreignHits.Load() != 0 {
		t.Fatalf("cross-host env-secret 307 redirect was not stopped: resp=%+v err=%v foreignHits=%d", stopEnvResp, err, foreignHits.Load())
	}

	// 4. Non-credentialed request still follows cross-port redirect normally.
	plainResp, err := e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: origin.URL + "/cross-plain"})
	if err != nil || plainResp.Status != 200 || plainResp.Body != "foreign-ok" || foreignHits.Load() != 1 {
		t.Fatalf("non-credentialed cross-port redirect regressed: resp=%+v err=%v foreignHits=%d", plainResp, err, foreignHits.Load())
	}
}
