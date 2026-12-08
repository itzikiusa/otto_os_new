package githttp

import (
	"net/http/httptest"
	"os"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type gitDiagSink struct {
	mu    sync.Mutex
	spans []telemetry.SpanRecord
}

func (s *gitDiagSink) Enabled() bool { return true }
func (s *gitDiagSink) Record(v telemetry.SpanRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, v)
}

func TestDiagnosticsMatchedRouteSamplesOverviewAndBranchPlanningBoundedNoPathLeak(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "seed.txt"), []byte("seed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "seed.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	repo := register(t, f)

	sink := &gitDiagSink{}
	wrapped := telemetryrequest.Wrap(f.handler, func() telemetry.SpanSink { return sink })

	cases := []struct {
		method, url, body, wantRoute string
	}{
		{"GET", "/api/v1/repos/" + repo.ID + "/overview?secret=/Users/private/secret.env", "", "/api/v1/repos/{id}/overview"},
		{"GET", "/api/v1/repos/" + repo.ID + "/refs", "", "/api/v1/repos/{id}/refs"},
		{"POST", "/api/v1/repos/" + repo.ID + "/branch", `{"name":"feat/diag-check"}`, "/api/v1/repos/{id}/branch"},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		wrapped.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s %s code=%d body=%s", tc.method, tc.url, rec.Code, rec.Body.String())
		}
		if gotRoute := rec.Header().Get("x-otto-route"); gotRoute != tc.wantRoute {
			t.Fatalf("x-otto-route=%q want %q", gotRoute, tc.wantRoute)
		}
	}

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.spans) != len(cases) {
		t.Fatalf("expected %d server spans, got %d: %+v", len(cases), len(sink.spans), sink.spans)
	}
	for i, sp := range sink.spans {
		if err := sp.Validate(); err != nil {
			t.Fatalf("span[%d] invalid: %v", i, err)
		}
		if sp.Component != "git" || sp.Attributes["http.route"] != cases[i].wantRoute {
			t.Fatalf("span[%d] component=%q route=%v want %q", i, sp.Component, sp.Attributes["http.route"], cases[i].wantRoute)
		}
		for k, v := range sp.Attributes {
			if s, ok := v.(string); ok {
				if strings.Contains(s, repo.ID) || strings.Contains(s, f.root) || strings.Contains(s, "private") {
					t.Fatalf("span[%d] attribute %s leaked path/id metadata: %q", i, k, s)
				}
			}
		}
	}
}
