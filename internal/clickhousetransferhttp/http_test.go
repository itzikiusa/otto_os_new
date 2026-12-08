package clickhousetransferhttp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	transfer "otto/internal/clickhousetransfer"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/mongodb"
	"otto/internal/dbdrivers/mysql"
	"otto/internal/dbdrivers/postgres"
	"otto/internal/dbdrivers/redis"
	"otto/internal/dbviewer"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/state"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func actualTransferService(t *testing.T, peer string) (*transfer.Service, *state.Store, string, string, string, *dbviewer.Service) {
	t.Helper()
	binary := os.Getenv("OTTO_SQL_AST_TEST_BINARY")
	if binary == "" {
		binary = "/Users/otto-dev/claude_ade_new/.cache/rust/sql-ast/debug/otto-sql-ast"
	}
	if _, e := os.Stat(binary); e != nil {
		t.Fatalf("owned syntax worker unavailable: %v", e)
	}
	parser, e := sqlast.NewClient(sqlast.ClientOptions{Executable: binary, RequestTimeout: 5 * time.Second, IdleTimeout: time.Second, QueueCapacity: 8})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = parser.Close() })
	root := t.TempDir()
	store, e := state.Open(context.Background(), filepath.Join(root, "state.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = store.Close() })
	user, e := identity.New(store).Create(context.Background(), "owner", "private-fixture-hash", "owner", true)
	if e != nil {
		t.Fatal(e)
	}
	other, e := identity.New(store).Create(context.Background(), "denied", "private-fixture-hash", "denied", false)
	if e != nil {
		t.Fatal(e)
	}
	ch, e := clickhouse.New(parser)
	if e != nil {
		t.Fatal(e)
	}
	my, e := mysql.New(parser)
	if e != nil {
		t.Fatal(e)
	}
	pg, e := postgres.New(parser)
	if e != nil {
		t.Fatal(e)
	}
	rd, e := redis.New()
	if e != nil {
		t.Fatal(e)
	}
	registry, e := dbviewer.NewRegistry(my, rd, mongodb.New(parser), ch, pg)
	if e != nil {
		t.Fatal(e)
	}
	db, e := dbviewer.New(store, dbviewer.Options{Registry: registry, Secrets: secrets.NewFileStore(filepath.Join(root, "secrets")), Parser: parser})
	if e != nil {
		t.Fatal(e)
	}
	u, _ := url.Parse(peer)
	port, _ := strconv.Atoi(u.Port())
	params, _ := json.Marshal(map[string]any{"host": u.Hostname(), "port": port, "transport": "http", "user": "default"})
	conn, e := connectionsrepo.New(store).Create(context.Background(), connectionsrepo.NewConnection{Name: "owned HTTP ClickHouse peer", Kind: connectionsrepo.Clickhouse, Params: params, CreatedBy: user.ID})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = db.CloseConnection(context.Background(), conn.ID) })
	spools, e := transfer.NewSpooler(filepath.Join(root, "spool"), 1024)
	if e != nil {
		t.Fatal(e)
	}
	urls, e := transfer.NewURLTransport(&http.Client{})
	if e != nil {
		t.Fatal(e)
	}
	svc, e := transfer.New(transfer.Options{Database: db, Store: store, URLs: urls, Spools: spools})
	if e != nil {
		t.Fatal(e)
	}
	return svc, store, conn.ID, user.ID, other.ID, db
}
func framedPeer(t *testing.T, payload []byte, fail bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		query := r.URL.Query().Get("query") + string(raw)
		if strings.Contains(query, "output_format_json_map_as_array_of_tuples") {
			_, _ = io.WriteString(w, "0\n")
			return
		}
		if strings.Contains(query, "getSetting('readonly')") {
			_, _ = io.WriteString(w, "1\n")
			return
		}
		if strings.Contains(query, "system.formats") {
			_, _ = io.WriteString(w, `{"meta":[{"name":"name","type":"String"},{"name":"is_input","type":"UInt8"},{"name":"is_output","type":"UInt8"}],"data":[["RowBinary",1,1]],"rows":1}`)
			return
		}
		if strings.Contains(query, "system.settings") {
			_, _ = io.WriteString(w, `{"meta":[{"name":"name","type":"String"}],"data":[["framing_output_format"]],"rows":1}`)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson; charset=UTF-8; payload=base64")
		_, _ = io.WriteString(w, `{"packet":"data","data":"`+base64.StdEncoding.EncodeToString(payload)+`"}`+"\n")
		if fail {
			_, _ = io.WriteString(w, `{"packet":"exception","exception":{"code":395,"message":"private upstream failure"}}`+"\n")
			return
		}
		_, _ = io.WriteString(w, `{"packet":"progress","progress":{"read_rows":"1","read_bytes":"4","result_rows":"1","result_bytes":"4","elapsed_ns":"100"}}`+"\n")
	}))
}

