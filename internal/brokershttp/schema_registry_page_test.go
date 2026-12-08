package brokershttp

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/brokers"
	"otto/internal/brokers/proxy"
	"otto/internal/brokersrepo"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/sshplan"
	"otto/internal/sshruntime"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type srPageSSHFixture struct {
	once sync.Once
	done chan struct{}
	stop func()
}

func (p *srPageSSHFixture) Wait() error { <-p.done; return nil }
func (p *srPageSSHFixture) Kill() error { p.once.Do(func() { p.stop(); close(p.done) }); return nil }

func srPageStartSOCKS(t *testing.T, targets map[string]string) (string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	conns := map[net.Conn]bool{}
	var wg sync.WaitGroup
	stopping := false
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if stopping {
				mu.Unlock()
				conn.Close()
				return
			}
			conns[conn] = true
			wg.Add(1)
			mu.Unlock()
			go func() {
				defer wg.Done()
				defer conn.Close()
				defer func() { mu.Lock(); delete(conns, conn); mu.Unlock() }()
				var greeting [2]byte
				if _, err := io.ReadFull(conn, greeting[:]); err != nil {
					return
				}
				methods := make([]byte, greeting[1])
				if _, err := io.ReadFull(conn, methods); err != nil {
					return
				}
				if _, err := conn.Write([]byte{5, 0}); err != nil {
					return
				}
				var head [4]byte
				if _, err := io.ReadFull(conn, head[:]); err != nil {
					return
				}
				if head[0] != 5 || head[1] != 1 {
					return
				}
				var host string
				switch head[3] {
				case 3:
					var size [1]byte
					if _, err := io.ReadFull(conn, size[:]); err != nil {
						return
					}
					name := make([]byte, size[0])
					if _, err := io.ReadFull(conn, name); err != nil {
						return
					}
					host = string(name)
				case 1:
					var ip [4]byte
					if _, err := io.ReadFull(conn, ip[:]); err != nil {
						return
					}
					host = net.IP(ip[:]).String()
				default:
					return
				}
				var port [2]byte
				if _, err := io.ReadFull(conn, port[:]); err != nil {
					return
				}
				addr := net.JoinHostPort(host, fmt.Sprint(binary.BigEndian.Uint16(port[:])))
				target, ok := targets[addr]
				if !ok {
					t.Error("unexpected SOCKS target", addr)
					return
				}
				upstream, err := net.DialTimeout("tcp4", target, time.Second)
				if err != nil {
					t.Error(err)
					return
				}
				defer upstream.Close()
				mu.Lock()
				if stopping {
					mu.Unlock()
					return
				}
				conns[upstream] = true
				mu.Unlock()
				defer func() { mu.Lock(); delete(conns, upstream); mu.Unlock() }()
				if _, err := conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
					return
				}
				done := make(chan struct{}, 2)
				go func() { io.Copy(upstream, conn); done <- struct{}{} }()
				go func() { io.Copy(conn, upstream); done <- struct{}{} }()
				<-done
				conn.Close()
				upstream.Close()
				<-done
			}()
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			mu.Lock()
			stopping = true
			listener.Close()
			for c := range conns {
				c.Close()
			}
			mu.Unlock()
			wg.Wait()
		})
	}
	t.Cleanup(stop)
	return "socks5h://" + listener.Addr().String(), stop
}

