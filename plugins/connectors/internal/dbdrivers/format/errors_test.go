package format

import (
	"reflect"
	"strings"
	"testing"
)

func TestPGAndMySQLTrailerSourceShape(t *testing.T) {
	pos := uint64(7)
	if got := PGMessage(" failed ", ptr(" multi\nline "), ptr("retry"), "42P01", &pos); got != "failed\nDETAIL: multi line\nHINT: retry\nSQLSTATE: 42P01\nPOSITION: 7" {
		t.Fatal(got)
	}
	if got := MySQLMessage(" unknown ", 1054, ptr("42S22")); got != "unknown\nERRNO: 1054\nSQLSTATE: 42S22" {
		t.Fatal(got)
	}
}
func ptr(s string) *string { return &s }
func TestClickHouseCleaningAndLateException(t *testing.T) {
	raw := "Code: 62. DB::Exception: DB::Exception: bad\nFORMAT JSONCompact\nExpected one of: a, b, c, d, e, f, g, h. (SYNTAX_ERROR) (version 24 (official build))\nStack trace:\n0. secret"
	got := CleanCHMessage(raw)
	if strings.Contains(got, "version") || strings.Contains(got, "Stack") || strings.Contains(got, "FORMAT") || !strings.Contains(got, "a, b, c, d, e, f, ….") {
		t.Fatal(got)
	}
	body := strings.Repeat("界", 2000) + `{"row":"Code: 1. inside"} Code: 241. DB::Exception: memory failed"}`
	msg, ok := CHTrailingException(body)
	if !ok || msg != "Code: 241. DB::Exception: memory failed" {
		t.Fatal(msg, ok)
	}
	if _, ok := CHTrailingException("Code: x no exception"); ok {
		t.Fatal("false positive")
	}
	n := uint64(4)
	if !strings.HasSuffix(CHMidstreamMessage("bad", &n), "STREAMED_ROWS: 4") {
		t.Fatal("missing rows")
	}
}
func TestMongoSelectionAndNames(t *testing.T) {
	raw := "Server selection timeout: Topology: Servers: [{ Address: db:27017, Error: Kind: I/O error: refused, labels: {}, source: None }]"
	if got := MongoSelectionMessage(raw); got != "Can't reach MongoDB at db:27017: I/O error: refused" {
		t.Fatal(got)
	}
	name, ok := UnknownName("mysql", "Unknown column 'nme' in field list\nERRNO: 1054")
	if !ok || name.Kind != "column" || name.Name != "nme" {
		t.Fatal(name, ok)
	}
	if _, ok := UnknownName("postgres", "column \"nme\" does not exist\nSQLSTATE: 42703\nHINT: Perhaps you meant name"); ok {
		t.Fatal("duplicate server hint")
	}
	got := NearestNames("naem", []Candidate{{"name", true}, {"names", false}, {"name", false}, {"other", true}})
	if !reflect.DeepEqual(got, []string{"name"}) {
		t.Fatal(got)
	}
}