func TestAuthenticatedFormatContractAndPermissionBeforeRemoteIO(t *testing.T) {
	var calls atomic.Int32
	peer := framedPeer(t, []byte{0xff, 0, 1, 2}, false)
	defer peer.Close()
	counted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); peer.Config.Handler.ServeHTTP(w, r) }))
	defer counted.Close()
	svc, store, conn, user, other, db := actualTransferService(t, counted.URL)
	defer svc.Close()
	repo := auth.New(store)
	token, e := repo.Issue(context.Background(), user)
	if e != nil {
		t.Fatal(e)
	}
	denied, e := repo.Issue(context.Background(), other)
	if e != nil {
		t.Fatal(e)
	}
	resolve := func(r *http.Request) (auth.Context, error) {
		actor, e := repo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: false}))
		return actor, e
	}
	guard := func(r *http.Request, a auth.Context) error {
		current, e := identity.New(store).Get(r.Context(), a.EffectiveUser.ID)
		if e != nil {
			return e
		}
		if current.Disabled {
			return core.Error{Kind: core.Forbidden, Detail: "account disabled"}
		}
		return access.NewGrantsRepo(store).CheckGlobal(r.Context(), current, access.Database, access.View, "Database feature access required")
	}
	options := Options{Service: svc, Database: db, Store: store, Resolve: resolve, Authorize: guard, Home: t.TempDir()}
	if _, e := New(Options{}); e == nil {
		t.Fatal("missing real services accepted")
	}
	bad := options
	bad.Authorize = nil
	if _, e := New(bad); e == nil {
		t.Fatal("missing central policy accepted")
	}
	h, e := New(options)
	if e != nil {
		t.Fatal(e)
	}
	request := func(method, path, body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	path := "/api/v1/connections/" + conn + "/db/transfers/formats"
	deniedResponse := request("GET", path, "", denied)
	if deniedResponse.Code != 403 || calls.Load() != 0 {
		t.Fatalf("denied formats remote I/O status%d calls%d", deniedResponse.Code, calls.Load())
	}
	got := request("GET", path, "", token)
	if got.Code != 200 || !strings.Contains(got.Body.String(), `"name":"RowBinary"`) || !strings.Contains(got.Body.String(), `"input":true`) || strings.Contains(got.Body.String(), `"Input"`) {
		t.Fatalf("explicit DTO contract %d %s", got.Code, got.Body.String())
	}
	before := calls.Load()
	invalid := request("POST", "/api/v1/connections/"+conn+"/db/transfers/export", `{"database":"default","statement":"SELECT 1","format":"RowBinary","destination":{"kind":"url","url":"http://127.0.0.1:1/private","method":"GET"}}`, token)
	if invalid.Code != 400 || calls.Load() != before {
		t.Fatalf("wrong URL method reached query I/O %d %s", invalid.Code, invalid.Body.String())
	}
}

type fixture struct {
	h                                http.Handler
	o                                Options
	conn, user, other, token, denied string
	repo                             *auth.Repo
}

