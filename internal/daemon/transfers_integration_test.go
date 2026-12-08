package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	transfer "otto/internal/clickhousetransfer"
	"otto/internal/connectionsrepo"
	"otto/internal/hostguard"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/sqlast"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type transferFixture struct {
	boot              *bootFixture
	runtime           *transferRuntime
	handler           http.Handler
	connection, token string
	peerCalls         *atomic.Int32
}

// Keep the original framed body without materializing its whole base64 string
// or Go-quoted copy. Buffering bounds writes while retaining streaming payloads.
func writeTransferProtocolFrames(w io.Writer, payload []byte) {
	buffer := bufio.NewWriterSize(w, 64*1024)
	_, _ = io.WriteString(buffer, "{\"packet\":\"data\",\"data\":\"")
	encoder := base64.NewEncoder(base64.StdEncoding, buffer)
	_, _ = encoder.Write(payload)
	_ = encoder.Close()
	_, _ = io.WriteString(buffer, "\"}\n")
	fmt.Fprintf(buffer, "{\"packet\":\"progress\",\"progress\":{\"read_rows\":\"1\",\"read_bytes\":%q,\"result_rows\":\"1\",\"result_bytes\":%q,\"elapsed_ns\":\"100\"}}\n", strconv.Itoa(len(payload)), strconv.Itoa(len(payload)))
	_ = buffer.Flush()
}

