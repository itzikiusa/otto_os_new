package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type recordedSQLASTWorker struct {
	input   *io.PipeWriter
	output  *io.PipeReader
	peerIn  *io.PipeReader
	peerOut *io.PipeWriter
	done    chan struct{}
	once    sync.Once
}

func (w *recordedSQLASTWorker) Stdin() io.WriteCloser { return w.input }
func (w *recordedSQLASTWorker) Stdout() io.ReadCloser { return w.output }
func (w *recordedSQLASTWorker) Kill() error {
	w.once.Do(func() {
		_ = w.input.Close()
		_ = w.output.Close()
		_ = w.peerIn.Close()
		_ = w.peerOut.Close()
		close(w.done)
	})
	return nil
}
func (w *recordedSQLASTWorker) Wait() error { <-w.done; return nil }

func recordedClickHouseSQLWorker(t *testing.T) sqlast.WorkerStarter {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "dbdrivers", "clickhouse", "testdata", "run-tokens.json"))
	if err != nil {
		t.Fatalf("read pinned clickhouse tokens fixture: %v", err)
	}
	var fixture struct {
		Cases []struct {
			Dialect sqlast.Dialect      `json:"dialect"`
			SQL     string              `json:"sql"`
			Result  json.RawMessage     `json:"result"`
			Error   *sqlast.WorkerError `json:"error"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode pinned clickhouse tokens fixture: %v", err)
	}
	type key struct {
		dialect sqlast.Dialect
		sql     string
	}
	table := make(map[key]json.RawMessage, len(fixture.Cases))
	for _, c := range fixture.Cases {
		if c.Error == nil {
			table[key{dialect: c.Dialect, sql: c.SQL}] = c.Result
		}
	}
	return func(context.Context, string) (sqlast.Worker, error) {
		peerIn, input := io.Pipe()
		output, peerOut := io.Pipe()
		w := &recordedSQLASTWorker{input: input, output: output, peerIn: peerIn, peerOut: peerOut, done: make(chan struct{})}
		go func() {
			defer w.Kill()
			for {
				frame, err := sqlast.ReadFrame(peerIn, sqlast.MaxChunkBytes)
				if err != nil {
					return
				}
				var req sqlast.Request
				if json.Unmarshal(frame, &req) != nil {
					return
				}
				var body []byte
				if req.Op == "parse" || req.Op == "tokenize" || req.Op == "format" {
					body, err = io.ReadAll(sqlast.NewChunkReader(peerIn, sqlast.MaxChunkBytes))
					if err != nil {
						return
					}
				}
				status := "result"
				var payload []byte
				switch req.Op {
				case "hello":
					payload = []byte(`{"parser_version":"` + sqlast.ParserVersion + `"}`)
				case "tokenize":
					if res, ok := table[key{dialect: req.Dialect, sql: string(body)}]; ok {
						payload = res
					} else {
						status = "error"
						payload, _ = json.Marshal(sqlast.WorkerError{Kind: "tokenize", Message: "unrecorded fixture SQL: " + string(body)})
					}
				default:
					status = "error"
					payload, _ = json.Marshal(sqlast.WorkerError{Kind: "protocol", Message: "unsupported op in clickhouse fixture: " + req.Op})
				}
				hdr, _ := json.Marshal(map[string]any{"protocol": sqlast.ProtocolVersion, "id": req.ID, "status": status})
				if sqlast.WriteFrame(peerOut, hdr, sqlast.MaxChunkBytes) != nil {
					return
				}
				if sqlast.WriteChunks(peerOut, bytes.NewReader(payload), sqlast.MaxChunkBytes) != nil {
					return
				}
			}
		}()
		return w, nil
	}
}

func TestIntegratedConnectorsSavedClickHouseReadNormalProof(t *testing.T) {
	t.Parallel()
	const expectedUser = "ch_reader"
	const expectedSecret = "fixture-ch-secret"

	var mapProbeHits, queryHits, writeHits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Clickhouse-User") != expectedUser || r.Header.Get("X-Clickhouse-Key") != expectedSecret {
			http.Error(w, "Code: 516. DB::Exception: Authentication failed", http.StatusUnauthorized)
			return
		}
		rawBody, _ := io.ReadAll(r.Body)
		body := string(rawBody)
		if strings.Contains(body, "output_format_json_map_as_array_of_tuples") {
			mapProbeHits.Add(1)
			_, _ = io.WriteString(w, "0\n")
			return
		}
		if strings.Contains(strings.ToUpper(body), "INSERT") {
			writeHits.Add(1)
			_, _ = io.WriteString(w, "OK\n")
			return
		}
		if r.URL.Query().Get("readonly") != "2" {
			http.Error(w, "expected readonly=2 on read-only execution", http.StatusBadRequest)
			return
		}
		if r.URL.Query().Get("session_id") == "" && r.URL.Query().Get("database") != "analytics" {
			http.Error(w, "expected database=analytics", http.StatusBadRequest)
			return
		}
		queryHits.Add(1)
		w.Header().Set("Content-Type", "application/json; charset=UTF-8")
		if strings.HasPrefix(strings.TrimSpace(body), "SHOW fixture") {
			_, _ = io.WriteString(w, "{\n\t\"meta\": [{\"name\":\"name\",\"type\":\"String\"}],\n\t\"data\":\n\t[\n\t\t[\"events\"]\n\t],\n\t\"rows\":1,\n\t\"statistics\":{\"bytes_read\":32}\n}\n")
			return
		}
		if !strings.Contains(body, "SELECT fixture") || !strings.Contains(body, "FORMAT JSONCompact") {
			http.Error(w, "unexpected synthetic query: "+body, http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "{\n\t\"meta\": [{\"name\":\"id\",\"type\":\"UInt64\"},{\"name\":\"label\",\"type\":\"String\"}],\n\t\"data\":\n\t[\n\t\t[1,\"alpha\"],\n\t\t[2,\"beta\"],\n\t\t[3,\"gamma\"]\n\t],\n\t\"rows\":3,\n\t\"statistics\":{\"bytes_read\":128}\n}\n")
	}))
	t.Cleanup(peer.Close)

	peerURL, err := url.Parse(peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	peerPort, err := strconv.Atoi(peerURL.Port())
	if err != nil {
		t.Fatal(err)
	}

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.sqlWorkerStart = recordedClickHouseSQLWorker(t)
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "ch-root", true)
	viewer, viewerToken := seedAccount(t, f, "ch-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors ClickHouse Read", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	// Create saved ClickHouse HTTP connection with secret reference via real HTTP route.
	createBody := fmt.Sprintf(`{"name":"Saved ClickHouse ReadOnly","kind":"clickhouse","params":{"host":"127.0.0.1","port":%d,"transport":"http","user":%q,"database":"analytics"},"secret":%q,"read_only":true}`, peerPort, expectedUser, expectedSecret)
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), expectedSecret) {
		t.Fatalf("saved connection response disclosed raw secret: %s", w.Body.String())
	}
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if saved.ID == "" || saved.SecretRef == nil || !saved.ReadOnly {
		t.Fatalf("unexpected saved connection metadata: %+v", saved)
	}
	storedSecret, found, err := f.options.Secrets.Get(*saved.SecretRef)
	if err != nil || !found || storedSecret != expectedSecret {
		t.Fatalf("secret store did not retain ClickHouse secret reference: found=%v err=%v", found, err)
	}
	pol, err := access.NewResourceAccessRepo(f.store).GetPolicy(ctx, access.Connection, saved.ID)
	if err != nil || pol.Mode != access.Enforced {
		t.Fatalf("new saved connection must keep enforced default policy: %+v err=%v", pol, err)
	}

	queryPath := "/api/v1/connections/" + saved.ID + "/db/query"
	mcpPath := "/api/v1/connections/" + saved.ID + "/db/mcp-query"

	// Authorization denials reach zero ClickHouse peer endpoints.
	status(t, call(t, handler, "POST", queryPath, `{"statement":"SELECT fixture","read_only":true}`, "", nil), 401)
	status(t, call(t, handler, "POST", queryPath, `{"statement":"SELECT fixture","read_only":true}`, viewerToken, nil), 404)
	if mapProbeHits.Load() != 0 || queryHits.Load() != 0 {
		t.Fatalf("unauthorized callers reached ClickHouse peer: probes=%d queries=%d", mapProbeHits.Load(), queryHits.Load())
	}

	// Authorized single read resolves SecretRef, sends readonly=2 + JSONCompact, auto-limits to 2 rows.
	w = call(t, handler, "POST", queryPath, `{"statement":"SELECT fixture","max_rows":2,"node":"db:analytics","read_only":true}`, rootToken, nil)
	status(t, w, 200)
	var single struct {
		Rows        [][]any `json:"rows"`
		Truncated   bool    `json:"truncated"`
		AutoLimited *uint64 `json:"auto_limited"`
		Stats       struct {
			RowCount  uint64  `json:"row_count"`
			BytesRead *uint64 `json:"bytes_read"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &single); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(single.Rows) != 2 || !single.Truncated || single.AutoLimited == nil || *single.AutoLimited != 2 || single.Stats.RowCount != 2 || single.Stats.BytesRead == nil || *single.Stats.BytesRead != 128 {
		t.Fatalf("unexpected ClickHouse single read result: %+v raw=%s", single, w.Body.String())
	}
	if mapProbeHits.Load() != 1 || queryHits.Load() != 1 || writeHits.Load() != 0 {
		t.Fatalf("unexpected peer counts after single read: probes=%d queries=%d writes=%d", mapProbeHits.Load(), queryHits.Load(), writeHits.Load())
	}

	// Read-only policy refuses INSERT before touching ClickHouse peer.
	w = call(t, handler, "POST", queryPath, `{"statement":"INSERT INTO metrics VALUES (1)","read_only":true}`, rootToken, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read_only:") || writeHits.Load() != 0 {
		t.Fatalf("expected read_only write refusal with 0 peer writes: %s writes=%d", w.Body.String(), writeHits.Load())
	}

	// Multi-statement read batch reuses profile HTTP pool + cached mapArrays probe (mapProbeHits stays 1).
	w = call(t, handler, "POST", queryPath, `{"statement":"SELECT fixture; SHOW fixture","node":"db:analytics","read_only":true}`, rootToken, nil)
	status(t, w, 200)
	var batch struct {
		Rows        [][]any `json:"rows"`
		MoreResults []struct {
			Rows [][]any `json:"rows"`
		} `json:"more_results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &batch); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(batch.Rows) != 3 || len(batch.MoreResults) != 1 || len(batch.MoreResults[0].Rows) != 1 {
		t.Fatalf("unexpected ClickHouse batch read result: %+v raw=%s", batch, w.Body.String())
	}
	if mapProbeHits.Load() != 1 || queryHits.Load() != 3 || writeHits.Load() != 0 {
		t.Fatalf("batch did not reuse profile HTTP pool/probe cache: probes=%d queries=%d writes=%d", mapProbeHits.Load(), queryHits.Load(), writeHits.Load())
	}

	// MCP read-only query runs through same secret-backed driver with masking enabled.
	w = call(t, handler, "POST", mcpPath, `{"statement":"SHOW fixture","node":"db:analytics"}`, rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"events"`) || !strings.Contains(w.Body.String(), `"masked":true`) {
		t.Fatalf("unexpected ClickHouse mcp-query result: %s", w.Body.String())
	}
	if mapProbeHits.Load() != 1 || queryHits.Load() != 4 || writeHits.Load() != 0 {
		t.Fatalf("unexpected peer counts after mcp-query: probes=%d queries=%d writes=%d", mapProbeHits.Load(), queryHits.Load(), writeHits.Load())
	}

	// Patch #7 merged history route exposes ClickHouse reads to owner and hides them from unauthorized viewer.
	w = call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "Saved ClickHouse ReadOnly") || !strings.Contains(w.Body.String(), "SELECT fixture") || !strings.Contains(w.Body.String(), "SHOW fixture") {
		t.Fatalf("merged history missed recorded ClickHouse reads: %s", w.Body.String())
	}
	w = call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", viewerToken, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), "Saved ClickHouse ReadOnly") || !strings.Contains(w.Body.String(), `"skipped":1`) {
		t.Fatalf("unauthorized viewer leaked ClickHouse history: %s", w.Body.String())
	}
}
