package serdejson

import (
	"encoding/json"
	"os"
	"testing"
)

func TestContentFrozenActionPayloadOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/action-content-oracle.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID, Kind string
		Raw      []byte
		Result   struct {
			Category, Error string
			Line, Column    int
			Value           map[string]json.RawMessage
		}
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 62 {
		t.Fatal(len(cases))
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			s := Schema{}
			add := func(name string, kind Kind) {
				s.Fields = append(s.Fields, Field{Name: name, Kind: kind, Required: true})
			}
			switch c.Kind {
			case "spawn_sessions":
				s.Name = "variant Action::SpawnSessions"
				add("provider", String)
				add("count", Uint8)
			case "broadcast":
				s.Name = "variant Action::Broadcast"
				add("text", String)
			case "open_connection":
				s.Name = "variant Action::OpenConnection"
				add("connection_id", String)
			case "run_command":
				s.Name = "variant Action::RunCommand"
				add("session_id", String)
				add("text", String)
			default:
				t.Fatal(c.Kind)
			}
			values, e := ParseContent(c.Raw, s)
			if c.Result.Category == "ok" {
				if e != nil {
					t.Fatal(e)
				}
				for _, f := range s.Fields {
					var got, want any
					if err := json.Unmarshal(values[f.Name], &got); err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal(c.Result.Value[f.Name], &want); err != nil {
						t.Fatal(err)
					}
					if got != want {
						t.Fatal(got, want)
					}
				}
			} else if e == nil || e.Error() != c.Result.Error || e.Path != "" || e.Line != 0 || e.Column != 0 || e.Category != Data {
				t.Fatalf("got %#v (%v), want %+v", e, e, c.Result)
			}
		})
	}
}

func TestContentCaptureStrictBeforePayload(t *testing.T) {
	s := Schema{Name: "Payload", Fields: []Field{{Name: "name", Kind: String, Required: true}}}
	_, e := ParseContent([]byte(`{"name":false,"future":"\ud800"}`), s)
	if e == nil || e.Category != Syntax || e.Line != 1 {
		t.Fatal(e)
	}
}

func TestContentSingleFieldExtraSequenceUsesSourceSingular(t *testing.T) {
	_, e := ParseContent([]byte(`["x","extra"]`), Schema{Name: "variant Action::Broadcast", Fields: []Field{{Name: "text", Kind: String, Required: true}}})
	if e == nil || e.Error() != "invalid length 2, expected 1 element in sequence" {
		t.Fatal(e)
	}
}