func authenticatedFixture(t *testing.T, peer string) fixture {
	t.Helper()
	svc, store, conn, user, other, db := actualTransferService(t, peer)
	t.Cleanup(func() { _ = svc.Close() })
	repo := auth.New(store)
	token, e := repo.Issue(context.Background(), user)
	if e != nil {
		t.Fatal(e)
	}
	denied, e := repo.Issue(context.Background(), other)
	if e != nil {
		t.Fatal(e)
	}
	o := Options{Service: svc, Database: db, Store: store, Home: t.TempDir(), Resolve: func(r *http.Request) (auth.Context, error) {
		actor, e := repo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: false}))
		return actor, e
	}, Authorize: func(r *http.Request, a auth.Context) error {
		current, e := identity.New(store).Get(r.Context(), a.EffectiveUser.ID)
		if e != nil {
			return e
		}
		if current.Disabled {
			return core.Error{Kind: core.Forbidden, Detail: "account disabled"}
		}
		return access.NewGrantsRepo(store).CheckGlobal(r.Context(), current, access.Database, access.View, "Database feature access required")
	}}
	h, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	return fixture{h: h, o: o, conn: conn, user: user, other: other, token: token, denied: denied, repo: repo}
}
func (f fixture) request(method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func TestBrowserExportCompletionAndFailureNeverPublishPrefix(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(strconv.FormatBool(fail), func(t *testing.T) {
			peer := framedPeer(t, []byte{0xff, 0, 1, 2}, fail)
			defer peer.Close()
			f := authenticatedFixture(t, peer.URL)
			w := f.request("POST", "/api/v1/connections/"+f.conn+"/db/transfers/export", `{"database":"default","statement":"SELECT toUInt32(33620223)","format":"RowBinary","destination":{"kind":"download"}}`, f.token)
			if fail {
				if w.Code != 502 || strings.Contains(w.Body.String(), string([]byte{0xff, 0, 1, 2})) {
					t.Fatalf("failed export published browser bytes %d %x", w.Code, w.Body.Bytes())
				}
			} else if w.Code != 200 || w.Body.String() != string([]byte{0xff, 0, 1, 2}) || w.Result().Trailer.Get("X-Otto-Transfer-Completion") != "framed-final-progress" {
				t.Fatalf("browser artifact completion %d %x %v", w.Code, w.Body.Bytes(), w.Result().Trailer)
			}
		})
	}
}
func TestAsyncHTTPJobOwnerPrivacyOriginalCredentialAndSensitiveInput(t *testing.T) {
	peer := framedPeer(t, []byte{0xff, 0, 1, 2}, false)
	defer peer.Close()
	f := authenticatedFixture(t, peer.URL)
	var got []byte
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got, _ = io.ReadAll(r.Body) }))
	defer dest.Close()
	raw, _ := json.Marshal(map[string]any{"database": "default", "statement": "SELECT toUInt32(33620223)", "format": "RowBinary", "destination": map[string]any{"kind": "url", "url": dest.URL + "?X-Amz-Signature=fixture-sensitive", "method": "PUT", "headers": map[string]string{"x-private": "fixture-header"}}})
	w := f.request("POST", "/api/v1/connections/"+f.conn+"/db/transfers/export", string(raw), f.token)
	var job transfer.Job
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &job) != nil || job.ID == "" {
		t.Fatalf("async response %d %s", w.Code, w.Body.String())
	}
	path := "/api/v1/db/transfers/" + job.ID
	deadline := time.Now().Add(5 * time.Second)
	for {
		w = f.request("GET", path, "", f.token)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &job) != nil {
			t.Fatalf("job lookup %d %s", w.Code, w.Body.String())
		}
		if job.State == transfer.JobSucceeded {
			break
		}
		if job.State == transfer.JobFailed || time.Now().After(deadline) {
			t.Fatalf("async export did not succeed %+v", job)
		}
		time.Sleep(time.Millisecond)
	}
	if string(got) != string([]byte{0xff, 0, 1, 2}) {
		t.Fatalf("async artifact %x", got)
	}
	if strings.Contains(w.Body.String(), "fixture-sensitive") || strings.Contains(w.Body.String(), "fixture-header") || strings.Contains(w.Body.String(), dest.URL) {
		t.Fatal("sensitive incoming URL/headers serialized in job")
	}
	if _, e := f.o.Store.Writer.Exec("INSERT INTO user_feature_grants(user_id,feature,capability)VALUES(?,'database','view')", f.other); e != nil {
		t.Fatal(e)
	}
	denied := f.request("GET", path, "", f.denied)
	if denied.Code != 404 {
		t.Fatalf("nonowner job privacy %d %s", denied.Code, denied.Body.String())
	}
	if e := f.repo.Revoke(context.Background(), f.token); e != nil {
		t.Fatal(e)
	}
	if revoked := f.request("POST", path+"/cancel", "", f.token); revoked.Code != 401 {
		t.Fatalf("revoked token controlled job %d", revoked.Code)
	}
}

