package daemon

import (
	"context"
	"net/http/httptest"
	"os"
	"otto/internal/connectionshttp"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConnectionImportHostSameProfilesHomeAndStore(t *testing.T) {
	f := newBackupHostFixture(t)
	r, e := composeConnectionImport(context.Background(), f.store, f.profiles, f.options.Home)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if r.profiles != f.profiles || r.importer.ImportState() != f.store {
		t.Fatal("different service/credential lock/store")
	}
	root := filepath.Join(f.options.Home, "Library/Application Support/MySQL/Workbench")
	if e = os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, "connections.xml"), []byte(`<data><value type="list" key="connection_list"/></data>`), 0600); e != nil {
		t.Fatal(e)
	}
	request := httptest.NewRequest("GET", "/api/v1/workspaces/w/connections/import/sources", nil)
	request.Header.Set("Authorization", "Bearer "+f.token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, request)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"present":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	request = httptest.NewRequest("POST", "/api/v1/workspaces/w/connections/import/create", strings.NewReader(`{"connections":[{"name":"imported","kind":"mysql","params":{"host":"localhost"}}]}`))
	request.Header.Set("Authorization", "Bearer "+f.token)
	request.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, request)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"imported"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	var id string
	if e = f.store.Reader.QueryRow(`SELECT id FROM connections WHERE name='imported'`).Scan(&id); e != nil {
		t.Fatal(e)
	}
	if _, e = f.profiles.ExportProfile(context.Background(), id, ""+userIDForImport(t, f), false); e != nil {
		t.Fatal("same real exporter", e)
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
}
func userIDForImport(t *testing.T, f *backupHostFixture) string {
	t.Helper()
	var id string
	if e := f.store.Reader.QueryRow(`SELECT id FROM users WHERE username='backup-private-owner'`).Scan(&id); e != nil {
		t.Fatal(e)
	}
	return id
}
func TestConnectionImportHostStalledBodyJoinAndUntouchedRejection(t *testing.T) {
	f := newBackupHostFixture(t)
	r, e := composeConnectionImport(context.Background(), f.store, f.profiles, f.options.Home)
	if e != nil {
		t.Fatal(e)
	}
	rejected := newUsageStalledBody()
	req := httptest.NewRequest("POST", "/api/v1/workspaces/w/connections/import/create", nil)
	req.Body = rejected
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	usageBodyUntouched(t, rejected)
	body := newUsageStalledBody()
	req.Body = body
	req.Header.Set("Authorization", "Bearer "+f.token)
	done := make(chan struct{})
	go func() { r.ServeHTTP(httptest.NewRecorder(), req); close(done) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("not reading")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Read not unblocked")
	}
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not join")
	}
	after := newUsageStalledBody()
	req.Body = after
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	usageBodyUntouched(t, after)
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
}
func TestConnectionImportHostRequiredIdentityAndValidationBarrier(t *testing.T) {
	f := newBackupHostFixture(t)
	if r, e := composeConnectionImport(nil, f.store, f.profiles, f.options.Home); r != nil || e == nil {
		t.Fatal("nilparent", e)
	}
	if r, e := composeConnectionImport(context.Background(), f.store, nil, f.options.Home); r != nil || e == nil {
		t.Fatal("missingoriginalprofiles", e)
	}
	if r, e := composeConnectionImport(context.Background(), f.store, f.profiles, ""); r != nil || e == nil {
		t.Fatal("missingHOME", e)
	}
	other := newBackupHostFixture(t)
	if r, e := composeConnectionImport(context.Background(), other.store, f.profiles, f.options.Home); r != nil || e == nil {
		t.Fatal("otherStore", e)
	}
	dir, e := ownedStateDirectory(context.Background(), f.store)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte(`{"validation_only":true}`), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := composeConnectionImport(context.Background(), f.store, f.profiles, f.options.Home); r != nil || e == nil {
		t.Fatal("validationprofileactivated", e)
	}
	var _ connectionshttp.ImportProvider
}

type importBlockingCloseBody struct {
	entered      chan struct{}
	readRelease  chan struct{}
	closeEntered chan struct{}
	closeRelease chan struct{}
}

func (b *importBlockingCloseBody) Read([]byte) (int, error) {
	close(b.entered)
	<-b.readRelease
	return 0, context.Canceled
}
func (b *importBlockingCloseBody) Close() error {
	close(b.readRelease)
	close(b.closeEntered)
	<-b.closeRelease
	return nil
}
func TestConnectionImportHostJoinsOriginalBodyCloseCallback(t *testing.T) {
	f := newBackupHostFixture(t)
	r, e := composeConnectionImport(context.Background(), f.store, f.profiles, f.options.Home)
	if e != nil {
		t.Fatal(e)
	}
	body := &importBlockingCloseBody{make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})}
	req := httptest.NewRequest("POST", "/api/v1/workspaces/w/connections/import/create", nil)
	req.Body = body
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { r.ServeHTTP(httptest.NewRecorder(), req); close(done) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("no read")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case <-body.closeEntered:
	case <-time.After(time.Second):
		t.Fatal("original body Close not called")
	}
	select {
	case <-done:
		t.Fatal("request returned before original callback finished")
	case <-closed:
		t.Fatal("Close returned before original callback finished")
	case <-time.After(20 * time.Millisecond):
	}
	close(body.closeRelease)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request not joined")
	}
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("Close not joined")
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
}
