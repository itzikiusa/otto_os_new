package skillshttp

import (
	"encoding/json"
	"os"
	"testing"
)

func TestPinnedRouteInventoryMatchesEveryExplicitBinding(t *testing.T) {
	raw, e := os.ReadFile("route-inventory.json")
	if e != nil {
		t.Fatal(e)
	}
	var manifest struct {
		SourceRevision string `json:"source_revision"`
		Explicit       int    `json:"explicit_methods"`
		Templates      int    `json:"templates"`
		Heads          int    `json:"implicit_HEAD"`
		Routes         []struct{ Method, Pattern string }
	}
	if e = json.Unmarshal(raw, &manifest); e != nil {
		t.Fatal(e)
	}
	if manifest.SourceRevision != "1f2ef5417569cd885d4768c34f10deca770c4b6d" || manifest.Explicit != 33 || manifest.Templates != 24 || manifest.Heads != 14 {
		t.Fatal("pinned source inventory changed", manifest)
	}
	expected := map[HTTPBinding]bool{}
	for _, r := range manifest.Routes {
		b := HTTPBinding{r.Method, r.Pattern}
		if expected[b] {
			t.Fatal("duplicate inventory", b)
		}
		expected[b] = true
	}
	patterns := map[string]bool{}
	heads := 0
	for _, b := range HTTPBindings() {
		if !expected[b] {
			t.Fatal("invented binding", b)
		}
		delete(expected, b)
		patterns[b.Pattern] = true
		if b.Method == "GET" {
			heads++
		}
	}
	if len(expected) != 0 || len(patterns) != 24 || heads != 14 {
		t.Fatal("missing source routes", expected, len(patterns), heads)
	}
}
