package clickhouse

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/completion"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func TestCompletionSnapshotRanksPrimaryAndSkippingIndexTokens(t *testing.T) {
	f := &catalogFixture{reply: func(sql string) (rawRows, error) {
		switch {
		case sql == "SELECT name FROM system.databases ORDER BY name":
			return rawRows{Data: [][]any{{"analytics"}}}, nil
		case strings.HasPrefix(sql, "SELECT name, engine"):
			return rawRows{Data: [][]any{{"events", "ViewExperimental"}}}, nil
		case strings.HasPrefix(sql, "SELECT table, name, type"):
			return rawRows{Data: [][]any{{"events", "id", "UInt64", true}, {"events", "country", "String", uint64(0)}, {"events", "count", "UInt64", uint64(0)}}}, nil
		case strings.HasPrefix(sql, "SELECT table, expr"):
			return rawRows{Data: [][]any{{"EVENTS", "lower(country) + country_code"}}}, nil
		}
		t.Fatal(sql)
		return rawRows{}, nil
	}}
	c := intelligence{queries: f, cache: completion.NewCache()}
	snapshot, e := c.buildSnapshot(context.Background(), fixtureConfig(8123), "analytics")
	if e != nil {
		t.Fatal(e)
	}
	if len(snapshot.Databases) != 1 || len(snapshot.Objects) != 1 || snapshot.Objects[0].Kind != model.ObjView {
		t.Fatal(snapshot)
	}
	fields := snapshot.Objects[0].Fields
	if len(fields) != 3 || fields[0].Rank != model.RankPK || fields[1].Rank != model.RankIndex || fields[2].Rank != model.RankPlain {
		t.Fatal(fields)
	}
	if exprMentions("long_country$", "country") || !exprMentions("LOWER(COUNTRY)", "country") {
		t.Fatal("source identifier boundaries")
	}
}
func TestPlanFallbackNeverExecutesOriginalStatement(t *testing.T) {
	f := &catalogFixture{reply: func(sql string) (rawRows, error) {
		if sql == "EXPLAIN json = 1 SELECT fixture" {
			return rawRows{}, errors.New("unsupported json option")
		}
		if sql == "EXPLAIN SELECT fixture" {
			return rawRows{Data: [][]any{{"Expression"}, {"  ReadFromMergeTree"}}}, nil
		}
		t.Fatalf("unexpected execution: %s", sql)
		return rawRows{}, nil
	}}
	c := intelligence{queries: f, cache: completion.NewCache()}
	got, e := c.QueryPlan(context.Background(), fixtureConfig(8123), " SELECT fixture; ", nil)
	if e != nil || got.Engine != "clickhouse" || got.Root.Op == "" {
		t.Fatal(got, e)
	}
	if len(f.queries) != 2 {
		t.Fatal(f.queries)
	}
}

func TestPlanMalformedTrailingJSONUsesExplainFallback(t *testing.T) {
	f := &catalogFixture{reply: func(sql string) (rawRows, error) {
		if sql == "EXPLAIN json = 1 SELECT fixture" {
			return rawRows{Data: [][]any{{`{"Node Type":"Read"} garbage`}}}, nil
		}
		if sql == "EXPLAIN SELECT fixture" {
			return rawRows{Data: [][]any{{"Expression"}}}, nil
		}
		t.Fatal(sql)
		return rawRows{}, nil
	}}
	c := intelligence{queries: f, cache: completion.NewCache()}
	_, e := c.QueryPlan(context.Background(), fixtureConfig(8123), "SELECT fixture", nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(f.queries) != 2 {
		t.Fatalf("malformed JSON accepted without source fallback: %v", f.queries)
	}
}
