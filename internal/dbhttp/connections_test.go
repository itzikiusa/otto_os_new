package dbhttp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/redis"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/dbviewer"
	"otto/internal/secrets"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Only Redis is exercised natively. Other registry entries are admission-only
// sentinels whose unimplemented methods panic; they never fabricate a result.
func redisHTTPFixture(t *testing.T) (*handler, *dbviewer.Service, string, func(string, string, string, string) *httptest.ResponseRecorder) {
	t.Helper()
	base, _, call := handlerFixture(t)
	h := base.(*handler)
	store := h.o.Store
	server := testwire.Listen(t, func(connection net.Conn) {
		reader := bufio.NewReader(connection)
		database := "0"
		for {
			line, e := reader.ReadString('\n')
			if e != nil {
				return
			}
			if len(line) < 3 || line[0] != '*' {
				return
			}
			count, e := strconv.Atoi(strings.TrimSpace(line[1:]))
			if e != nil || count < 1 || count > 100 {
				return
			}
			args := make([]string, count)
			for i := range args {
				line, e = reader.ReadString('\n')
				if e != nil || len(line) < 3 || line[0] != '$' {
					return
				}
				length, e := strconv.Atoi(strings.TrimSpace(line[1:]))
				if e != nil || length < 0 || length > 1<<20 {
					return
				}
				body := make([]byte, length+2)
				if _, e = io.ReadFull(reader, body); e != nil {
					return
				}
				args[i] = string(body[:length])
			}
			response := "-ERR fixture unsupported\r\n"
			switch args[0] {
			case "AUTH", "CLIENT":
				response = "+OK\r\n"
			case "SELECT":
				database = args[1]
				response = "+OK\r\n"
			case "GET":
				if len(args) > 1 && args[1] == "fixture-fail" {
					if _, e := io.WriteString(connection, "-ERR fixture export failure\r\n"); e != nil {
						return
					}
					continue
				}
				if len(args) > 1 && args[1] == "fixture-delayed" {
					time.Sleep(100 * time.Millisecond)
				}
				value := "db" + database + " fixture@example.com"
				response = fmt.Sprintf("$%d\r\n%s\r\n", len(value), value)
			case "PING":
				response = "+PONG\r\n"
			case "INFO":
				value := "db0:keys=9,expires=0\r\ndb3:keys=2,expires=0\r\n"
				response = fmt.Sprintf("$%d\r\n%s\r\n", len(value), value)
			}
			if _, e = io.WriteString(connection, response); e != nil {
				return
			}
		}
	})
	var id string
	ok(t, store.Reader.QueryRow(`SELECT id FROM connections LIMIT 1`).Scan(&id))
	params := fmt.Sprintf(`{"host":"127.0.0.1","port":%d}`, server.Port())
	_, e := store.Writer.Exec(`UPDATE connections SET params_json=? WHERE id=?`, params, id)
	ok(t, e)
	native := must(redis.New())
	drivers := []model.Driver{}
	for _, engine := range []model.Engine{model.Mysql, model.Redis, model.Mongodb, model.Postgres, model.Clickhouse} {
		if engine == model.Redis {
			drivers = append(drivers, native)
		} else {
			drivers = append(drivers, &policyOnlyDriver{engine: engine})
		}
	}
	service := must(dbviewer.New(store, dbviewer.Options{Registry: must(dbviewer.NewRegistry(drivers...)), Parser: policyOnlyParser{}, Secrets: secrets.NewFileStore(t.TempDir())}))
	h.o.DB = service
	h.policy = newPolicy(store, service)
	t.Cleanup(func() { _ = service.CloseConnection(context.Background(), id) })
	return h, service, id, call
}
func TestConnectionHTTPRealRedisQueryMetadataAndLegacyFeatureLayers(t *testing.T) {
	_, _, id, call := redisHTTPFixture(t)
	prefix := "/connections/" + id + "/db/"
	response := call("alice", "POST", prefix+"query", `{"statement":"GET key","node":"kdb:003"}`)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "db3 fixture@example.com") {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("bob", "GET", prefix+"capabilities", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"engine":"redis"`) {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("bob", "GET", prefix+"schema", "")
	var nodes []model.SchemaNode
	ok(t, json.Unmarshal(response.Body.Bytes(), &nodes))
	if response.Code != 200 || len(nodes) != 2 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("bob", "POST", prefix+"test", "")
	if response.Code != 403 {
		t.Fatal("probe workspace Editor gate", response.Code, response.Body.String())
	}
	response = call("bob", "POST", prefix+"mcp-query", `{"statement":"GET key"}`)
	if response.Code != 403 {
		t.Fatal("Legacy MCP global Edit gate", response.Code, response.Body.String())
	}
	response = call("alice", "POST", prefix+"mcp-query", `{"statement":"GET key"}`)
	if response.Code != 200 || strings.Contains(response.Body.String(), "fixture@example.com") {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("bob", "GET", prefix+"history", "")
	if response.Code != 200 || response.Body.String() != "[]" {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "POST", prefix+"query-status", `{"query_id":"unknown"}`)
	if response.Code != 200 || response.Body.String() != `{"status":"unknown"}` {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "POST", prefix+"nl-to-sql", `{"question":"show data"}`)
	if response.Code != 400 || !strings.Contains(response.Body.String(), "not configured") {
		t.Fatal(response.Code, response.Body.String())
	}
}
func TestConnectionHTTPEnforcedFeatureLowersButNativeCeilingStillRequired(t *testing.T) {
	h, _, id, call := redisHTTPFixture(t)
	ctx := context.Background()
	children := []string{"3"}
	repo := access.NewResourceAccessRepo(h.o.Store)
	_, e := repo.PutPolicy(ctx, access.AccessPolicy{Kind: access.Connection, ResourceID: id, Mode: access.Enforced, Rules: []access.AccessRule{{ID: "visible", SubjectKind: access.SubjectUser, SubjectID: "bob", Effect: access.Allow, Operations: []string{"discover", "db_browse", "db_query", "db_data"}, Children: &children}}}, 0, access.AccessActor{RealUserID: "root"})
	ok(t, e)
	prefix := "/connections/" + id + "/db/"
	response := call("bob", "GET", prefix+"schema", "")
	if response.Code != 200 || strings.Contains(response.Body.String(), "kdb:0") {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("bob", "POST", prefix+"query", `{"statement":"GET key","node":"kdb:3"}`)
	if response.Code != 403 || !strings.Contains(response.Body.String(), "native_scope_required") {
		t.Fatal("coarse gate/native ceiling confused", response.Code, response.Body.String())
	}
	response = call("bob", "POST", prefix+"completion", `{"prefix":"GE","database":"3"}`)
	if response.Code != 200 || response.Body.String() != `{"items":[]}` {
		t.Fatal(response.Code, response.Body.String())
	}
}

func TestHistoryQueryIgnoresUnknownFormEscapesAndReportsIntegerRange(t *testing.T) {
	_, _, id, call := redisHTTPFixture(t)
	for _, q := range []string{"limit=1&unknown=a;b", "limit=1&unknown=%zz", "%6cimit=1&unknown=%ff"} {
		response := call("alice", "GET", "/connections/"+id+"/db/history?"+q, "")
		if response.Code != 200 {
			t.Fatal(q, response.Code, response.Body.String())
		}
	}
	for _, tc := range []struct{ query, detail string }{{"limit=9223372036854775808", "number too large to fit in target type"}, {"limit=-9223372036854775809", "number too small to fit in target type"}, {"limit=", "cannot parse integer from empty string"}, {"limit=abc", "invalid digit found in string"}, {"limit=1&limit=2", "duplicate field `limit`"}} {
		response := call("alice", "GET", "/connections/"+id+"/db/history?"+tc.query, "")
		if response.Code != 400 || !strings.Contains(response.Body.String(), tc.detail) {
			t.Fatal(tc.query, response.Code, response.Body.String())
		}
	}
}
