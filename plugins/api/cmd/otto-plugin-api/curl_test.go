package main

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestCurlMatchesBuiltInOracle(t *testing.T) {
	source, err := os.ReadFile("../../verification/curl_rust_oracle.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Curl string          `json:"curl"`
		Want json.RawMessage `json:"want"`
	}
	if err := json.Unmarshal(source, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.Curl, func(t *testing.T) {
			input := map[string]any{"version": 1, "input": map[string]any{"op": "curl-import", "curl": tc.Curl}}
			frame, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			got := process(frame)
			parsed, ok := got.Output.(curlResult)
			if !ok || got.Error != "" {
				t.Fatalf("invalid cURL worker result: %+v", got)
			}
			switch tc.Curl {
			case "curl -Xstraße https://example.invalid/", `curl -d '["\ud800"]' https://example.invalid/`:
				if parsed.Parsed != nil {
					t.Fatalf("expected native parser: got %+v", got)
				}
				return
			}
			if !bytes.Contains(tc.Want, []byte(`"body_mode"`)) {
				if parsed.Parsed != nil {
					t.Fatalf("missing URL: got %+v", got)
				}
				return
			}
			encoded, err := json.Marshal(parsed.Parsed)
			if err != nil {
				t.Fatal(err)
			}
			var expected, actual any
			if err := json.Unmarshal(tc.Want, &expected); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(encoded, &actual); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(expected, actual) {
				t.Fatalf("got  %s\nwant %s", encoded, tc.Want)
			}
		})
	}
}
