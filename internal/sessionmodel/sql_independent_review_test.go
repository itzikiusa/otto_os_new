package sessionmodel_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/state"
)

func reviewSessionSQL(t *testing.T) *state.Store {
	t.Helper()
	s, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "review.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func reviewSessionRow(s *state.Store, meta, created, active string) *sql.Row {
	return s.Reader.QueryRow(`SELECT 'id','ws','agent','claude','private','running','/private',NULL,NULL,'owner',?,?,-1,?`, created, active, meta)
}
func TestIndependentSessionSQLSourceValueMaterialization(t *testing.T) {
	s := reviewSessionSQL(t)
	input, err := os.ReadFile("../orderedjson/testdata/number-inputs.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	oracle, err := os.ReadFile("../orderedjson/testdata/numbers-source.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	rows := bytes.Split(bytes.TrimSpace(oracle), []byte{'\n'})
	for i, line := range bytes.Split(bytes.TrimSpace(input), []byte{'\n'}) {
		var in struct {
			Bytes []byte `json:"bytes"`
		}
		var out struct {
			Result struct {
				Value json.RawMessage `json:"value"`
			} `json:"result"`
		}
		if err = json.Unmarshal(line, &in); err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(rows[i], &out); err != nil {
			t.Fatal(err)
		}
		t.Run(string(rune('A'+i)), func(t *testing.T) {
			got, err := sessionmodel.ScanRow(reviewSessionRow(s, string(in.Bytes), "2026-09-05T12:00:00Z", "2026-09-05T14:00:00+02:00"))
			if err != nil {
				t.Fatal(err)
			}
			if !got.Archived || got.ProviderSessionID != nil || got.ConnectionID != nil || !got.CreatedAt.Equal(got.LastActiveAt) {
				t.Fatal("source nonzero/null/UTC controls", got)
			}
			if string(got.Meta) != string(out.Result.Value) {
				t.Errorf("metadata must be fresh source Value: got %s source %s", got.Meta, out.Result.Value)
			}
		})
	}
	// preserve_order replaces duplicate values at their first insertion position.
	got, err := sessionmodel.ScanRow(reviewSessionRow(s, `{"z":0,"a":1,"z":2}`, "2026-09-05T12:00:00Z", "2026-09-05T12:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Meta) != `{"z":2,"a":1}` {
		t.Errorf("source duplicate collapse/order got %s", got.Meta)
	}
}
func TestIndependentSessionSQLRejectsNonSerdeValues(t *testing.T) {
	s := reviewSessionSQL(t)
	for _, raw := range []string{`{"x":1e400}`, `{"x":"\ud800"}`, `{"x":"` + string([]byte{0xff}) + `"}`, strings.Repeat("[", 129) + "0" + strings.Repeat("]", 129)} {
		_, err := sessionmodel.ScanRow(reviewSessionRow(s, raw, "2026-09-05T12:00:00Z", "2026-09-05T12:00:00Z"))
		if err == nil {
			t.Errorf("source Value rejects metadata %q", raw)
		}
	}
}
func TestIndependentSessionSQLSourceDetailedErrors(t *testing.T) {
	s := reviewSessionSQL(t)
	for _, field := range []string{"created", "active"} {
		created, active := "2026-09-05T12:00:00Z", "2026-09-05T12:00:00Z"
		if field == "created" {
			created = "yesterday"
		} else {
			active = "yesterday"
		}
		_, err := sessionmodel.ScanRow(reviewSessionRow(s, `{}`, created, active))
		want := (core.Error{Kind: core.Internal, Detail: "bad timestamp 'yesterday': premature end of input"}).Error()
		if err == nil || err.Error() != want {
			t.Errorf("%s timestamp got %v want %s", field, err, want)
		}
	}
	_, err := sessionmodel.ScanRow(reviewSessionRow(s, `{`, "2026-09-05T12:00:00Z", "2026-09-05T12:00:00Z"))
	want := (core.Error{Kind: core.Internal, Detail: "bad json column: EOF while parsing an object at line 1 column 1"}).Error()
	if err == nil || err.Error() != want {
		t.Errorf("JSON diagnostic got %v want %s", err, want)
	}
}