func TestExplicitDTOValidationPrecedesRemoteIO(t *testing.T) {
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); _, _ = io.WriteString(w, "unexpected I/O") }))
	defer peer.Close()
	f := authenticatedFixture(t, peer.URL)
	path := "/api/v1/connections/" + f.conn + "/db/transfers/export"
	for _, body := range []string{
		`{"database":"default","statement":"SELECT 1","format":"RowBinary","settings":{"readonly":"0"},"destination":{"kind":"download"}}`,
		`{"database":"default","statement":"SELECT 1","format":"RowBinary","columns":[1],"destination":{"kind":"download"}}`,
		`{"database":"default","statement":"SELECT 1","format":"RowBinary","destination":{"kind":"url","url":"http://127.0.0.1:1/private","method":"PUT","local_path":"/private"}}`,
		`{"Database":"default","statement":"SELECT 1","format":"RowBinary","destination":{"kind":"download"}}`,
		`{"database":"default","statement":"SELECT 1","format":"RowBinary","query_id":"caller-must-not-control","destination":{"kind":"download"}}`,
	} {
		w := f.request("POST", path, body, f.token)
		if w.Code != 400 || calls.Load() != 0 {
			t.Fatalf("invalid DTO reached I/O status%d calls%d response%s", w.Code, calls.Load(), w.Body.String())
		}
	}
	r := httptest.NewRequest("POST", path, strings.NewReader(`{}`))
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatalf("JSON media rejection %d", w.Code)
	}
	w = f.request("POST", path, strings.Repeat(" ", 2*1024*1024+1), f.token)
	if w.Code != 413 {
		t.Fatalf("JSON body cap %d", w.Code)
	}
}

type countedBody struct {
	io.Reader
	read   atomic.Int64
	closed atomic.Bool
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, e := b.Reader.Read(p)
	b.read.Add(int64(n))
	return n, e
}
func (b *countedBody) Close() error { b.closed.Store(true); return nil }
func TestMultipartUploadBoundDoesNotDrainRejectedArtifact(t *testing.T) {
	peer := framedPeer(t, nil, false)
	defer peer.Close()
	f := authenticatedFixture(t, peer.URL)
	var encoded bytes.Buffer
	form := multipart.NewWriter(&encoded)
	meta, e := form.CreateFormField("request")
	if e != nil {
		t.Fatal(e)
	}
	_, _ = io.WriteString(meta, `{"database":"default","table":"fixture","format":"RowBinary","source":{"kind":"upload"},"confirm_write":true}`)
	file, e := form.CreateFormFile("file", "private.bin")
	if e != nil {
		t.Fatal(e)
	}
	_, _ = file.Write(bytes.Repeat([]byte{0xff}, 128*1024))
	_ = form.Close()
	body := &countedBody{Reader: bytes.NewReader(encoded.Bytes())}
	r := httptest.NewRequest("POST", "/api/v1/connections/"+f.conn+"/db/transfers/upload", body)
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code == 200 || body.read.Load() > 16*1024 || !body.closed.Load() {
		t.Fatalf("rejected upload drained beyond bound: status%d read%d closed%v", w.Code, body.read.Load(), body.closed.Load())
	}
}

