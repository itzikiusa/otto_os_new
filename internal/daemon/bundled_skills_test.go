package daemon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/contextengine"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func composePrivateBundled(t *testing.T) (*notificationHostFixture, *bundledSkillsRuntime, *contextengine.Library, string) {
	t.Helper()
	f := newNotificationHostFixture(t)
	home := t.TempDir()
	codex := t.TempDir()
	lib := contextengine.NewLibrary(filepath.Join(f.dir, "library"))
	r, e := composeBundledSkills(context.Background(), f.store, f.tokens, authRoutePolicy{store: f.store, grants: access.NewGrantsRepo(f.store)}, lib, BootOptions{Home: func() (string, bool) { return home, true }, Environment: []string{"CODEX_HOME=" + codex}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return f, r, lib, codex
}
func TestBundledSkillsHostBorrowsActualLibraryAuthCapturedRootsAndDispatch(t *testing.T) {
	f, r, lib, codex := composePrivateBundled(t)
	if r.service.Library() != lib {
		t.Fatal("secondLibraryinstance")
	}
	h := dispatchBundledSkills(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	status(t, call(t, h, "GET", "/api/v1/library/bundled", "", "", nil), 401)
	status(t, call(t, h, "GET", "/api/v1/library/skills", "", f.token, nil), 418)
	w := call(t, h, "POST", "/api/v1/library/bundled/grill/install", "", f.token, nil)
	status(t, w, 200)
	for _, p := range []string{filepath.Join(lib.Root, "skills/grill/SKILL.md"), filepath.Join(codex, "skills/grill/SKILL.md")} {
		if _, e := os.Stat(p); e != nil {
			t.Fatal(e)
		}
	}
	if e := r.Close(); e != nil {
		t.Fatal(e)
	}
	w = call(t, h, "HEAD", "/api/v1/library/bundled", "", f.token, nil)
	status(t, w, 503)
	if w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
}
func TestBundledSkillsHostMarkerBeforeEnvironmentAndWrites(t *testing.T) {
	f := newNotificationHostFixture(t)
	if e := os.WriteFile(filepath.Join(f.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("privatevalidation"), 0600); e != nil {
		t.Fatal(e)
	}
	calls := 0
	lib := contextengine.NewLibrary(filepath.Join(f.dir, "library"))
	r, e := composeBundledSkills(context.Background(), f.store, f.tokens, authRoutePolicy{store: f.store, grants: access.NewGrantsRepo(f.store)}, lib, BootOptions{Home: func() (string, bool) { calls++; return t.TempDir(), true }})
	if r != nil || e == nil || !strings.Contains(e.Error(), "validation-only") {
		t.Fatal(r, e)
	}
	if calls != 0 {
		t.Fatal("environmentbeforemarker")
	}
	if _, e := os.Stat(lib.Root); !os.IsNotExist(e) {
		t.Fatal("activatedLibrary", e)
	}
}

type bundledBodyClose struct {
	entered, release chan struct{}
	once             sync.Once
}

func (b *bundledBodyClose) Read([]byte) (int, error) { return 0, io.EOF }
func (b *bundledBodyClose) Close() error {
	b.once.Do(func() { close(b.entered); <-b.release })
	return nil
}
func TestBundledSkillsHostCloseInterruptsOriginalResponseAndJoinsBody(t *testing.T) {
	for _, caller := range []bool{false, true} {
		t.Run(map[bool]string{false: "owner", true: "caller"}[caller], func(t *testing.T) {
			f, r, _, _ := composePrivateBundled(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			body := &bundledBodyClose{make(chan struct{}), make(chan struct{}), sync.Once{}}
			req := f.request("GET", "/api/v1/library/bundled", "").WithContext(ctx)
			req.Body = body
			w := &reviewProofBlockedWriter{header: http.Header{}, entered: make(chan struct{}), release: make(chan struct{})}
			done := make(chan struct{})
			go func() { defer close(done); r.ServeHTTP(w, req) }()
			select {
			case <-w.entered:
			case <-time.After(time.Second):
				t.Fatal("response notentered")
			}
			closed := make(chan error, 1)
			if caller {
				cancel()
			}
			go func() { closed <- r.Close() }()
			select {
			case <-body.entered:
			case <-time.After(250 * time.Millisecond):
				close(body.release)
				t.Fatal("originalbodyClose notcalled")
			}
			select {
			case e := <-closed:
				close(body.release)
				t.Fatalf("Closeignoredownedbodycallback %v", e)
			case <-time.After(20 * time.Millisecond):
			}
			close(body.release)
			select {
			case e := <-closed:
				if e != nil {
					t.Fatal(e)
				}
			case <-time.After(250 * time.Millisecond):
				t.Fatal("Closefailedjoineddeadlinewrite")
			}
			select {
			case <-done:
			case <-time.After(250 * time.Millisecond):
				t.Fatal("requeststillowned")
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, f.request("GET", "/api/v1/library/bundled", ""))
			status(t, rec, 503)
		})
	}
}