func transferProtocolPeer(t *testing.T, payload []byte) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		query := r.URL.Query().Get("query") + string(raw)
		switch {
		case strings.Contains(query, "output_format_json_map_as_array_of_tuples"):
			io.WriteString(w, "0\n")
			return
		case strings.Contains(query, "getSetting('readonly')"):
			io.WriteString(w, "0\n")
			return
		case strings.Contains(query, "system.formats"):
			io.WriteString(w, `{"meta":[{"name":"name","type":"String"},{"name":"is_input","type":"UInt8"},{"name":"is_output","type":"UInt8"}],"data":[["RowBinary",1,1]],"rows":1}`)
			return
		case strings.Contains(query, "system.settings"):
			io.WriteString(w, `{"meta":[{"name":"name","type":"String"}],"data":[["framing_output_format"]],"rows":1}`)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson; charset=UTF-8; payload=base64")
		writeTransferProtocolFrames(w, payload)
	}))
}
func composedTransferFixture(t *testing.T, payload []byte, maximum int64) *transferFixture {
	t.Helper()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Secrets = secrets.NewFileStore(filepath.Join(home, "private-secrets"))
		o.SQLWorkerPath = databaseWorkerFixture(t)
	})
	owner, token := seedAccount(t, f, "transfer-root", true)
	peer := transferProtocolPeer(t, payload)
	t.Cleanup(peer.Close)
	calls := &atomic.Int32{}
	counted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); peer.Config.Handler.ServeHTTP(w, r) }))
	t.Cleanup(counted.Close)
	u, _ := url.Parse(counted.URL)
	port, _ := strconv.Atoi(u.Port())
	params, _ := json.Marshal(map[string]any{"host": u.Hostname(), "port": port, "transport": "http", "user": "default"})
	c, err := connectionsrepo.New(f.store).Create(context.Background(), connectionsrepo.NewConnection{Name: "private ClickHouse protocol peer", Kind: connectionsrepo.Clickhouse, Params: params, CreatedBy: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := composeTransfers(context.Background(), f.store, auth.New(f.store), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.database, f.app.aws, f.options, maximum)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(); err != nil {
			t.Error(err)
		}
	})
	hostOptions := f.options.HostOptions
	hostOptions.Settings = decodedSettings{repo: settings.New(f.store)}
	guard := hostguard.New(hostOptions)
	h := guard.CORS(guard.Middleware(dispatchTransfers(f.app.handler, runtime)))
	return &transferFixture{f, runtime, h, c.ID, token, calls}
}
func TestDaemonTransfersFormatsNeedsActualMountedAuthentication(t *testing.T) {
	t.Parallel()
	f := composedTransferFixture(t, []byte{0xff, 0, 1, 2}, 1024)
	path := "/api/v1/connections/" + f.connection + "/db/transfers/formats"
	status(t, call(t, f.handler, "GET", path, "", "", nil), 401)
	if f.peerCalls.Load() != 0 {
		t.Fatal("unauthenticated metadata contacted protocol peer")
	}
	w := call(t, f.handler, "GET", path, "", f.token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"name":"RowBinary"`) || !strings.Contains(w.Body.String(), `"input":true`) {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.handler, "HEAD", path, "", f.token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD metadata body")
	}
	w = call(t, f.handler, "BREW", path, "", f.token, nil)
	status(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(w.Header())
	}
}
func TestDaemonTransfersRealBinaryDownloadAndExplicitSpoolCap(t *testing.T) {
	t.Parallel()
	payload := []byte{0xff, 0, 1, 2, 0xfe}
	f := composedTransferFixture(t, payload, 1024)
	body := `{"database":"default","statement":"SELECT 1","format":"RowBinary","destination":{"kind":"download"}}`
	w := call(t, f.handler, "POST", "/api/v1/connections/"+f.connection+"/db/transfers/export", body, f.token, nil)
	status(t, w, 200)
	if !bytes.Equal(w.Body.Bytes(), payload) || w.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("artifact %x %s", w.Body.Bytes(), w.Header())
	}
	if w.Result().Trailer.Get("X-Otto-Transfer-Completion") != "framed-final-progress" {
		t.Fatal("missing verified completion trailer", w.Result().Trailer)
	}
	files, err := os.ReadDir(f.runtime.spoolRoot)
	if err != nil || len(files) != 0 {
		t.Fatal("owned spool not removed", files, err)
	}
	small := composedTransferFixture(t, payload, 4)
	w = call(t, small.handler, "POST", "/api/v1/connections/"+small.connection+"/db/transfers/export", body, small.token, nil)
	if w.Code == 200 || bytes.Equal(w.Body.Bytes(), payload) {
		t.Fatalf("explicit artifact limit bypass %d %x", w.Code, w.Body.Bytes())
	}
	files, err = os.ReadDir(small.runtime.spoolRoot)
	if err != nil || len(files) != 0 {
		t.Fatal("failed spool retained", files, err)
	}
}
func TestDaemonTransfersArbitraryPrivateURLIsGuardedAndJobOwned(t *testing.T) {
	t.Parallel()
	f := composedTransferFixture(t, []byte("private-binary"), 1024)
	var puts atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { puts.Add(1); w.WriteHeader(200) }))
	defer target.Close()
	body, _ := json.Marshal(map[string]any{"database": "default", "statement": "SELECT 1", "format": "RowBinary", "destination": map[string]string{"kind": "url", "url": target.URL + "/private?signature=SYNTHETIC_SECRET", "method": "PUT"}})
	w := call(t, f.handler, "POST", "/api/v1/connections/"+f.connection+"/db/transfers/export", string(body), f.token, nil)
	status(t, w, 202)
	var job transfer.Job
	if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil || job.ID == "" {
		t.Fatal(w.Body.String(), err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		w = call(t, f.handler, "GET", "/api/v1/db/transfers/"+job.ID, "", f.token, nil)
		status(t, w, 200)
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		if job.State == transfer.JobFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("guarded URL job did not fail", w.Body.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if puts.Load() != 0 || strings.Contains(w.Body.String(), "SYNTHETIC_SECRET") || strings.Contains(w.Body.String(), target.URL) {
		t.Fatal("private URL contacted or exposed", puts.Load(), w.Body.String())
	}
	other, token := seedAccount(t, f.boot, "transfer-other", false)
	if err := access.NewGrantsRepo(f.boot.store).SetGrants(context.Background(), other.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/db/transfers/"+job.ID, "", token, nil), 404)
}

func TestDaemonTransfersExplicitBudgetAndOwnedCleanupPreserveBorrowedServices(t *testing.T) {
	t.Parallel()
	for _, maximum := range []int64{0, -1} {
		if r, err := composeTransfers(context.Background(), nil, nil, authRoutePolicy{}, nil, nil, BootOptions{}, maximum); err == nil || r != nil || !strings.Contains(err.Error(), "explicitly positive") {
			t.Fatal("implicit artifact budget", r, err)
		}
	}
	f := composedTransferFixture(t, []byte("artifact"), 1024)
	st, err := os.Stat(f.runtime.spoolRoot)
	if err != nil || st.Mode().Perm() != 0700 {
		t.Fatal("owned spool permissions", st, err)
	}
	sentinel := filepath.Join(f.runtime.spoolRoot, "unowned-sentinel")
	if err := os.WriteFile(sentinel, []byte("preserve existing work"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.runtime.Close(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(sentinel); err != nil || string(b) != "preserve existing work" {
		t.Fatal("unowned spool file removed", string(b), err)
	}
	if _, err := f.boot.app.database.syntax.Parse(context.Background(), sqlast.Generic, "SELECT 1"); err != nil {
		t.Fatal("borrowed database parser closed", err)
	}
	status(t, call(t, f.boot.app.handler, "GET", "/api/v1/aws/status", "", f.token, nil), 200)
	if err := f.boot.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("borrowed store closed", err)
	}
}
func TestDaemonTransfersPartialConstructorPreservesExistingProfileEntry(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Secrets = secrets.NewFileStore(filepath.Join(home, "private-secrets"))
		o.SQLWorkerPath = databaseWorkerFixture(t)
	})
	dir, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "transfers")
	// The app now mounts transfers during boot. Retire its empty owned fixture
	// spool and preserve the directory before arranging this constructor-failure
	// case; the borrowed database/AWS services remain live for the assertions.
	if err := f.app.transfers.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+"-inactive-fixture"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("existing private fixture entry"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := composeTransfers(context.Background(), f.store, auth.New(f.store), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.database, f.app.aws, f.options, 1024)
	if err == nil || r != nil {
		t.Fatal("constructor accepted file as spool parent", r, err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "existing private fixture entry" {
		t.Fatal("failed constructor damaged profile", string(b), err)
	}
	if _, err := f.app.database.syntax.Parse(context.Background(), sqlast.Generic, "SELECT 1"); err != nil {
		t.Fatal("constructor failure closed borrowed parser", err)
	}
}

func TestDaemonTransfersActualPrivateS3AccountKeepsSignedTransport(t *testing.T) {
	t.Parallel()
	payload := []byte{0xff, 0, 1, 2}
	f := composedTransferFixture(t, payload, 1024)
	type received struct {
		uri, method, host, algorithm, token string
		body                                []byte
	}
	receivedRequest := make(chan received, 1)
	var putCount atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Actual AWS account creation can launch a best-effort identity probe. This
		// private S3 peer refuses other services; it never fabricates STS identity.
		if r.Method != "PUT" {
			w.WriteHeader(400)
			return
		}
		b, _ := io.ReadAll(r.Body)
		putCount.Add(1)
		select {
		case receivedRequest <- received{r.RequestURI, r.Method, r.Host, r.URL.Query().Get("X-Amz-Algorithm"), r.URL.Query().Get("X-Amz-Security-Token"), b}:
		default:
			t.Error("duplicate private S3 PUT")
		}
		w.WriteHeader(200)
	}))
	defer func() { target.CloseClientConnections(); target.Close() }()
	accountBody, _ := json.Marshal(map[string]string{"name": "private S3 transfer account", "auth_mode": "access_keys", "access_key_id": "AKIAFIXTUREONLY", "secret_access_key": "synthetic-private-key", "session_token": "synthetic-session-token", "region": "us-east-1", "endpoint_url": target.URL + "/escaped%2Fprefix?tenant=one"})
	w := call(t, f.boot.app.handler, "POST", "/api/v1/aws/accounts", string(accountBody), f.token, nil)
	status(t, w, 201)
	var account struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &account); err != nil || account.ID == "" {
		t.Fatal(w.Body.String(), err)
	}
	body, _ := json.Marshal(map[string]any{"database": "default", "statement": "SELECT 1", "format": "RowBinary", "destination": map[string]any{"kind": "s3", "account_id": account.ID, "bucket": "fixture-bucket", "key": "a//../literal%2F.bin", "region": "us-east-1", "mode": "presigned-put", "path_style": true, "expires_in": 60, "overwrite": true}})
	w = call(t, f.handler, "POST", "/api/v1/connections/"+f.connection+"/db/transfers/export", string(body), f.token, nil)
	status(t, w, 202)
	var job transfer.Job
	if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		w = call(t, f.handler, "GET", "/api/v1/db/transfers/"+job.ID, "", f.token, nil)
		status(t, w, 200)
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		if job.State == transfer.JobSucceeded {
			break
		}
		if job.State == transfer.JobFailed || job.State == transfer.JobCanceled || time.Now().After(deadline) {
			t.Fatal("legitimate source private account transfer failed", w.Body.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case got := <-receivedRequest:
		u, _ := url.Parse(target.URL)
		if got.method != "PUT" || got.host != u.Host || got.algorithm != "AWS4-HMAC-SHA256" || got.token != "synthetic-session-token" || !bytes.Equal(got.body, payload) || !strings.HasPrefix(got.uri, "/escaped%2Fprefix/fixture-bucket/a//../literal%252F.bin?") {
			t.Fatalf("signed account request rewritten: method=%s host=%s uri=%s bytes=%x", got.method, got.host, got.uri, got.body)
		}
	case <-time.After(time.Second):
		t.Fatal("actual private account endpoint never received transfer")
	}
	if putCount.Load() != 1 {
		t.Fatal("S3 PUT retried", putCount.Load())
	}
	if strings.Contains(w.Body.String(), target.URL) || strings.Contains(w.Body.String(), "synthetic-session-token") || strings.Contains(w.Body.String(), "synthetic-private-key") {
		t.Fatal("signed credentials leaked to job snapshot")
	}
}

// Exercise the original writer through host CORS, host validation and dispatcher:
// a recorder cannot prove that ResponseController reaches an actual TCP socket.
func TestDaemonTransfersBlockedDownloadCancellationPreservesWriterAndOwnership(t *testing.T) {
	t.Parallel()
	for _, shutdown := range []bool{false, true} {
		name := "revoke_original_credential"
		if shutdown {
			name = "close_owned_runtime"
		}
		t.Run(name, func(t *testing.T) {
			payload := bytes.Repeat([]byte{0xff, 0, 1, 2}, 4*1024*1024)
			f := composedTransferFixture(t, payload, 32*1024*1024)
			finished := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(finished); f.handler.ServeHTTP(w, r) }))
			defer func() { server.CloseClientConnections(); server.Close() }()
			request, err := http.NewRequest("POST", server.URL+"/api/v1/connections/"+f.connection+"/db/transfers/export", strings.NewReader(`{"database":"default","statement":"SELECT 1","format":"RowBinary","destination":{"kind":"download"}}`))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer "+f.token)
			request.Header.Set("Content-Type", "application/json")
			client := &http.Client{Timeout: 10 * time.Second}
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != 200 {
				t.Fatalf("download response %d", response.StatusCode)
			}
			closed := make(chan error, 1)
			if shutdown {
				go func() { closed <- f.runtime.Close() }()
			} else {
				if err := auth.New(f.boot.store).Revoke(context.Background(), f.token); err != nil {
					t.Fatal(err)
				}
			}
			// Leave the body unread until cancellation interrupts actual TCP backpressure.
			select {
			case <-finished:
			case <-time.After(3 * time.Second):
				t.Fatal("owned download did not release actual blocked writer")
			}
			partial, readErr := io.ReadAll(response.Body)
			if readErr == nil || len(partial) >= len(payload) || response.Trailer.Get("X-Otto-Transfer-Completion") != "" {
				t.Fatalf("interrupted download claimed complete EOF: bytes %d error %v trailer %v", len(partial), readErr, response.Trailer)
			}
			if shutdown {
				select {
				case err := <-closed:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("transfer Close did not join accepted download")
				}
				if _, err := f.boot.app.database.syntax.Parse(context.Background(), sqlast.Generic, "SELECT 1"); err != nil {
					t.Fatal("transfer Close retired borrowed SQL worker", err)
				}
				if err := f.boot.store.Reader.PingContext(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			entries, err := os.ReadDir(f.runtime.spoolRoot)
			if err != nil || len(entries) != 0 {
				t.Fatal("cancelled download retained spool", entries, err)
			}
		})
	}
}

func TestDaemonTransfersOriginalManagedCredentialCannotBypassReadOnlyPolicy(t *testing.T) {
	t.Parallel()
	f := composedTransferFixture(t, []byte("private-artifact"), 1024)
	ctx := context.Background()
	repo := auth.New(f.boot.store)
	actor, err := repo.Authenticate(ctx, f.token)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := workspaces.New(f.boot.store).Create(ctx, "private transfer policy", t.TempDir(), actor.EffectiveUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.boot.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: workspace.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "private readonly transfer", CWD: t.TempDir(), CreatedBy: actor.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := repo.IssueSessionAPIToken(ctx, actor.EffectiveUser.ID, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/connections/" + f.connection + "/db/transfers/"
	before := f.peerCalls.Load()
	for _, action := range []string{"export", "import", "upload"} {
		w := call(t, f.handler, "POST", base+action, `{}`, token, nil)
		status(t, w, 403)
		if !strings.Contains(w.Body.String(), "this agent session is read-only") {
			t.Fatal(w.Body.String())
		}
	}
	mcp, err := repo.IssueMCPToken(ctx, actor.EffectiveUser.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", base+"formats", "", mcp, nil), 403)
	if f.peerCalls.Load() != before {
		t.Fatal("denied credentials contacted native peer")
	}
}
