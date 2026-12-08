package postmansync

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"otto/internal/apiclient"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fixture struct {
	service *Service
	store   *state.Store
	repo    *apiclient.Repository
	secrets *secrets.FileStore
	user    identity.User
	wid     string
	hits    atomic.Int32
}

func privateFixture(t *testing.T, handler http.HandlerFunc) *fixture {
	t.Helper()
	ctx := context.Background()
	db, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = db.Close() })
	user, e := identity.New(db).Create(ctx, "postman-private", "unused", "Private", false)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(db).Create(ctx, "Private sync", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	f := &fixture{store: db, repo: apiclient.NewRepository(db), secrets: secrets.NewFileStore(t.TempDir()), user: user, wid: ws.ID}
	cert, roots := testwire.Certificate(t, "api.getpostman.com")
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		if r.Host != "api.getpostman.com" || r.TLS == nil || r.TLS.ServerName != "api.getpostman.com" {
			t.Error("fixed TLS API origin lost", r.Host, r.TLS)
		}
		handler(w, r)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	t.Cleanup(server.Close)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "api.getpostman.com:443" {
			return nil, fmt.Errorf("private fixture refused unexpected origin")
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	transport.TLSClientConfig = &tls.Config{RootCAs: roots}
	f.service, e = New(Options{Context: ctx, Store: db, Repository: f.repo, Secrets: f.secrets, Transport: transport})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := f.service.Close(c); e != nil {
			t.Error(e)
		}
	})
	return f
}
func key(value string) *string { return &value }
func TestSourceSyncRawDocumentsPartialErrorsAndRemember(t *testing.T) {
	f := privateFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "private-key" {
			t.Error("trimmed private key not used")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/collections":
			fmt.Fprint(w, `{"collections":[{"uid":"good","name":"Good"},{"uid":"missing","name":4},{"uid":"null","name":"Null"},{"uid":"denied","name":"Denied"}]}`)
		case "/collections/good":
			fmt.Fprint(w, `{"collection":{"z":1,"a":2,"wide":18446744073709551615,"float":1.0}}`)
		case "/collections/missing":
			fmt.Fprint(w, `{"unexpected":true}`)
		case "/collections/null":
			fmt.Fprint(w, `{"collection":null}`)
		case "/collections/denied":
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":{"message":"private denied"}}`)
		case "/environments":
			w.WriteHeader(503)
			fmt.Fprint(w, "not-json")
		default:
			t.Error("unexpected path", r.URL.Path)
		}
	})
	if e := f.secrets.Put(SecretRef, `{"legacy":"discarded"}`); e != nil {
		t.Fatal(e)
	}
	got, e := f.service.Sync(context.Background(), f.wid, f.user, Request{APIKey: key("  private-key \t"), Remember: true})
	if e != nil {
		t.Fatal(e)
	}
	if len(got.Collections) != 2 || got.Collections[1] != nil || len(got.Environments) != 0 || !got.Remembered {
		t.Fatal("source raw/null/partial result", got)
	}
	raw, e := orderedjson.Marshal(got.Collections[0])
	if e != nil || string(raw) != `{"z":1,"a":2,"wide":18446744073709551615,"float":1.0}` {
		t.Fatal("raw source Value/order/number fidelity lost", string(raw), e)
	}
	want := []Failure{{Name: "missing", Error: "response had no 'collection'"}, {Name: "Denied", Error: "HTTP 403 Forbidden: private denied"}, {Name: "(environments)", Error: "HTTP 503 Service Unavailable"}}
	if fmt.Sprint(got.Failed) != fmt.Sprint(want) {
		t.Fatal("source partial failure order", got.Failed)
	}
	stored, ok, e := f.secrets.Get(SecretRef)
	if e != nil || !ok || stored != `{"api_key":"private-key"}` {
		t.Fatal("source remembered blob contract", ok, e)
	}
	for _, table := range []string{"api_collections", "api_environments", "api_requests"} {
		var n int
		if e = f.store.Reader.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); e != nil || n != 0 {
			t.Fatal("sync imported raw docs server-side", table, n, e)
		}
	}
}
func TestSourceSyncCapsCollectionsAndEnvironmentsAsymmetrically(t *testing.T) {
	f := privateFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/collections" || r.URL.Path == "/environments" {
			kind := strings.TrimPrefix(r.URL.Path, "/")
			fmt.Fprintf(w, `{"%s":[`, kind)
			for i := 0; i < 201; i++ {
				if i > 0 {
					fmt.Fprint(w, ",")
				}
				fmt.Fprintf(w, `{"uid":"%d"}`, i)
			}
			fmt.Fprint(w, "]}")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/collections/") {
			fmt.Fprint(w, `{"collection":{}}`)
		} else {
			fmt.Fprint(w, `{"environment":{}}`)
		}
	})
	got, e := f.service.Sync(context.Background(), f.wid, f.user, Request{APIKey: key("private")})
	if e != nil {
		t.Fatal(e)
	}
	if len(got.Collections) != 200 || len(got.Environments) != 200 || f.hits.Load() != 402 || len(got.Failed) != 1 || got.Failed[0].Name != "(cap) 1 more collections" || got.Failed[0].Error != "sync fetches at most 200 per run" {
		t.Fatal("source cap/order/asymmetry", len(got.Collections), len(got.Environments), f.hits.Load(), got.Failed)
	}
}
func TestSourceSyncWorkspaceAuthorityMissingKeyAndInvalidListing(t *testing.T) {
	f := privateFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"message":"invalid private key"}}`)
	})
	if _, e := f.service.Sync(context.Background(), f.wid, f.user, Request{}); e == nil || !strings.Contains(e.Error(), "no Postman API key — provide one") || f.hits.Load() != 0 {
		t.Fatal("missing credentials must fail before network", e)
	}
	if e := f.secrets.Put(SecretRef, `{"api_key":3}`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.service.Sync(context.Background(), f.wid, f.user, Request{}); e == nil || f.hits.Load() != 0 {
		t.Fatal("corrupt secret map not treated as empty", e)
	}
	_, e := f.service.Sync(context.Background(), f.wid, f.user, Request{APIKey: key("private"), Remember: true})
	if e == nil || e.Error() != "upstream: Postman API: HTTP 401 Unauthorized: invalid private key" || f.hits.Load() != 1 {
		t.Fatal("collection listing fail-fast", e, f.hits.Load())
	}
	before, _, _ := f.secrets.Get(SecretRef)
	if before != `{"api_key":3}` {
		t.Fatal("failed key overwrote source remembered store")
	}
	if _, e = f.store.Writer.Exec("UPDATE workspace_members SET role='viewer' WHERE workspace_id=? AND user_id=?", f.wid, f.user.ID); e != nil {
		t.Fatal(e)
	}
	_, e = f.service.Sync(context.Background(), f.wid, f.user, Request{APIKey: key("private")})
	if e == nil || !strings.Contains(e.Error(), "editor") || f.hits.Load() != 1 {
		t.Fatal("source workspace Editor authority was not first", e)
	}
}

func TestSourceSyncRememberPresenceAndFallbackQuirks(t *testing.T) {
	var used string
	f := privateFixture(t, func(w http.ResponseWriter, r *http.Request) {
		used = r.Header.Get("X-Api-Key")
		fmt.Fprint(w, `{}`)
	})
	for _, tc := range []struct {
		label              string
		input              Request
		wantKey, wantStore string
	}{
		{"explicit-unremembered", Request{APIKey: key("new-key")}, "new-key", `{"api_key":"old-key","extra":"keep"}`},
		{"absent-does-not-rewrite", Request{Remember: true}, "old-key", `{"api_key":"old-key","extra":"keep"}`},
		{"blank-explicit-rewrites-fallback", Request{APIKey: key(" \t"), Remember: true}, "old-key", `{"api_key":"old-key"}`},
	} {
		t.Run(tc.label, func(t *testing.T) {
			if e := f.secrets.Put(SecretRef, `{"api_key":"old-key","extra":"keep"}`); e != nil {
				t.Fatal(e)
			}
			got, e := f.service.Sync(context.Background(), f.wid, f.user, tc.input)
			stored, ok, se := f.secrets.Get(SecretRef)
			if e != nil || se != nil || !ok || !got.Remembered || used != tc.wantKey || stored != tc.wantStore {
				t.Fatal("source remembered presence/fallback", e, se, ok, got.Remembered, used == tc.wantKey, stored == tc.wantStore)
			}
		})
	}
}
func TestSourceSyncSuccessfulMalformedListingCanRemember(t *testing.T) {
	f := privateFixture(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "not-json") })
	got, e := f.service.Sync(context.Background(), f.wid, f.user, Request{APIKey: key("private"), Remember: true})
	if e != nil || !got.Remembered || len(got.Collections) != 0 || len(got.Environments) != 0 || len(got.Failed) != 0 || f.hits.Load() != 2 {
		t.Fatal("source malformed success becomes null", e, got, f.hits.Load())
	}
	stored, ok, e := f.secrets.Get(SecretRef)
	if e != nil || !ok || stored != `{"api_key":"private"}` {
		t.Fatal("successful null listing must remember", ok, e)
	}
}
func TestSourceSyncEnvironmentMembersAndRawUID(t *testing.T) {
	f := privateFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/collections":
			fmt.Fprint(w, `{}`)
		case "/environments":
			fmt.Fprint(w, `{"environments":[{"uid":"../env?private=1#fragment"},{"uid":"null"},{"uid":"missing","name":false}]}`)
		case "/env?private=1":
			fmt.Fprint(w, `{"environment":{"z":1,"a":2}}`)
		case "/environments/null":
			fmt.Fprint(w, `{"environment":null}`)
		case "/environments/missing":
			fmt.Fprint(w, `{}`)
		default:
			t.Error("unexpected source raw UID routing", r.URL.RequestURI())
		}
	})
	got, e := f.service.Sync(context.Background(), f.wid, f.user, Request{APIKey: key("private")})
	if e != nil || len(got.Environments) != 2 || got.Environments[1] != nil || len(got.Failed) != 1 || got.Failed[0] != (Failure{Name: "missing", Error: "response had no 'environment'"}) {
		t.Fatal("source environment values/names", e, got)
	}
	raw, e := orderedjson.Marshal(got.Environments[0])
	if e != nil || string(raw) != `{"z":1,"a":2}` {
		t.Fatal("environment raw order", string(raw), e)
	}
}
func TestSourceSyncCloseCancelsActualTLSRequestAndKeepsBorrowedStore(t *testing.T) {
	entered := make(chan struct{})
	disconnected := make(chan struct{})
	f := privateFixture(t, func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(disconnected)
	})
	result := make(chan error, 1)
	go func() {
		_, e := f.service.Sync(context.Background(), f.wid, f.user, Request{APIKey: key("private")})
		result <- e
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("actual TLS request not entered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if e := f.service.Close(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-result:
		if e == nil {
			t.Fatal("closed request succeeded")
		}
	case <-ctx.Done():
		t.Fatal("Close did not join operation")
	}
	select {
	case <-disconnected:
	case <-ctx.Done():
		t.Fatal("owned request transport not canceled")
	}
	if _, e := f.service.Sync(context.Background(), f.wid, f.user, Request{APIKey: key("private")}); e == nil {
		t.Fatal("closed admission accepted")
	}
	var n int
	if e := f.store.Reader.QueryRow("SELECT COUNT(*) FROM workspaces").Scan(&n); e != nil || n != 1 {
		t.Fatal("borrowed store closed", n, e)
	}
}
func TestSourceSyncConcreteConstructorAndCompleteBudget(t *testing.T) {
	f := privateFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Error("constructor reached upstream") })
	if f.hits.Load() != 0 || !f.service.UsesRepository(f.repo) || !f.service.UsesStore(f.store) {
		t.Fatal("inert shared binding")
	}
	client := f.service.client()
	defer client.CloseIdleConnections()
	tr := client.Transport.(*http.Transport)
	if client.Timeout != 30*time.Second || tr.TLSHandshakeTimeout != 0 || tr.ResponseHeaderTimeout != 0 || !tr.DisableCompression {
		t.Fatal("source complete request budget")
	}
	wrong, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "other.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer wrong.Close()
	if _, e = New(Options{Context: context.Background(), Store: wrong, Repository: f.repo, Secrets: f.secrets}); e == nil {
		t.Fatal("foreign store accepted")
	}
	insecure := http.DefaultTransport.(*http.Transport).Clone()
	insecure.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	if _, e = New(Options{Context: context.Background(), Store: f.store, Repository: f.repo, Secrets: f.secrets, Transport: insecure}); e == nil {
		t.Fatal("unverified TLS accepted")
	}
	for code, want := range map[int]string{413: "413 Payload Too Large", 414: "414 URI Too Long", 416: "416 Range Not Satisfiable", 499: "499 <unknown status code>"} {
		if got := statusDisplay(code); got != want {
			t.Fatal(got, want)
		}
	}
}

func TestSourceSyncResultRetainsArbitraryRawValueNumbers(t *testing.T) {
	got, e := orderedjson.Marshal(Result{Collections: []any{float64(1), []any{float64(2)}}, Environments: []any{}, Failed: []Failure{}, Remembered: false})
	want := `{"collections":[1.0,[2.0]],"environments":[],"failed":[],"remembered":false}`
	if e != nil || string(got) != want {
		t.Fatal("source arbitrary Value response", string(got), e)
	}
}
