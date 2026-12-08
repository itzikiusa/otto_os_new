package site

import (
	"encoding/json"
	"otto/internal/designhall"
	"otto/internal/orderedjson"
	"testing"
)

func TestSourceCatalogAndMediaSlots(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range append(append([]string{}, SectionBlocks...), ItemBlocks...) {
		if seen[s] {
			t.Fatal("duplicate", s)
		}
		seen[s] = true
	}
	if len(SectionBlocks) < 25 {
		t.Fatal("section catalog incomplete")
	}
	for _, s := range SectionBlocks {
		for _, m := range MediaSlot(s) {
			found := false
			for _, b := range ItemBlocks {
				found = found || b == m
			}
			if !found {
				t.Fatal(s, m)
			}
		}
	}
}
func TestSourceSiteParseDefaultsAndRenderedRefs(t *testing.T) {
	doc, e := ParseSiteDoc([]byte(`{"type":"otto-site","version":1,"pages":[{"id":"home","sections":[{"id":"hero","block":"hero/split","props":{"headline":"Hi"},"blocks":[{"id":"card","block":"embed/3d","props":{"src":"otto://design/CARD@approved"}}]},{"id":"g","block":"media/gallery","blocks":[{"id":"i1","block":"embed/image","props":{"src":"otto://design/IMG"}}]},{"id":"off","block":"media/video","hidden":true,"props":{"poster":"otto://design/HIDDEN"}}]}]}`))
	if e != nil {
		t.Fatal(e)
	}
	if doc.Pages[0].Slug != "" || doc.Pages[0].Sections[0].Style.Spacing != "" {
		t.Fatal(doc)
	}
	refs := doc.RenderedRefs()
	if len(refs) != 2 || refs[0] != (RenderedRef{"otto://design/CARD@approved", "embed"}) || refs[1] != (RenderedRef{"otto://design/IMG", "image"}) {
		t.Fatal(refs)
	}
	if _, e = ParseSiteDoc([]byte(`{"type":"nope","version":1}`)); e == nil {
		t.Fatal("wrong site type")
	}
}
func TestSourceTypedRoundTripOmitsAbsentProvenance(t *testing.T) {
	doc, e := ParseSiteDoc([]byte(`{"type":"otto-site","version":1,"pages":[{"id":"home","title":"Home","slug":"","sections":[{"id":"hero","block":"hero/split"},{"id":"faq","block":"faq/accordion","derived_from":"otto://design/SITE2@v12#faq"}]}]}`))
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(doc)
	if e != nil {
		t.Fatal(e)
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		t.Fatal(e)
	}
	o := v.(*orderedjson.Object)
	if _, ok := o.Get("brand"); ok {
		t.Fatal("absent brand serialized")
	}
	sections := doc.Pages[0].Sections
	if sections[0].DerivedFrom != nil || sections[1].DerivedFrom == nil || *sections[1].DerivedFrom != "otto://design/SITE2@v12#faq" {
		t.Fatal(sections)
	}
	if e = designhall.ValidateSite(v); e != nil {
		t.Fatal(string(raw), e)
	}
}
