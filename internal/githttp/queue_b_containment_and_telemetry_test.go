package githttp

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/gitservice"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type qbTelemetrySink struct {
	mu    sync.Mutex
	spans []telemetry.SpanRecord
}

func (s *qbTelemetrySink) Enabled() bool { return true }
func (s *qbTelemetrySink) Record(v telemetry.SpanRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, v)
}

func TestQueueBFileAndWorktreeStatusContainmentAndTelemetryLabels(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	outside := filepath.Join(t.TempDir(), "outside-secret.txt")
	if err := os.WriteFile(outside, []byte("OUTSIDE_SECRET_CONTENT\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "ok.txt"), []byte("inside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.root, "escape-link")); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "ok.txt", "escape-link")
	fixtureGit(t, f.root, "commit", "-m", "base")
	repo := register(t, f)

	sink := &qbTelemetrySink{}
	wrapped := telemetryrequest.Wrap(f.handler, func() telemetry.SpanSink { return sink })

	// 1. Committed symlink blob reads only symlink target text, never outside file contents.
	linkRec := httptest.NewRecorder()
	wrapped.ServeHTTP(linkRec, httptest.NewRequest("GET", "/api/v1/repos/"+repo.ID+"/file?path=escape-link", nil))
	if linkRec.Code != 200 || strings.Contains(linkRec.Body.String(), "OUTSIDE_SECRET_CONTENT") {
		t.Fatalf("symlink escaped repo root: code=%d body=%s", linkRec.Code, linkRec.Body.String())
	}
	var got gitservice.RepoFileResp
	if err := json.Unmarshal(linkRec.Body.Bytes(), &got); err != nil || !got.Exists {
		t.Fatalf("unexpected symlink blob resp: %+v err=%v", got, err)
	}

	// 2. Traversal path rejected with 400 and telemetry keeps only static template.
	escRec := httptest.NewRecorder()
	wrapped.ServeHTTP(escRec, httptest.NewRequest("GET", "/api/v1/repos/"+repo.ID+"/file?path="+url.QueryEscape("../outside-secret.txt"), nil))
	if escRec.Code != 400 {
		t.Fatalf("traversal expected 400 got %d %s", escRec.Code, escRec.Body.String())
	}

	// 3. Worktree status rejects non-member path outside repo and keeps static route label.
	wtRec := httptest.NewRecorder()
	wrapped.ServeHTTP(wtRec, httptest.NewRequest("GET", "/api/v1/repos/"+repo.ID+"/worktrees/status?path="+url.QueryEscape(filepath.Dir(outside)), nil))
	if wtRec.Code != 400 {
		t.Fatalf("outside worktree expected 400 got %d %s", wtRec.Code, wtRec.Body.String())
	}

	sink.mu.Lock()
	defer sink.mu.Unlock()
	wantRoutes := []string{"/api/v1/repos/{id}/file", "/api/v1/repos/{id}/file", "/api/v1/repos/{id}/worktrees/status"}
	if len(sink.spans) != len(wantRoutes) {
		t.Fatalf("expected %d spans got %d", len(wantRoutes), len(sink.spans))
	}
	for i, sp := range sink.spans {
		if sp.Attributes["http.route"] != wantRoutes[i] {
			t.Fatalf("span[%d] route=%v want %q", i, sp.Attributes["http.route"], wantRoutes[i])
		}
		for k, v := range sp.Attributes {
			if txt, ok := v.(string); ok && (strings.Contains(txt, outside) || strings.Contains(txt, "escape-link") || strings.Contains(txt, repo.ID)) {
				t.Fatalf("span[%d] %s leaked raw path/id: %q", i, k, txt)
			}
		}
	}
}
