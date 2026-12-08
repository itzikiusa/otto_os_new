package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
)

func TestExecutionCancelUsesIndependentHTTPConnectionForColdBatch(t *testing.T) {
	const queryID = "a3720e19-1a74-4322-b01e-35a1c10c1190"
	queries := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Has("session_id") {
			t.Error("cancel tried to reuse the in-flight HTTP batch session")
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Error(err)
		}
		select {
		case queries <- string(body):
		default:
			t.Error("engine received more than one control request")
		}
		io.WriteString(w, "OK\n")
	}))
	defer server.Close()

	cfg := fixtureConfig(uint16(server.Listener.Addr().(*net.TCPAddr).Port))
	cfg.Params["transport"] = json.RawMessage(`"http"`)
	connections := newConnections(nil)
	e := execution{connections: connections}
	if err := e.Cancel(t.Context(), cfg, model.QueryHandle{Kind: model.ClickhouseQueryID, Text: queryID}); err != nil {
		t.Fatal(err)
	}
	select {
	case sql := <-queries:
		if sql != "KILL QUERY WHERE query_id = '"+queryID+"'" {
			t.Fatalf("unexpected control SQL: %q", sql)
		}
	default:
		t.Fatal("the active server query received no cancel on a cold profile")
	}
}

func TestExecutionHTTPBatchReusesTransportAndKeepsSessionsIsolated(t *testing.T) {
	type request struct {
		sql, address string
		params       url.Values
	}
	seen := make(chan request, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Error(err)
		}
		sql := string(body)
		select {
		case seen <- request{sql, req.RemoteAddr, req.URL.Query()}:
		default:
			t.Error("unbounded or repeated batch requests")
		}
		switch {
		case sql == mapArraysProbeSQL:
			io.WriteString(w, "1\n")
		case sql == "USE second":
			io.WriteString(w, "OK\n")
		case strings.HasPrefix(sql, "SELECT fixture"):
			io.WriteString(w, "{\n\"meta\":[{\"name\":\"fixture\",\"type\":\"String\"}],\n\"data\":[\n[\"ok\"]\n]\n}\n")
		default:
			t.Errorf("unexpected request %q", sql)
		}
	}))
	defer server.Close()

	parser := runParser(t)
	engine, err := New(parser)
	if err != nil {
		t.Fatal(err)
	}
	cfg := fixtureConfig(uint16(server.Listener.Addr().(*net.TCPAddr).Port))
	cfg.Database = new("first")
	cfg.Params["transport"] = json.RawMessage(`"http"`)
	cfg.Params["__read_only_execution"] = json.RawMessage(`true`)
	defer engine.Close(t.Context(), cfg.CacheKey())
	for range 2 {
		result, err := engine.Run(t.Context(), cfg, model.QueryRequest{Statement: "USE second; SELECT fixture"})
		if err != nil || len(result.MoreResults) != 1 || !reflect.DeepEqual(result.MoreResults[0].Rows, [][]any{{"ok"}}) {
			t.Fatalf("unexpected batch result %+v, %v", result, err)
		}
	}
	if got := len(seen); got != 5 {
		t.Fatalf("got %d wire requests; expected one probe and four batch statements", got)
	}
	probe := <-seen
	if probe.sql != mapArraysProbeSQL || probe.params.Has("session_id") {
		t.Fatalf("probe depended on a batch session: %+v", probe)
	}
	ids, sessions := map[string]bool{}, map[string]bool{}
	for range 2 {
		use, read := <-seen, <-seen
		session := use.params.Get("session_id")
		if use.sql != "USE second" || !strings.HasPrefix(read.sql, "SELECT fixture") || session == "" || sessions[session] || read.params.Get("session_id") != session || use.params.Get("database") != "first" || read.params.Has("database") {
			t.Fatalf("incorrect batch affinity: %+v / %+v", use, read)
		}
		sessions[session] = true
		for _, event := range []request{use, read} {
			id := event.params.Get("query_id")
			if event.address != probe.address || id == "" || ids[id] || event.params.Get("readonly") != "2" {
				t.Fatalf("transport reuse changed query ID or read-only settings: %+v", event)
			}
			ids[id] = true
		}
		if read.params.Get("max_result_rows") != "1001" || read.params.Get("result_overflow_mode") != "break" {
			t.Fatalf("read cap changed: %v", read.params)
		}
	}
}

type runRecording struct {
	sqlast.Parser
	Cases []struct {
		Dialect sqlast.Dialect
		SQL     string
		Result  json.RawMessage
		Error   *sqlast.WorkerError
	}
}

func (p runRecording) Tokenize(_ context.Context, r sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	for _, c := range p.Cases {
		if c.Dialect == r.Dialect && c.SQL == r.SQL {
			if c.Error != nil {
				return nil, c.Error
			}
			var tokens sqlast.Tokens
			err := json.Unmarshal(c.Result, &tokens)
			return &tokens, err
		}
	}
	return nil, errors.New("unexpected recorded token request: " + string(r.Dialect) + " " + r.SQL)
}
func runParser(t *testing.T) runRecording {
	t.Helper()
	raw, e := os.ReadFile("testdata/run-tokens.json")
	if e != nil {
		t.Fatal(e)
	}
	var p runRecording
	if e = json.Unmarshal(raw, &p); e != nil {
		t.Fatal(e)
	}
	return p
}