func TestHostPathExportPublishesOnlyVerifiedArtifactAndRetainsPermissions(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(strconv.FormatBool(fail), func(t *testing.T) {
			peer := framedPeer(t, []byte{0xff, 0, 1, 2}, fail)
			defer peer.Close()
			f := authenticatedFixture(t, peer.URL)
			parent := filepath.Join(t.TempDir(), "new-parent")
			path := filepath.Join(parent, "raw.bin")
			raw, _ := json.Marshal(map[string]any{"database": "default", "statement": "SELECT toUInt32(33620223)", "format": "RowBinary", "destination": map[string]any{"kind": "local_path", "local_path": path}})
			route := "/api/v1/connections/" + f.conn + "/db/transfers/export"
			w := f.request("POST", route, string(raw), f.token)
			if fail {
				if w.Code != 502 {
					t.Fatalf("upstream local failure reclassified %d %s", w.Code, w.Body.String())
				}
				if _, e := os.Stat(parent); !os.IsNotExist(e) {
					t.Fatal("failed query touched host destination")
				}
				return
			}
			got, e := os.ReadFile(path)
			if w.Code != 200 || e != nil || string(got) != string([]byte{0xff, 0, 1, 2}) {
				t.Fatalf("local publication %d %x %v %s", w.Code, got, e, w.Body.String())
			}
			if w = f.request("POST", route, string(raw), f.token); w.Code != 409 {
				t.Fatalf("local overwrite refusal %d %s", w.Code, w.Body.String())
			}
			if _, e = f.o.Store.Writer.Exec("INSERT INTO user_feature_grants(user_id,feature,capability)VALUES(?,'database','edit')", f.other); e != nil {
				t.Fatal(e)
			}
			w = f.request("POST", route, string(raw), f.denied)
			if w.Code != 403 {
				t.Fatalf("nonroot host path policy %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestRevokedOriginalCredentialInterruptsBlockedBrowserDownload(t *testing.T) {
	payload := bytes.Repeat([]byte{0xff, 0, 1, 2}, 4*1024*1024)
	peer := framedPeer(t, payload, false)
	defer peer.Close()
	f := authenticatedFixture(t, peer.URL)
	urls, e := transfer.NewURLTransport(&http.Client{})
	if e != nil {
		t.Fatal(e)
	}
	spools, e := transfer.NewSpooler(filepath.Join(t.TempDir(), "spool"), 32*1024*1024)
	if e != nil {
		t.Fatal(e)
	}
	service, e := transfer.New(transfer.Options{Database: f.o.Database, Store: f.o.Store, URLs: urls, Spools: spools})
	if e != nil {
		t.Fatal(e)
	}
	defer service.Close()
	f.o.Service = service
	f.h, e = New(f.o)
	if e != nil {
		t.Fatal(e)
	}
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(finished); f.h.ServeHTTP(w, r) }))
	defer server.Close()
	r, e := http.NewRequest("POST", server.URL+"/api/v1/connections/"+f.conn+"/db/transfers/export", strings.NewReader(`{"database":"default","statement":"SELECT toUInt32(33620223)","format":"RowBinary","destination":{"kind":"download"}}`))
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", "application/json")
	response, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("download response %d", response.StatusCode)
	}
	if e = f.repo.Revoke(context.Background(), f.token); e != nil {
		t.Fatal(e)
	}
	// Keep the real TCP response unread so its socket applies backpressure.
	select {
	case <-finished:
		partial, readErr := io.ReadAll(response.Body)
		if readErr == nil || len(partial) >= len(payload) || response.Trailer.Get("X-Otto-Transfer-Completion") != "" {
			t.Fatalf("cancelled binary download reported successful EOF: bytes%d err%v trailer%v", len(partial), readErr, response.Trailer)
		}
	case <-time.After(3 * time.Second):
		t.Error("revoked download remained blocked in actual HTTP writer")
	}
	_ = response.Body.Close()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP handler did not join after client close")
	}
}

func TestMultipartUploadPreservesRawArtifactAndExplicitDTO(t *testing.T) {
	var artifact []byte
	base := framedPeer(t, nil, false)
	defer base.Close()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(string(raw), "INSERT INTO ") {
			if at := bytes.IndexByte(raw, '\n'); at >= 0 {
				artifact = append([]byte(nil), raw[at+1:]...)
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		base.Config.Handler.ServeHTTP(w, r)
	}))
	defer peer.Close()
	f := authenticatedFixture(t, peer.URL)
	var encoded bytes.Buffer
	form := multipart.NewWriter(&encoded)
	meta, _ := form.CreateFormField("request")
	_, _ = io.WriteString(meta, `{"database":"default","table":"fixture","format":"RowBinary","input_encoding":"identity","source":{"kind":"upload"},"confirm_write":true}`)
	file, _ := form.CreateFormFile("file", "ignored-path.bin")
	_, _ = file.Write([]byte{0xff, 0, 1, 2})
	_ = form.Close()
	r := httptest.NewRequest("POST", "/api/v1/connections/"+f.conn+"/db/transfers/upload", &encoded)
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 200 || string(artifact) != string([]byte{0xff, 0, 1, 2}) || !strings.Contains(w.Body.String(), `"bytes":4`) || strings.Contains(w.Body.String(), `"QueryID"`) {
		t.Fatalf("multipart byte/DTO contract %d %s data%x", w.Code, w.Body.String(), artifact)
	}
}

