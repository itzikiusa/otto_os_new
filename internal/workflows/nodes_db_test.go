package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/mongodb"
	"otto/internal/dbdrivers/mysql"
	"otto/internal/dbdrivers/postgres"
	"otto/internal/dbdrivers/redis"
	"otto/internal/dbviewer"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkflowDatabaseRequestMatchesSourceDefaultsAndIgnoresWriteOverride(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		rows uint64
	}{
		{`{"connection_id":"c","statement":"select 1"}`, 100},
		{`{"connection_id":"","statement":"","max_rows":0,"confirm_write":true,"read_only":true,"params":[1],"timeout_ms":1}`, 0},
		{`{"connection_id":"c","statement":"delete from private","max_rows":18446744073709551615,"confirm_write":true}`, ^uint64(0)},
		{`{"connection_id":"c","statement":"x","max_rows":1.0}`, 100},
		{`{"connection_id":"c","statement":"x","max_rows":-1}`, 100},
		{`{"connection_id":"c","statement":"x","max_rows":"3"}`, 100},
	} {
		_, req, e := ParseDatabaseNodeRequest(json.RawMessage(tc.raw))
		if e != nil || req.MaxRows == nil || *req.MaxRows != tc.rows || req.ConfirmWrite || req.ReadOnly || req.Params != nil || req.TimeoutMS != nil {
			t.Fatal(tc, req, e)
		}
	}
	for _, tc := range []struct{ raw, want string }{
		{`{}`, "db_query: missing connection_id"},
		{`{"connection_id":null,"statement":"x"}`, "db_query: missing connection_id"},
		{`{"connection_id":"c","statement":false}`, "db_query: missing statement"},
	} {
		_, _, e := ParseDatabaseNodeRequest(json.RawMessage(tc.raw))
		if e == nil || !strings.Contains(e.Error(), tc.want) {
			t.Fatal(tc, e)
		}
	}
}
func TestWorkflowDatabaseReplyProjectsOnlySourceFields(t *testing.T) {
	result := model.QueryResult{Columns: []model.Column{model.TypedColumn("n", "UInt64")}, Rows: [][]any{{uint64(18446744073709551615)}}, Truncated: true, Masked: true, Stats: model.QueryStats{RowCount: 99}}
	raw, logs := databaseNodeReply(result)
	var got map[string]json.RawMessage
	if json.Unmarshal(raw, &got) != nil || len(got) != 4 || string(got["rows_returned"]) != "1" || string(got["truncated"]) != "true" || !strings.Contains(string(got["rows"]), "18446744073709551615") || len(logs) != 1 || logs[0] != "db_query: 1 rows returned" {
		t.Fatal(string(raw), logs)
	}
}
func TestWorkflowDatabaseMissingActualServiceIsExplicit(t *testing.T) {
	s, store, _, _ := workflowService(t)
	wf, e := store.Create(context.Background(), "w", "Database", "", "", Graph{Nodes: []Node{{ID: "db", Kind: "db_query", Params: json.RawMessage(`{"connection_id":"private","statement":"select 1"}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, run.ID)
	if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "actual database service unavailable") {
		t.Fatal(got)
	}
}

// This is the actual database Service and all five actual driver factories.
// Only pre-driver failure cases run here: the SQL parser starter is a refusal
// tripwire, and no transport/client substitutes return successful rows.
func actualWorkflowDatabase(t *testing.T, s *Service, store *Store) *dbviewer.Service {
	t.Helper()
	parser, e := sqlast.NewClient(sqlast.ClientOptions{Executable: filepath.Join(t.TempDir(), "must-not-start"), RequestTimeout: time.Second, IdleTimeout: time.Second, QueueCapacity: 1, Start: func(context.Context, string) (sqlast.Worker, error) {
		t.Error("pre-driver workflow fixture attempted native parser execution")
		return nil, errors.New("native execution forbidden in pre-driver fixture")
	}})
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
	ch, e := clickhouse.New(parser)
	if e != nil {
		t.Fatal(e)
	}
	registry, e := dbviewer.NewRegistry(my, pg, rd, ch, mongodb.New(parser))
	if e != nil {
		t.Fatal(e)
	}
	db, e := dbviewer.New(store.db, dbviewer.Options{Registry: registry, Secrets: secrets.NewFileStore(t.TempDir()), Parser: parser})
	if e != nil {
		t.Fatal(e)
	}
	s.o.Database = db
	t.Cleanup(func() {
		s.Close()
		if e := db.Close(context.Background()); e != nil {
			t.Error(e)
		}
		if e := parser.Close(); e != nil {
			t.Error(e)
		}
	})
	return db
}
func TestWorkflowDatabaseActualServiceMissingAndClosedNeverReportsSuccess(t *testing.T) {
	for _, closed := range []bool{false, true} {
		t.Run(fmt.Sprint(closed), func(t *testing.T) {
			s, store, _, _ := workflowService(t)
			actual := actualWorkflowDatabase(t, s, store)
			if closed {
				if e := actual.Close(context.Background()); e != nil {
					t.Fatal(e)
				}
			}
			wf, e := store.Create(context.Background(), "w", "Database", "", "", Graph{Nodes: []Node{{ID: "db", Kind: "db_query", Params: json.RawMessage(`{"connection_id":"missing-private-profile","statement":"delete from private","confirm_write":true}`)}}}, "u")
			if e != nil {
				t.Fatal(e)
			}
			run, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: ptrString("u"), Input: json.RawMessage(`{}`)})
			if e != nil {
				t.Fatal(e)
			}
			got := awaitWorkflow(t, store, run.ID)
			if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "db_query:") || strings.Contains(*got.Nodes[0].Error, "unsupported workflow") {
				t.Fatal(got)
			}
			if closed && !strings.Contains(*got.Nodes[0].Error, "database service is closed") {
				t.Fatal(got)
			}
			if len(got.Nodes[0].Output) != 0 && string(got.Nodes[0].Output) != "null" {
				t.Fatal("failure fabricated query output", string(got.Nodes[0].Output))
			}
		})
	}
}

func TestWorkflowDatabaseActualServiceRechecksConnectionAuthority(t *testing.T) {
	s, store, _, _ := workflowService(t)
	actualWorkflowDatabase(t, s, store)
	connection, e := connectionsrepo.New(store.db).Create(context.Background(), connectionsrepo.NewConnection{WorkspaceID: ptrString("w"), Name: "denied private profile", Kind: connectionsrepo.Redis, Params: json.RawMessage(`{"host":"must-not-resolve.invalid"}`), SecretRef: ptrString("must-not-read-credential"), ReadOnly: true, CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	// New connection policies are enforced/empty. A workflow's identity is not
	// an exemption from the actual feature/workspace/resource authority checks.
	params, _ := json.Marshal(map[string]any{"connection_id": connection.ID, "statement": "GET fixture"})
	wf, e := store.Create(context.Background(), "w", "Denied Database", "", "", Graph{Nodes: []Node{{ID: "db", Kind: "db_query", Params: params}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: ptrString("u"), Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, run.ID)
	if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "db_query:") || strings.Contains(*got.Nodes[0].Error, "credential") || strings.Contains(*got.Nodes[0].Error, "must-not-resolve") || strings.Contains(*got.Nodes[0].Error, "unsupported workflow") {
		t.Fatal(got)
	}
}
