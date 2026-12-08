package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConnectionSectionsHostActualSharedProfilesAndNoBackground(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "private-section-owner", true)
	r, e := composeConnectionSections(context.Background(), f.store, f.app.profiles)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	if !r.repo.UsesStore(f.store) {
		t.Fatal("foreign repository")
	}
	h := dispatchConnectionSections(http.NotFoundHandler(), r)
	// Use a real ordinary workspace created through the existing application API.
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces", `{"name":"Private sections","root_path":"`+filepath.ToSlash(t.TempDir())+`"}`, token, nil)
	status(t, w, 200)
	ws := jsonBody(t, w)["id"].(string)
	status(t, call(t, h, "GET", "/api/v1/workspaces/"+ws+"/connection-sections", "", token, nil), 200)
	w = call(t, h, "POST", "/api/v1/workspaces/"+ws+"/connection-sections", `{"name":"Private"}`, token, nil)
	status(t, w, 200)
	id := jsonBody(t, w)["id"].(string)
	if _, e := r.repo.Get(context.Background(), id); e != nil {
		t.Fatal(e)
	}
	r.Close()
	status(t, call(t, h, "GET", "/api/v1/workspaces/"+ws+"/connection-sections", "", token, nil), 503)
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	if e = os.WriteFile(filepath.Join(r.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if other, e := composeConnectionSections(context.Background(), f.store, f.app.profiles); e == nil {
		other.Close()
		t.Fatal("validation profile accepted")
	}
}
func TestConnectionSectionsHostAcceptedOriginalBodyCloseJoins(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "private-sections-close-owner", true)
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces", `{"name":"Private","root_path":"`+filepath.ToSlash(t.TempDir())+`"}`, token, nil)
	status(t, w, 200)
	ws := jsonBody(t, w)["id"].(string)
	r, e := composeConnectionSections(context.Background(), f.store, f.app.profiles)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	body := &automationBlockedBody{entered: make(chan struct{}), closed: make(chan struct{}), release: make(chan struct{}), readDone: make(chan struct{})}
	request := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/connection-sections", body)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); r.ServeHTTP(httptest.NewRecorder(), request) }()
	select {
	case <-body.entered:
	case <-time.After(2 * time.Second):
		close(body.release)
		t.Fatal("body not read")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); r.Close() }()
	select {
	case <-body.closed:
	case <-time.After(2 * time.Second):
		close(body.release)
		t.Fatal("original body not closed")
	}
	select {
	case <-closed:
		close(body.release)
		t.Fatal("owner escaped original Close callback")
	default:
	}
	close(body.release)
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("owner didn't join")
	}
	<-done
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
	late := &automationUntouchedBody{}
	request = httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/connection-sections", late)
	r.ServeHTTP(httptest.NewRecorder(), request)
	if late.reads != 0 || late.closes != 0 {
		t.Fatal("late body owned")
	}
}