func srPageSetupWithRegistry(t *testing.T, handler http.HandlerFunc) (*fixture, string) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	socksAddr, stopSOCKS := srPageStartSOCKS(t, map[string]string{"registry.private.fixture:8081": u.Host})
	socksURL, err := url.Parse(socksAddr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(socksURL.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	child := &srPageSSHFixture{done: make(chan struct{}), stop: stopSOCKS}
	t.Cleanup(func() { child.Kill() })
	proxyOpts := proxy.Options{SSH: sshruntime.Options{
		Reserve: func() (uint16, error) { return uint16(port), nil },
		Starter: sshruntime.StarterFunc(func(_ context.Context, _ sshplan.CommandSpec, w io.Writer) (sshruntime.Process, error) {
			fmt.Fprintf(w, "debug1: Local forwarding listening on 127.0.0.1 port %s.\n", socksURL.Port())
			return child, nil
		}),
		Dial:         func(context.Context, uint16) error { return nil },
		ReadyTimeout: time.Second,
		PollInterval: time.Millisecond,
	}}

	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	user, err := identity.New(store).Create(ctx, "fixture", "unused", "Fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(store).Create(ctx, "Fixture", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := brokers.NewService(
		brokersrepo.NewClusters(store),
		secrets.NewFileStore(t.TempDir()),
		brokers.ServiceOptions{
			Ops:   brokersrepo.NewOps(store),
			Audit: brokersrepo.NewAudit(store),
			Proxy: proxyOpts,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	repo := auth.New(store)
	token, _, err := repo.IssueAPIToken(ctx, user.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(Options{
		Service: svc,
		Store:   store,
		Roles:   access.NewRoleChecker(store),
		Resolve: func(r *http.Request) (auth.Context, error) {
			return repo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		},
		Guard: func(*http.Request, auth.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{h, svc, store, user, token, ws.ID}

	regURL := "http://registry.private.fixture:8081"
	sshCfg := &brokers.TunnelConfig{Host: "jump.fixture", Port: 22}
	cluster, err := f.svc.CreateCluster(ctx, nil, f.user.ID, brokers.UpsertClusterReq{
		Name:              "sr-page-contract",
		BootstrapServers:  "broker.private.fixture:9094",
		SecurityProtocol:  brokers.Plaintext,
		SSH:               &sshCfg,
		SchemaRegistryURL: &regURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, cluster.ID
}

func srPageCallWithToken(h *Handler, token, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/api/v1"+path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSchemaSubjectsLegacyArrayAndPagedSummaryContracts(t *testing.T) {
	var hits atomic.Int32
	f, clusterID := srPageSetupWithRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/subjects":
			fmt.Fprint(w, `["orders-value","payments-key","users-value"]`)
		case "/subjects/orders-value/versions/latest":
			fmt.Fprint(w, `{"subject":"orders-value","version":3,"id":101,"schemaType":"AVRO","schema":"{\"type\":\"record\",\"name\":\"Order\"}"}`)
		case "/subjects/payments-key/versions/latest":
			fmt.Fprint(w, `{"subject":"payments-key","version":1,"id":102,"schemaType":"PROTOBUF","schema":"syntax = \"proto3\";"}`)
		case "/subjects/users-value/versions/latest":
			fmt.Fprint(w, `{"subject":"users-value","version":2,"id":103,"schemaType":"JSON","schema":"{\"type\":\"object\"}"}`)
		default:
			w.WriteHeader(404)
		}
	})
	basePath := "/brokers/clusters/" + clusterID + "/schema-registry/subjects"

	// Cold UI summary request (?summary=true&offset=0&limit=50): exact object shape with schema cleared.
	w := f.call("GET", basePath+"?summary=true&offset=0&limit=50", "")
	if w.Code != 200 {
		t.Fatalf("summary page status=%d body=%s", w.Code, w.Body.String())
	}
	if hits.Load() == 0 {
		t.Fatal("expected cold summary call to hit registry")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &keys); err != nil {
		t.Fatalf("summary page not JSON object: %v body=%s", err, w.Body.String())
	}
	if len(keys) != 4 || keys["items"] == nil || keys["total"] == nil || keys["offset"] == nil || keys["limit"] == nil {
		t.Fatalf("unexpected summary envelope keys: %s", w.Body.String())
	}
	var page schemaSubjectsPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatalf("summary page decode error: %v body=%s", err, w.Body.String())
	}
	if page.Total != 3 || page.Offset != 0 || page.Limit != 50 || len(page.Items) != 3 {
		t.Fatalf("unexpected summary page metadata: %+v", page)
	}
	for _, item := range page.Items {
		if item.Schema != "" || item.Subject == "" || item.Version == 0 || item.ID == 0 || item.SchemaType == "" {
			t.Fatalf("summary item shape mismatch: %+v", item)
		}
	}

	// Plain legacy request after cold summary hit: bare JSON array with schema bodies preserved intact.
	w = f.call("GET", basePath, "")
	if w.Code != 200 {
		t.Fatalf("legacy subjects status=%d body=%s", w.Code, w.Body.String())
	}
	var legacy []brokers.SchemaSubject
	if err := json.Unmarshal(w.Body.Bytes(), &legacy); err != nil {
		t.Fatalf("legacy subjects not JSON array: %v body=%s", err, w.Body.String())
	}
	if len(legacy) != 3 || legacy[0].Subject != "orders-value" || legacy[0].Schema == "" || legacy[1].Schema == "" || legacy[2].Schema == "" {
		t.Fatalf("legacy subjects lost schema body or order: %+v", legacy)
	}

	// Unmatched filter (?summary=true&offset=0&limit=50&q=no-match-160): non-nil empty items array and total=0.
	w = f.call("GET", basePath+"?summary=true&offset=0&limit=50&q=no-match-160", "")
	if w.Code != 200 {
		t.Fatalf("excluded summary status=%d body=%s", w.Code, w.Body.String())
	}
	if w.Body.String() != `{"items":[],"total":0,"offset":0,"limit":50}` {
		t.Fatalf("unexpected excluded summary payload: %s", w.Body.String())
	}

	// Case-insensitive substring filter matching subject name.
	w = f.call("GET", basePath+"?summary=true&offset=0&limit=50&q=VALUE", "")
	if w.Code != 200 {
		t.Fatalf("subject filter status=%d body=%s", w.Code, w.Body.String())
	}
	page = schemaSubjectsPage{}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatalf("subject filter decode error: %v body=%s", err, w.Body.String())
	}
	if page.Total != 2 || page.Offset != 0 || page.Limit != 50 || len(page.Items) != 2 || page.Items[0].Subject != "orders-value" || page.Items[1].Subject != "users-value" || page.Items[0].Schema != "" {
		t.Fatalf("unexpected subject filtered page: %+v", page)
	}

	// Case-insensitive substring filter matching schema_type (with surrounding whitespace).
	w = f.call("GET", basePath+"?summary=true&q=%20proto%20&offset=0&limit=50", "")
	if w.Code != 200 {
		t.Fatalf("schema_type filter status=%d body=%s", w.Code, w.Body.String())
	}
	page = schemaSubjectsPage{}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatalf("schema_type filter decode error: %v body=%s", err, w.Body.String())
	}
	if page.Total != 1 || page.Offset != 0 || page.Limit != 50 || len(page.Items) != 1 || page.Items[0].Subject != "payments-key" || page.Items[0].SchemaType != "PROTOBUF" || page.Items[0].Schema != "" {
		t.Fatalf("unexpected schema_type filtered page: %+v", page)
	}

	// Paged request without summary=true preserves schema body and honors offset/limit.
	w = f.call("GET", basePath+"?offset=1&limit=1", "")
	if w.Code != 200 {
		t.Fatalf("paged non-summary status=%d body=%s", w.Code, w.Body.String())
	}
	page = schemaSubjectsPage{}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatalf("paged non-summary decode error: %v body=%s", err, w.Body.String())
	}
	if page.Total != 3 || page.Offset != 1 || page.Limit != 1 || len(page.Items) != 1 || page.Items[0].Subject != "payments-key" || page.Items[0].Schema == "" {
		t.Fatalf("unexpected non-summary paged result: %+v", page)
	}

	// Pagination clamping: limit clamps to 1..200 (default 50), offset clamps to <= total.
	w = f.call("GET", basePath+"?summary=true&limit=0", "")
	if w.Code != 200 {
		t.Fatalf("limit=0 status=%d body=%s", w.Code, w.Body.String())
	}
	page = schemaSubjectsPage{}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Limit != 1 || page.Offset != 0 || page.Total != 3 || len(page.Items) != 1 {
		t.Fatalf("limit=0 did not clamp to 1: err=%v page=%+v", err, page)
	}

	w = f.call("GET", basePath+"?summary=true&limit=999", "")
	if w.Code != 200 {
		t.Fatalf("limit=999 status=%d body=%s", w.Code, w.Body.String())
	}
	page = schemaSubjectsPage{}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Limit != 200 || page.Offset != 0 || page.Total != 3 || len(page.Items) != 3 {
		t.Fatalf("limit=999 did not clamp to 200: err=%v page=%+v", err, page)
	}

	w = f.call("GET", basePath+"?summary=true&offset=999&limit=50", "")
	if w.Code != 200 || w.Body.String() != `{"items":[],"total":3,"offset":3,"limit":50}` {
		t.Fatalf("offset clamp failed: status=%d body=%s", w.Code, w.Body.String())
	}

	// Invalid and duplicate query parameters return 400.
	for _, bad := range []string{
		"?summary=yes",
		"?summary=TRUE",
		"?summary=",
		"?summary=true&summary=false",
		"?offset=-1",
		"?offset=abc",
		"?offset=0&offset=1",
		"?limit=-5",
		"?limit=abc",
		"?limit=10&limit=20",
		"?q=a&q=b",
	} {
		w = f.call("GET", basePath+bad, "")
		if w.Code != 400 || !strings.Contains(w.Body.String(), "Failed to deserialize query string") {
			t.Fatalf("expected 400 for %s: status=%d body=%s", bad, w.Code, w.Body.String())
		}
	}
}

func TestSchemaSubjectsAuthDenialPrecedesQueryAndRegistry(t *testing.T) {
	var hits atomic.Int32
	f, clusterID := srPageSetupWithRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/subjects":
			fmt.Fprint(w, `["orders-value"]`)
		case "/subjects/orders-value/versions/latest":
			fmt.Fprint(w, `{"subject":"orders-value","version":1,"id":1,"schemaType":"AVRO","schema":"{\"type\":\"string\"}"}`)
		default:
			w.WriteHeader(404)
		}
	})

	ctx := context.Background()
	outUser, err := identity.New(f.store).Create(ctx, "outsider-sr", "unused", "Outsider", false)
	if err != nil {
		t.Fatal(err)
	}
	outToken, _, err := auth.New(f.store).IssueAPIToken(ctx, outUser.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	viewerUser, err := identity.New(f.store).Create(ctx, "viewer-sr", "unused", "Viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewerUser.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	viewerToken, _, err := auth.New(f.store).IssueAPIToken(ctx, viewerUser.ID, nil)
	if err != nil {
		t.Fatal(err)
	}

	basePath := "/brokers/clusters/" + clusterID + "/schema-registry/subjects"
	for _, q := range []string{"", "?summary=true&offset=0&limit=50", "?summary=invalid&offset=-1"} {
		w := srPageCallWithToken(f.h, "", basePath+q)
		if w.Code != 401 {
			t.Fatalf("anonymous %s expected 401: status=%d body=%s", q, w.Code, w.Body.String())
		}
		w = srPageCallWithToken(f.h, outToken, basePath+q)
		if w.Code != 403 {
			t.Fatalf("outsider %s expected 403 before query/registry: status=%d body=%s", q, w.Code, w.Body.String())
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("unauthorized calls reached registry: hits=%d", hits.Load())
	}

	// Authorized viewer with bad query still gets 400 before touching registry.
	w := srPageCallWithToken(f.h, viewerToken, basePath+"?summary=invalid")
	if w.Code != 400 || hits.Load() != 0 {
		t.Fatalf("viewer bad query expected 400 and 0 hits: status=%d hits=%d body=%s", w.Code, hits.Load(), w.Body.String())
	}

	// Authorized viewer with valid summary query succeeds.
	w = srPageCallWithToken(f.h, viewerToken, basePath+"?summary=true&offset=0&limit=50")
	if w.Code != 200 || hits.Load() == 0 {
		t.Fatalf("viewer valid query failed: status=%d hits=%d body=%s", w.Code, hits.Load(), w.Body.String())
	}
	if w.Body.String() != `{"items":[{"subject":"orders-value","version":1,"id":1,"schema_type":"AVRO","schema":""}],"total":1,"offset":0,"limit":50}` {
		t.Fatalf("unexpected viewer summary payload: %s", w.Body.String())
	}
}

func TestPaginateSchemaSubjectsBoundaries(t *testing.T) {
	// Nil slice still produces non-nil JSON array [] and clamps MaxUint64 offset to 0.
	empty := paginateSchemaSubjects(nil, math.MaxUint64, 50, "", true)
	raw, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"items":[],"total":0,"offset":0,"limit":50}` {
		t.Fatalf("unexpected empty page JSON: %s", raw)
	}

	// Summary mode must not mutate caller slice.
	in := []brokers.SchemaSubject{{Subject: "a-value", Version: 1, ID: 7, SchemaType: "AVRO", Schema: `{"type":"string"}`}}
	page := paginateSchemaSubjects(in, 0, 50, "", true)
	if len(page.Items) != 1 || page.Items[0].Schema != "" || in[0].Schema != `{"type":"string"}` {
		t.Fatalf("summary mutated input or kept schema: in=%+v page=%+v", in, page)
	}
}