type executionFixture struct {
	catalogFixture
	configs []model.Config
	options []queryOptions
	ids     []string
}

func (f *executionFixture) rows(_ context.Context, cfg model.Config, sql string, o queryOptions) (rawRows, error) {
	f.queries = append(f.queries, sql)
	f.configs = append(f.configs, cloneConfigParams(cfg))
	f.options = append(f.options, o)
	return f.reply(sql)
}
func (f *executionFixture) text(_ context.Context, cfg model.Config, sql string, o queryOptions) (string, error) {
	f.queries = append(f.queries, sql)
	f.configs = append(f.configs, cloneConfigParams(cfg))
	f.options = append(f.options, o)
	if sql == "BAD fixture" {
		return "", errors.New("fixture write failed")
	}
	return "", nil
}
func TestExecutionSinglePageUsesActualTokenizerAndProbeRow(t *testing.T) {
	f := &executionFixture{}
	f.reply = func(sql string) (rawRows, error) {
		if sql != "SELECT fixture LIMIT 3" {
			t.Fatal(sql)
		}
		return rawRows{Meta: []model.Column{model.TypedColumn("n", "UInt64")}, Data: [][]any{{"1"}, {"2"}, {"3"}}, Prepared: true, BytesRead: 99}, nil
	}
	p := runParser(t)
	e := execution{queries: f, parser: p}
	max := uint64(2)
	ms := uint64(1001)
	node := "db:selected"
	token := &model.CancelToken{}
	got, err := e.RunTracked(context.Background(), fixtureConfig(8123), model.QueryRequest{Statement: "SELECT fixture", MaxRows: &max, TimeoutMS: &ms, Node: &node}, token)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || len(got.Rows) != 2 || got.AutoLimited == nil || *got.AutoLimited != 2 || got.Stats.BytesRead == nil || *got.Stats.BytesRead != 99 || got.Stats.RowCount != 2 {
		t.Fatal(got)
	}
	options := f.options[0]
	if options.Cap == nil || *options.Cap != 3 || options.Database == nil || *options.Database != "selected" || options.TimeoutSecs == nil || *options.TimeoutSecs != 2 || options.ServerCap {
		t.Fatal(options)
	}
	if token.Handle() == nil || token.Handle().Kind != model.ClickhouseQueryID || token.Handle().Text != options.ID || options.ID == "" {
		t.Fatal("missing live cancellation ID")
	}
}
func TestExecutionBatchPreservesSessionAndStopsAtFirstFailure(t *testing.T) {
	f := &executionFixture{}
	f.reply = func(string) (rawRows, error) { return rawRows{Meta: []model.Column{}, Data: [][]any{{"one"}}}, nil }
	p := runParser(t)
	c := newConnections(p)
	e := execution{queries: f, parser: p, connections: c}
	token := &model.CancelToken{}
	got, err := e.RunTracked(context.Background(), fixtureConfig(8123), model.QueryRequest{Statement: "USE second; SELECT fixture; BAD fixture; SELECT never"}, token)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.queries, []string{"USE second", "SELECT fixture", "BAD fixture"}) || len(got.MoreResults) != 2 || !got.MoreResults[1].Errored || got.MoreResults[1].Message == nil || *got.MoreResults[1].Message != "upstream: fixture write failed" {
		t.Fatal(got, f.queries)
	}
	ids := map[string]bool{}
	var session string
	for i, cfg := range f.configs {
		value := cfg.ParamString("__ch_session")
		if value == nil || *value == "" {
			t.Fatal("no isolated batch session")
		}
		if i == 0 {
			session = *value
		} else if *value != session {
			t.Fatal("batch session changed")
		}
		if boolParam(cfg, "__ch_session_continued") != (i > 0) {
			t.Fatal("session reset between statements")
		}
		if ids[f.options[i].ID] || f.options[i].ID == "" {
			t.Fatal("query ID reused")
		}
		ids[f.options[i].ID] = true
	}
	if token.Handle().Text != f.options[2].ID {
		t.Fatal("cancel token did not follow failing statement")
	}
}

func TestExecutionHTTPBatchCancellationUsesServerError(t *testing.T) {
	f := &executionFixture{}
	f.reply = func(string) (rawRows, error) {
		return rawRows{}, &url.Error{
			Op: "Post", URL: "https://fixture.invalid/?session_id=private", Err: context.Canceled,
		}
	}
	execute := execution{queries: f, parser: runParser(t)}
	result, err := execute.Run(context.Background(), fixtureConfig(8123), model.QueryRequest{
		Statement: "USE second; SELECT fixture; SELECT never",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.queries, []string{"USE second", "SELECT fixture"}) || len(result.MoreResults) != 1 {
		t.Fatalf("cancelled batch executed unexpected statements: %v (%+v)", f.queries, result)
	}
	cancelled := result.MoreResults[0]
	const want = "upstream: Code: 394. DB::Exception: Query was cancelled. (QUERY_WAS_CANCELLED)"
	if !cancelled.Errored || cancelled.Message == nil || *cancelled.Message != want {
		t.Fatalf("unexpected cancellation: %+v", cancelled)
	}
}
