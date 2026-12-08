package daemon

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/state"
)

// These twelve classifier vectors retain live_events/tests/mod.rs's original
// cases. The additional vectors exercise segment and encoded-URI boundaries.
func TestSourceAccessChangeClassification(t *testing.T) {
	cases := []struct {
		method, path, kind, id string
		hit                    bool
	}{
		{"PUT", "/api/v1/access/connection/01ABC", "connection", "01ABC", true},
		{"POST", "/api/v1/access/connection/01ABC/preview", "", "", false},
		{"GET", "/api/v1/access/connection/01ABC", "", "", false},
		{"DELETE", "/api/v1/access/groups/g1", "", "", true},
		{"PUT", "/api/v1/access/groups/g1/members/u1", "", "", true},
		{"POST", "/api/v1/access/roles", "", "", true},
		{"PUT", "/api/v1/users/u1/grants", "", "", true},
		{"PATCH", "/api/v1/users/u1", "", "", true},
		{"POST", "/api/v1/workspaces/w1/members", "", "", true},
		{"POST", "/api/v1/workspaces/w1/sessions", "", "", false},
		{"POST", "/api/v1/users", "", "", false},
		{"PUT", "/access/connection/x", "", "", false},
		{"HEAD", "/api/v1/access/connection/x", "", "", false},
		{"OPTIONS", "/api/v1/access/groups", "", "", false},
		{"PUT", "/api/v1/users/u1/plugin-grants", "", "", true},
		{"DELETE", "/api/v1/workspaces/w1/members/u1", "", "", true},
		{"POST", "/api/v1/access/groups-extra", "", "", false},
		{"PUT", "/api/v1/users/u1/grants/extra", "", "", false},
		{"POST", "/api/v1/workspaces/w1/members-extra", "", "", false},
		{"PUT", "/api/v1/access/connection/a%2Fb///", "connection", "a%2Fb", true},
	}
	for _, tc := range cases {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			kind, id, hit := accessChangeFor(tc.method, tc.path)
			if hit != tc.hit {
				t.Fatalf("hit=%v, want %v", hit, tc.hit)
			}
			if !hit {
				return
			}
			if tc.kind == "" {
				if kind != nil || id != nil {
					t.Fatalf("global change leaked resource: %v %v", kind, id)
				}
				return
			}
			if kind == nil || id == nil || *kind != tc.kind || *id != tc.id {
				t.Fatalf("resource identity=%v %v, want %q %q", kind, id, tc.kind, tc.id)
			}
		})
	}
}

func TestSourceAccessEventsWaitForCommittedSuccessfulResponse(t *testing.T) {
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "access-events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	bus, err := events.NewBus(16)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	sub := bus.Subscribe()
	t.Cleanup(sub.Close)
	committed, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	handler := notifyAccessChanges(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := store.WithWrite(r.Context(), func(tx *sql.Tx) error {
			_, e := tx.ExecContext(r.Context(), `INSERT INTO settings(key,value_json) VALUES('access-event-review','committed')`)
			return e
		})
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		close(committed)
		<-release
		w.WriteHeader(204)
	}), bus)
	w := httptest.NewRecorder()
	go func() {
		defer close(done)
		handler.ServeHTTP(w, httptest.NewRequest("PUT", "/api/v1/access/connection/a%2Fb", nil))
	}()
	select {
	case <-committed:
	case <-time.After(3 * time.Second):
		close(release)
		<-done
		t.Fatal("SQL write did not finish")
	}
	var value string
	if err = store.Reader.QueryRowContext(ctx, `SELECT value_json FROM settings WHERE key='access-event-review'`).Scan(&value); err != nil || value != "committed" {
		close(release)
		<-done
		t.Fatalf("commit not visible: %q %v", value, err)
	}
	if e, err := sub.TryRecv(); !errors.Is(err, events.ErrEmpty) {
		close(release)
		<-done
		t.Fatalf("event before response completion: %v %v", e, err)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not join")
	}
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	e, err := sub.Recv(wait)
	if err != nil {
		t.Fatal(err)
	}
	change, ok := e.(events.ResourceAccessChanged)
	if !ok || change.Kind == nil || change.ResourceID == nil || *change.Kind != "connection" || *change.ResourceID != "a%2Fb" {
		t.Fatalf("wrong event: %#v", e)
	}
	if e, err := sub.TryRecv(); !errors.Is(err, events.ErrEmpty) {
		t.Fatalf("more than one event: %v %v", e, err)
	}
}

func TestSourceAccessEventsExcludeFailuresReadsPreviewAndPreserveStatus(t *testing.T) {
	bus, err := events.NewBus(16)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	sub := bus.Subscribe()
	defer sub.Close()
	for _, tc := range []struct {
		method, path string
		status       int
		emit         bool
	}{
		{"GET", "/api/v1/access/connection/c1", 200, false},
		{"PUT", "/api/v1/users/u1/grants", 403, false},
		{"POST", "/api/v1/access/connection/c1/preview", 200, false},
		{"POST", "/api/v1/access/connection/c1/capabilities/batch", 200, false},
		{"GET", "/api/v1/health", 200, false},
		{"PUT", "/api/v1/access/connection/c1", 409, false},
		{"DELETE", "/api/v1/access/groups/g1", 204, true},
		{"PUT", "/api/v1/access/connection/c1", 201, true},
	} {
		h := notifyAccessChanges(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Owned", "yes")
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte("body"))
		}), bus)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || w.Header().Get("X-Owned") != "yes" || w.Body.String() != "body" {
			t.Fatalf("response changed: %d %v %q", w.Code, w.Header(), w.Body.String())
		}
		e, err := sub.TryRecv()
		if tc.emit {
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := e.(events.ResourceAccessChanged); !ok {
				t.Fatalf("wrong event %T", e)
			}
		} else if !errors.Is(err, events.ErrEmpty) {
			t.Fatalf("unexpected event: %v %v", e, err)
		}
	}
}

type accessEventDeadlineWriter struct {
	*httptest.ResponseRecorder
	seen bool
}

func (w *accessEventDeadlineWriter) SetReadDeadline(time.Time) error { w.seen = true; return nil }
func TestSourceAccessEventsPreserveOriginalWriterAndResponseController(t *testing.T) {
	bus, err := events.NewBus(4)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	original := &accessEventDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	notifyAccessChanges(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := http.NewResponseController(w).SetReadDeadline(time.Now()); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte("implicit success"))
	}), bus).ServeHTTP(original, httptest.NewRequest("PUT", "/api/v1/users/u1", nil))
	if !original.seen || original.Code != 200 || original.Body.String() != "implicit success" {
		t.Fatal("response controller/implicit response lost")
	}
	untouched := false
	notifyAccessChanges(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { untouched = w == original }), bus).ServeHTTP(original, httptest.NewRequest("GET", "/ws/events", nil))
	if !untouched {
		t.Fatal("unclassified stream writer was wrapped")
	}
}