func TestHomeExpansionPreservesSourceSymlinkDotDotResolution(t *testing.T) {
	peer := framedPeer(t, []byte{0xff, 0, 1, 2}, false)
	defer peer.Close()
	f := authenticatedFixture(t, peer.URL)
	outside := t.TempDir()
	child := filepath.Join(outside, "child")
	if e := os.Mkdir(child, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(child, filepath.Join(f.o.Home, "alias")); e != nil {
		t.Fatal(e)
	}
	w := f.request("POST", "/api/v1/connections/"+f.conn+"/db/transfers/export", `{"database":"default","statement":"SELECT toUInt32(33620223)","format":"RowBinary","destination":{"kind":"local_path","local_path":"~/alias/../raw.bin"}}`, f.token)
	raw, e := os.ReadFile(filepath.Join(outside, "raw.bin"))
	if w.Code != 200 || e != nil || string(raw) != string([]byte{0xff, 0, 1, 2}) {
		t.Fatalf("home path changed OS symlink semantics status%d data%x error%v", w.Code, raw, e)
	}
	if _, e := os.Stat(filepath.Join(f.o.Home, "raw.bin")); !os.IsNotExist(e) {
		t.Fatal("home expansion cleaned symlink parent traversal")
	}
}

func TestRevokedOriginalCredentialInterruptsIdleMultipartInput(t *testing.T) {
	base := framedPeer(t, nil, false)
	defer base.Close()
	arrived := make(chan struct{}, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first := make([]byte, 1024)
		n, _ := r.Body.Read(first)
		first = first[:n]
		if strings.HasPrefix(string(first), "INSERT INTO ") {
			select {
			case arrived <- struct{}{}:
			default:
			}
			_, _ = io.Copy(io.Discard, r.Body)
			return
		}
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(first), r.Body))
		base.Config.Handler.ServeHTTP(w, r)
	}))
	defer peer.Close()
	f := authenticatedFixture(t, peer.URL)
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(done); f.h.ServeHTTP(w, r) }))
	defer server.Close()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	form := multipart.NewWriter(writer)
	release := make(chan struct{})
	defer close(release)
	go func() {
		meta, e := form.CreateFormField("request")
		if e != nil {
			return
		}
		_, _ = io.WriteString(meta, `{"database":"default","table":"fixture","format":"RowBinary","source":{"kind":"upload"},"confirm_write":true}`)
		if _, e = form.CreateFormFile("file", "idle.bin"); e != nil {
			return
		}
		<-release
		_ = form.Close()
		_ = writer.Close()
	}()
	request, e := http.NewRequest("POST", server.URL+"/api/v1/connections/"+f.conn+"/db/transfers/upload", reader)
	if e != nil {
		t.Fatal(e)
	}
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+f.token)
	received := make(chan struct{})
	go func() {
		response, _ := http.DefaultClient.Do(request)
		if response != nil {
			_ = response.Body.Close()
		}
		close(received)
	}()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("actual DB stream did not begin")
	}
	if e = f.repo.Revoke(context.Background(), f.token); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Error("revoked multipart input remained blocked in HTTP read")
	}
	_ = writer.Close()
	_ = reader.Close()
	select {
	case <-received:
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP client did not join")
	}
}

func TestLocalImportWriteGuardPrecedesHostFileOpen(t *testing.T) {
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer peer.Close()
	f := authenticatedFixture(t, peer.URL)
	if _, e := f.o.Store.Writer.Exec("UPDATE connections SET read_only=1 WHERE id=?", f.conn); e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(map[string]any{"database": "default", "table": "fixture", "format": "RowBinary", "confirm_write": false, "source": map[string]any{"kind": "local_path", "local_path": filepath.Join(t.TempDir(), "must-not-open")}})
	w := f.request("POST", "/api/v1/connections/"+f.conn+"/db/transfers/import", string(raw), f.token)
	if w.Code != 403 || calls.Load() != 0 {
		t.Fatalf("host file open or native I/O preceded actual write guard %d calls%d %s", w.Code, calls.Load(), w.Body.String())
	}
}

func TestPresignedLifetimeValidatedAtDTOBoundary(t *testing.T) {
	for _, seconds := range []uint64{604801} {
		q := Request{Database: "default", Statement: "SELECT 1", Format: "RowBinary", Destination: &Endpoint{Kind: "s3", AccountID: "configured-account", Bucket: "bucket", Key: "key", Mode: "presigned-put", ExpiresIn: seconds}}
		if e := q.validate(false); e == nil {
			t.Fatalf("invalid AWS presigned lifetime%d admitted before query", seconds)
		}
	}
}

func TestZeroLifetimeRetainsActualAccountServiceDefault(t *testing.T) {
	// aws.Service.PresignURL defaults zero to3600 before pure SignS3URL. This
	// additive boundary must preserve that actual account API, not reject zero.
	q := Request{Database: "default", Statement: "SELECT 1", Format: "RowBinary", Destination: &Endpoint{Kind: "s3", AccountID: "configured-account", Bucket: "bucket", Key: "key", Mode: "presigned-put", ExpiresIn: 0}}
	if e := q.validate(false); e != nil {
		t.Fatalf("source default lifetime rejected at HTTP boundary: %v", e)
	}
}
