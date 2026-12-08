//go:build connectors_redis_only

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/dbviewer"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func startRedisOnlyRoutePeer(t *testing.T) *testwire.Server {
	t.Helper()
	return testwire.Listen(t, func(conn net.Conn) {
		defer conn.Close()
		r := bufio.NewReader(conn)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			var args []string
			if strings.HasPrefix(line, "*") {
				n, err := strconv.Atoi(line[1:])
				if err != nil || n < 0 {
					return
				}
				for i := 0; i < n; i++ {
					hdr, err := r.ReadString('\n')
					if err != nil {
						return
					}
					sz, err := strconv.Atoi(strings.TrimRight(hdr, "\r\n")[1:])
					if err != nil || sz < 0 {
						return
					}
					buf := make([]byte, sz+2)
					if _, err := io.ReadFull(r, buf); err != nil {
						return
					}
					args = append(args, string(buf[:sz]))
				}
			} else {
				args = strings.Fields(line)
			}
			if len(args) == 0 {
				return
			}
			switch strings.ToUpper(args[0]) {
			case "PING":
				_, _ = conn.Write([]byte("+PONG\r\n"))
			case "INFO":
				body := "# Keyspace\r\ndb0:keys=1,expires=0,avg_ttl=0\r\n"
				_, _ = fmt.Fprintf(conn, "$%d\r\n%s\r\n", len(body), body)
			case "GET":
				val := "redis-only-ok"
				_, _ = fmt.Fprintf(conn, "$%d\r\n%s\r\n", len(val), val)
			default:
				_, _ = conn.Write([]byte("+OK\r\n"))
			}
		}
	})
}

func TestIntegratedConnectorsRedisOnlyAdapterRuntimeRoute(t *testing.T) {
	t.Parallel()
	peer := startRedisOnlyRoutePeer(t)

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "redis-only-root", true)
	ws, err := workspaces.New(f.store).Create(ctx, "Redis-Only Runtime Route", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Saved Redis profile executes real mounted schema & read query on adapter-only build.
	createRedis := fmt.Sprintf(`{"name":"Redis Only Live","kind":"redis","params":{"host":"127.0.0.1","port":%d},"read_only":true}`, peer.Port())
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createRedis, rootToken, nil)
	status(t, w, 200)
	var savedRedis connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &savedRedis); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, handler, "GET", "/api/v1/connections/"+savedRedis.ID+"/db/schema", "", rootToken, nil), 200)
	wQuery := call(t, handler, "POST", "/api/v1/connections/"+savedRedis.ID+"/db/query", `{"statement":"GET key1","read_only":true}`, rootToken, nil)
	status(t, wQuery, 200)
	if !strings.Contains(wQuery.Body.String(), "redis-only-ok") {
		t.Fatalf("expected redis-only-ok response, got %s", wQuery.Body.String())
	}

	// 2. Live accepting loopback TCP spy proves excluded engines deny BEFORE any network dial
	//    and leave every saved connection definition intact in SQLite.
	var spyDials atomic.Int32
	spy := testwire.Listen(t, func(conn net.Conn) {
		spyDials.Add(1)
		_ = conn.Close()
	})
	excludedIDs := map[string]string{}
	for _, kind := range []string{"postgres", "mysql", "mongodb", "clickhouse"} {
		body := fmt.Sprintf(`{"name":"Excluded %s","kind":%q,"params":{"host":"127.0.0.1","port":%d}}`, kind, kind, spy.Port())
		wC := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", body, rootToken, nil)
		status(t, wC, 200)
		var excluded connectionsrepo.Connection
		if err := json.Unmarshal(wC.Body.Bytes(), &excluded); err != nil {
			t.Fatal(err)
		}
		base := "/api/v1/connections/" + excluded.ID + "/db/"

		wTest := call(t, handler, "POST", base+"test", `{}`, rootToken, nil)
		status(t, wTest, 400)
		if !strings.Contains(wTest.Body.String(), "not installed in this edition") {
			t.Fatalf("excluded %s /db/test unexpected error: %s", kind, wTest.Body.String())
		}

		wSchema := call(t, handler, "GET", base+"schema", "", rootToken, nil)
		status(t, wSchema, 400)
		if !strings.Contains(wSchema.Body.String(), "not installed in this edition") {
			t.Fatalf("excluded %s /db/schema unexpected error: %s", kind, wSchema.Body.String())
		}

		// With read_only=true and absent sqlast worker, postgres/mysql/mongodb fail closed (403)
		// rather than weakening the read-only classifier.
		if kind == "postgres" || kind == "mysql" || kind == "mongodb" {
			wRO := call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","read_only":true}`, rootToken, nil)
			status(t, wRO, 403)
		}

		// Under default Enforced policy with absent sqlast worker, SQL engines (postgres/mysql)
		// still fail closed at 403 without weakening restricted SQL allowlisting; switching the
		// saved connection to Legacy mode reaches Registry.Get -> HTTP 400 ("not installed in this edition").
		if kind == "postgres" || kind == "mysql" {
			wEnforced := call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","confirm_write":true}`, rootToken, nil)
			status(t, wEnforced, 403)
			if !strings.Contains(wEnforced.Body.String(), "restricted execution requires a fully parsed supported SQL script") {
				t.Fatalf("excluded %s enforced /db/query unexpected error: %s", kind, wEnforced.Body.String())
			}
			repo := access.NewResourceAccessRepo(f.store)
			pol, err := repo.GetPolicy(ctx, access.Connection, excluded.ID)
			if err != nil {
				t.Fatalf("get policy for %s: %v", kind, err)
			}
			if _, err := repo.PutPolicy(ctx, access.LegacyPolicy(access.Connection, excluded.ID), pol.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
				t.Fatalf("set legacy mode for %s: %v", kind, err)
			}
		}

		wExec := call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","confirm_write":true}`, rootToken, nil)
		status(t, wExec, 400)
		if !strings.Contains(wExec.Body.String(), "not installed in this edition") {
			t.Fatalf("excluded %s /db/query unexpected error: %s", kind, wExec.Body.String())
		}
		excludedIDs[kind] = excluded.ID
	}
	if spyDials.Load() != 0 {
		t.Fatalf("excluded engines attempted %d network dial(s) before denial, want 0", spyDials.Load())
	}

	// 2b. Verify saved connection definitions for all excluded engines remain intact in SQLite.
	wList := call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/connections", "", rootToken, nil)
	status(t, wList, 200)
	var savedAll []connectionsrepo.Connection
	if err := json.Unmarshal(wList.Body.Bytes(), &savedAll); err != nil {
		t.Fatalf("decode saved connections: %v", err)
	}
	foundByID := map[string]connectionsrepo.Connection{}
	for _, c := range savedAll {
		foundByID[c.ID] = c
	}
	if _, ok := foundByID[savedRedis.ID]; !ok {
		t.Fatalf("saved Redis connection %s missing after excluded probes", savedRedis.ID)
	}
	for kind, id := range excludedIDs {
		got, ok := foundByID[id]
		if !ok || string(got.Kind) != kind {
			t.Fatalf("saved excluded %s connection %s lost or corrupted: %+v", kind, id, got)
		}
	}

	// 3. Excluded MongoDB classifier fails closed as write.
	if !dbviewer.StatementIsWrite(ctx, nil, model.Mongodb, "db.orders.find({})") {
		t.Fatal("excluded MongoDB classifier must fail closed as write")
	}
}
