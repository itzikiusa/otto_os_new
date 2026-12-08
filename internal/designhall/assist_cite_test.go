package designhall

import (
	"encoding/json"
	"reflect"
	"testing"
)

func designOfferedFixture() []OfferedRef {
	out := []OfferedRef{}
	for i, id := range []string{"A1", "B2"} {
		v := "v-" + id
		seq := int64(12)
		out = append(out, OfferedRef{Label: []string{"R1", "R2"}[i], ArtifactID: id, VersionID: &v, Seq: &seq, Title: "T" + id, Studio: "site", Format: "html", Status: "shipped", Source: "search"})
	}
	return out
}
func TestDesignCitationSourceMarkersNeedPureBracketGroup(t *testing.T) {
	if got := ScanCitationMarkers("rhythm from [R1], palette [R2, r3] and [R1] again"); !reflect.DeepEqual(got, []string{"R1", "R2", "R3"}) {
		t.Fatal(got)
	}
	for _, text := range []string{"see [the R1 layout] and [link](x) [R0] [R1000]", "unclosed [R1"} {
		if got := ScanCitationMarkers(text); len(got) != 0 {
			t.Fatal(got)
		}
	}
}
func TestDesignCitationSourceVerifyOfferedAndDropRest(t *testing.T) {
	r := VerifyCitations(designOfferedFixture(), "Borrowed the hero from [R1] and the grid from [R7].", json.RawMessage(`{"refs":["R2","A1@v12","B2@v3","ZZZ","otto://design/B2@approved"],"why":"  layout rhythm  "}`))
	labels := []string{}
	for _, c := range r.Cited {
		labels = append(labels, c.Label)
	}
	if !reflect.DeepEqual(labels, []string{"R1", "R2"}) || r.Cited[0].VersionID == nil || *r.Cited[0].VersionID != "v-A1" {
		t.Fatal(r)
	}
	for _, bad := range []string{"R7", "B2@v3", "ZZZ"} {
		found := false
		for _, x := range r.Unverified {
			found = found || x == bad
		}
		if !found {
			t.Fatal(bad, r)
		}
	}
	if r.Why == nil || *r.Why != "layout rhythm" {
		t.Fatal(r)
	}
}
func TestDesignCitationSourceNothingOfferedNothingVerifies(t *testing.T) {
	r := VerifyCitations(nil, "from [R1]", nil)
	if len(r.Cited) != 0 || !reflect.DeepEqual(r.Unverified, []string{"R1"}) {
		t.Fatal(r)
	}
	if got := VerifyCitations(designOfferedFixture(), "plain reply", nil); len(got.Cited) != 0 || len(got.Unverified) != 0 || got.Why != nil {
		t.Fatal(got)
	}
}
