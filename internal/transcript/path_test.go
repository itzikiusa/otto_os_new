package transcript

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

func TestRustPathOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/path-oracle/results.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		SourceSHA256 string `json:"source_sha256"`
		CasesSHA256  string `json:"cases_sha256"`
		Results      []struct {
			Op, Left, Right string
			ID              int
			Result          json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"testdata/path-oracle/main.rs": doc.SourceSHA256, "testdata/path-oracle/cases.json": doc.CasesSHA256} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != want {
			t.Fatalf("oracle input changed %s: %s", path, got)
		}
	}
	if doc.SourceSHA256 != "d1478a511977d55bb1ae181ce7e17df3de856a53ccbb313bc4fc1d032130b32b" {
		t.Fatal("unexpected oracle source", doc.SourceSHA256)
	}
	if len(doc.Results) != 46 {
		t.Fatal(len(doc.Results))
	}
	for _, v := range doc.Results {
		switch v.Op {
		case "join":
			var want string
			json.Unmarshal(v.Result, &want)
			if got := JoinPath(v.Left, v.Right); got != want {
				t.Fatalf("%d join %q != %q", v.ID, got, want)
			}
		case "parent":
			var want *string
			json.Unmarshal(v.Result, &want)
			got := ParentPath(v.Left)
			if (got == nil) != (want == nil) || (got != nil && *got != *want) {
				t.Fatalf("%d parent %v != %v", v.ID, got, want)
			}
		case "eq", "prefix":
			var want bool
			json.Unmarshal(v.Result, &want)
			got := PathEqual(v.Left, v.Right)
			if v.Op == "prefix" {
				got = PathStartsWith(v.Left, v.Right)
			}
			if got != want {
				t.Fatalf("%d %s %v != %v", v.ID, v.Op, got, want)
			}
		default:
			t.Fatal(v.Op)
		}
	}
}
