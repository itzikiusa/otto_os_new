package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"

	"otto/internal/dbdrivers/model"
	"otto/internal/sqlast"
)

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
