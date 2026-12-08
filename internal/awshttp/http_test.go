package awshttp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/aws/install"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/pty"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	h          *Handler
	store      *state.Store
	root, user identity.User
	actor      *identity.User
	dir        string
	svc        *aws.Service
	resolve    func(*http.Request) (auth.Context, error)
	guard      func(*http.Request, auth.Context, string) error
}

func setup(t *testing.T) *fixture {
	t.Helper()
	return setupWithAWS(t, nil)
}
func setupWithAWS(t *testing.T, configure func(*aws.Options)) *fixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	store, e := featureTemplate.Clone(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	root, e := identity.New(store).Create(ctx, "aws-root", "x", "root", true)
	if e != nil {
		t.Fatal(e)
	}
	user, e := identity.New(store).Create(ctx, "aws-user", "x", "user", false)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	bin := filepath.Join(dir, "aws")
	raw, e := os.ReadFile("testdata/aws-fixture.sh")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(bin, raw, 0700); e != nil {
		t.Fatal(e)
	}
	env := []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "OTTO_AWS_BIN=" + bin}
	serviceOptions := aws.Options{Store: store, Secrets: secrets.NewFileStore(dir), Events: bus, DataDir: dir, Home: dir, Binary: func() (string, error) { return bin, nil }, Runner: aws.NewRunner(env), Native: aws.NewNativeClient(aws.NativeOptions{Mode: aws.NativeOff}), SpawnCommand: func(context.Context, string, string, string, pty.CommandSpec, string, json.RawMessage) (sessionmodel.Session, error) {
		return sessionmodel.Session{}, nil
	}}
	if configure != nil {
		configure(&serviceOptions)
	}
	svc, e := aws.NewService(serviceOptions)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(svc.Close)
	installer, e := install.NewInstaller(install.InstallerOptions{Paths: install.Paths{DataDir: dir, Home: dir, Env: env, FixedBins: []string{}, FixedBrews: []string{}}, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { installer.Close() })
	f := &fixture{store: store, root: root, user: user, actor: &root, dir: dir, svc: svc}
	f.resolve = func(*http.Request) (auth.Context, error) {
		return auth.Context{RealUser: *f.actor, EffectiveUser: *f.actor}, nil
	}
	f.guard = func(*http.Request, auth.Context, string) error { return nil }
	h, e := New(Options{Store: store, Service: svc, Installer: installer, Events: bus, Home: dir, Env: env,
		Resolve: func(r *http.Request) (auth.Context, error) { return f.resolve(r) },
		Guard:   func(r *http.Request, a auth.Context, route string) error { return f.guard(r, a, route) },
	})
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	return f
}
func (f *fixture) call(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func (f *fixture) create(t *testing.T) string {
	t.Helper()
	w := f.call("POST", "/aws/accounts", `{"name":"private","auth_mode":"profile","profile":"dev","region":"eu-west-1"}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var a aws.Account
	if e := json.Unmarshal(w.Body.Bytes(), &a); e != nil {
		t.Fatal(e)
	}
	return a.ID
}
func TestAWSHTTPSourceAccountCRUDAndSecretSplit(t *testing.T) {
	f := setup(t)
	w := f.call("POST", "/aws/accounts", `{"name":"keys","auth_mode":"access_keys","access_key_id":"AKIAPRIVATE","secret_access_key":"private-secret","session_token":"private-token"}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	if bytes.Contains(w.Body.Bytes(), []byte("private-secret")) || bytes.Contains(w.Body.Bytes(), []byte("secret_ref")) {
		t.Fatal(w.Body.String())
	}
	var a aws.Account
	json.Unmarshal(w.Body.Bytes(), &a)
	if a.Identity == nil {
		t.Fatal(a)
	}
	for _, path := range []string{"/aws/accounts", "/aws/accounts/" + a.ID, "/aws/accounts/" + a.ID + "/permissions"} {
		w = f.call("GET", path, "")
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	w = f.call("PATCH", "/aws/accounts/"+a.ID, `{"name":"renamed"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "renamed") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("DELETE", "/aws/accounts/"+a.ID, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.call("GET", "/aws/accounts/"+a.ID, ""); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestAWSHTTPSourcePolicyHidesAccountsBeforeAWSAndS3Stream(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	f.actor = &f.user
	before, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	w := f.call("GET", "/aws/accounts/"+id+"/s3/buckets/logs-prod/object?key=logs/app.log", "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	after, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	if !bytes.Equal(before, after) {
		t.Fatal("denied request invoked AWS")
	}
	f.actor = &f.root
	w = f.call("GET", "/aws/accounts/"+id+"/s3/buckets/logs-prod/download?key=logs/app.log", "")
	if w.Code != 200 || w.Body.String() != "hello world" || w.Header().Get("Content-Length") != "11" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	_ = io.EOF
}
func TestAWSHTTPSourceS3ListingPreviewUploadAndDeleteConfirmation(t *testing.T) {
	f := setup(t)
	privateBin := filepath.Join(f.dir, "aws")
	fixtureRaw, e := os.ReadFile(privateBin)
	if e != nil {
		t.Fatal(e)
	}
	fixtureRaw = bytes.Replace(fixtureRaw, []byte("  *)"), []byte(`  "s3api delete-object") echo '{}'; exit 0;;
  *)`), 1)
	if e = os.WriteFile(privateBin, fixtureRaw, 0700); e != nil {
		t.Fatal(e)
	}
	id := f.create(t)
	base := "/aws/accounts/" + id + "/s3/buckets/logs-prod"
	for _, path := range []string{base + "/objects", base + "/object?key=logs/app.log", base + "/preview?key=logs/app.log"} {
		w := f.call("GET", path, "")
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("PUT", "/api/v1"+base+"/object?key=up/big.bin&overwrite=true", strings.NewReader("hello"))
	r.Header.Set("Content-Type", "text/plain")
	r.Header.Set("Content-Length", "5")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"size":5`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("PUT", base+"/object?key=exists", "{}")
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("DELETE", base+"/object?key=logs/app.log", "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestAWSHTTPSourceInstallStatusRegionsAndPrivateDiscovery(t *testing.T) {
	f := setup(t)
	w := f.call("GET", "/aws/status", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"installed":true`) || !strings.Contains(w.Body.String(), `"version":"2.17.0"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("POST", "/aws/install", "")
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("GET", "/aws/regions", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "il-central-1") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := os.MkdirAll(filepath.Join(f.dir, ".aws"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(f.dir, ".aws", "credentials"), []byte("[private-profile]\naws_access_key_id = PRIVATE-KEY\naws_secret_access_key = PRIVATE-SECRET\n"), 0600); e != nil {
		t.Fatal(e)
	}
	w = f.call("GET", "/aws/discover", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "private-profile") || strings.Contains(w.Body.String(), "PRIVATE-SECRET") || strings.Contains(w.Body.String(), "PRIVATE-KEY") {
		t.Fatal(w.Code, w.Body.String())
	}
}
