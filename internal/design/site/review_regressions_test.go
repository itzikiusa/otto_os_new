package site

import (
	"otto/internal/orderedjson"
	"strconv"
	"testing"
)

func TestSourceReviewHEADRetainsRepresentationLength(t *testing.T) {
	f := privateSite(t)
	site, _ := siteParts(t, f)
	base := "/design/artifacts/" + site.Artifact.ID
	for _, path := range []string{base + "/preview", base + "/publishes", base + "/preview?version=missing"} {
		get := f.call("root", "GET", path, "")
		head := f.call("root", "HEAD", path, "")
		if head.Code != get.Code || head.Body.Len() != 0 {
			t.Fatalf("%s HEAD status/body %d/%q GET%d", path, head.Code, head.Body.String(), get.Code)
		}
		if actual, want := head.Header().Get("Content-Length"), strconv.Itoa(get.Body.Len()); actual != want {
			t.Errorf("%s HEAD representation length got %q want %q", path, actual, want)
		}
	}
}

func TestSourceReviewColorUsesRustFloatGrammar(t *testing.T) {
	for _, s := range []string{"rgb(0x1p0,2,3)", "rgb(1_0,2,3)"} {
		if got := ParseColor(s); got != nil {
			t.Errorf("source Rust f64 rejects %q got %v", s, *got)
		}
	}
	if got := ParseColor("rgb(1e-999,2,3)"); got == nil || got[0] != 0 {
		t.Errorf("source underflow accepted zero got%v", got)
	}
}

func TestSourceReviewMaterializedFloatNumberPropsAndLegacyTokens(t *testing.T) {
	var p Props
	if e := p.UnmarshalJSON([]byte(`{"value":1.5,"integral_float":1e0,"count":2}`)); e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct{ key, want string }{{"value", "1.5"}, {"integral_float", "1.0"}, {"count", "2"}} {
		if got := Text(p, c.key); got != c.want {
			t.Errorf("source Value Number %s got%q want%q", c.key, got, c.want)
		}
	}
	kit, e := orderedjson.Decode([]byte(`{"legacy":{"scale":{"$value":1.5}}}`))
	if e != nil {
		t.Fatal(e)
	}
	tokens := TokensOf(kit)
	if len(tokens) != 1 || tokens[0].Path != "legacy.scale" || tokens[0].Value != "1.5" {
		t.Errorf("source finite Number legacy token lost: %+v", tokens)
	}
}
