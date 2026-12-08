package secretshttp

import (
	"context"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/secrets"
	"path/filepath"
	"testing"
)

type fixtureKeychain struct {
	v      string
	exists bool
}

func (b *fixtureKeychain) Get(string, string) (string, bool, error) { return b.v, b.exists, nil }
func (b *fixtureKeychain) Add(_, _, v string) (bool, error) {
	if b.exists {
		return false, nil
	}
	b.v = v
	b.exists = true
	return true, nil
}
func (b *fixtureKeychain) Set(_, _, v string) error    { b.v = v; b.exists = true; return nil }
func (b *fixtureKeychain) Delete(string, string) error { b.v = ""; b.exists = false; return nil }
func TestActualControlHTTPMigrationAndConflictMapping(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, secrets.PlaintextFile), []byte(`{"fixture-connection":"fixture-password"}`), 0600)
	_, c := secrets.Open(dir, secrets.Options{Mode: "file", Backend: &fixtureKeychain{}})
	var audits []AuditEntry
	h, _ := New(Options{Resolve: func(*http.Request) (auth.Context, error) { return person(), nil }, Control: func() ManagedStore { return c }, Audit: func(_ context.Context, a AuditEntry) { audits = append(audits, a) }})
	w := call(t, h, "POST", "/api/v1/admin/secrets/secure", `{"confirm":true}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e := os.Stat(filepath.Join(dir, secrets.PlaintextFile)); !os.IsNotExist(e) {
		t.Fatal("fixture plaintext retained")
	}
	for _, path := range []string{"secure", "reset-store"} {
		w = call(t, h, "POST", "/api/v1/admin/secrets/"+path, `{"confirm":true}`)
		if w.Code != 409 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	if len(audits) != 3 || audits[1].Action != "secrets.secure_failed" || audits[2].Action != "secrets.reset_store_failed" {
		t.Fatal(audits)
	}
	empty := t.TempDir()
	_, c = secrets.Open(empty, secrets.Options{Mode: "file", Backend: &fixtureKeychain{}})
	w = call(t, h, "POST", "/api/v1/admin/secrets/secure", `{"confirm":true}`)
	if w.Code != 400 {
		t.Fatal("missing plaintext", w.Code, w.Body.String())
	}
}
