package sqlast_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlaccess"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"testing"
)

type decodedDocumentParser struct{ doc *sqlast.Document }

func (p decodedDocumentParser) Parse(context.Context, sqlast.Dialect, string) (*sqlast.Document, error) {
	return p.doc, nil
}
func (decodedDocumentParser) Tokenize(context.Context, sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	panic("unused")
}
func (decodedDocumentParser) Format(context.Context, sqlast.FormatRequest) (string, error) {
	panic("unused")
}
func TestCompactProofRequiresFunctionArguments(t *testing.T) {
	raw, err := os.ReadFile("testdata/access-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []struct {
			Dialect string          `json:"dialect"`
			SQL     string          `json:"sql"`
			Result  json.RawMessage `json:"result"`
		} `json:"cases"`
	}
	if err = json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	const synthetic = "SELECT my_ext.run_sql('SELECT pg_terminate_backend(1)')"
	for _, fixture := range corpus.Cases {
		if fixture.SQL != synthetic || fixture.Dialect != "postgres" {
			continue
		}
		original, err := sqlast.DecodeDocument(fixture.Result)
		if err != nil {
			t.Fatal(err)
		}
		if sqlaccess.ReadIsProvable(context.Background(), decodedDocumentParser{original}, model.Postgres, synthetic) {
			t.Fatal("source control fixture unexpectedly reads")
		}
		var doc map[string]any
		if err = json.Unmarshal(fixture.Result, &doc); err != nil {
			t.Fatal(err)
		}
		changed := false
		for _, v := range doc["visit"].([]any) {
			event := v.(map[string]any)
			if event["hook"] == "expr" && event["phase"] == "pre" {
				payload := event["payload"].(map[string]any)
				if payload["kind"] == "Function" && payload["name"] == "my_ext.run_sql" {
					delete(payload, "argument_values")
					changed = true
				}
			}
		}
		if !changed {
			t.Fatal("source payload missing")
		}
		encoded, _ := json.Marshal(doc)
		decoded, err := sqlast.DecodeDocument(encoded)
		if !errors.Is(err, sqlast.ErrProtocol) {
			upgraded := err == nil && sqlaccess.ReadIsProvable(context.Background(), decodedDocumentParser{decoded}, model.Postgres, synthetic)
			t.Fatalf("incomplete compact function proof accepted; unsafe fixture upgraded to read=%v", upgraded)
		}
		return
	}
	t.Fatal("synthetic upstream fixture missing")
}
func TestCompactProofRequiresSelectIntoFlag(t *testing.T) {
	raw := []byte(`{"parser_version":"0.63.0","statements":[{"Query":{}}],"visit":[{"phase":"pre","hook":"statement","id":1,"parent":null,"payload":{"kind":"Query","query":{"body":{"kind":"Select"},"with":null}}},{"phase":"post","hook":"statement","id":1,"parent":null}]}`)
	if _, err := sqlast.DecodeDocument(raw); !errors.Is(err, sqlast.ErrProtocol) {
		t.Fatal("missing Select.into read-proof flag accepted as false")
	}
}
