package outline

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The expected nodes come from the Rust Markdown parser in claude_ade at
// 371648f89, crates/otto-ide/src/lsp_service/symbols.rs. The first document is
// the README seeded by ui/e2e/ide-preview-fixtures.ts.
func TestHandleMatchesRustMarkdownOutline(t *testing.T) {
	data, err := os.ReadFile("testdata/rust-parity.json")
	if err != nil {
		t.Fatal(err)
	}

	var cases []struct {
		Name    string          `json:"name"`
		Input   json.RawMessage `json:"input"`
		Symbols json.RawMessage `json:"symbols"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			result, err := Handle(tc.Input)
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			// Compare decoded values so equivalent JSON string escapes match.
			var want, gotValue any
			if err := json.Unmarshal(tc.Symbols, &want); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(got, &gotValue); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotValue, want) {
				t.Fatalf("outline = %s, want %s", got, tc.Symbols)
			}
		})
	}
}

func TestHandleRejectsMalformedInput(t *testing.T) {
	cases := []string{
		`{`,
		`null`,
		`[]`,
		`{"source":"# Heading"}`,
		`{"path":"readme.md"}`,
		`{"path":"readme.md","source":null}`,
		`{"path":null,"source":"# Heading"}`,
		`{"path":"readme.md","source":false}`,
	}
	for _, input := range cases {
		t.Run(input, func(t *testing.T) {
			if _, err := Handle(json.RawMessage(input)); err == nil {
				t.Fatal("expected an invalid input error")
			}
		})
	}
}

func BenchmarkHandleMarkdownOutline(b *testing.B) {
	source := strings.Repeat("## Section\n\nText with a [link](guide.md).\n\n```go\nfmt.Println(42)\n```\n\n", 256)
	input, err := json.Marshal(map[string]string{"path": "README.md", "source": source})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(input)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Handle(input); err != nil {
			b.Fatal(err)
		}
	}
}
