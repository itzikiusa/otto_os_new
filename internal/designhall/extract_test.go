package designhall

import (
	"strings"
	"testing"
)

func findRef(e Extraction, id, rel, node string) bool {
	for _, r := range e.Refs {
		if r.Target.URI != nil && r.Target.URI.ArtifactID == id && r.Rel == rel && ((r.SrcNode == nil && node == "") || (r.SrcNode != nil && *r.SrcNode == node)) {
			return true
		}
	}
	return false
}
func TestExtractHTMLVisibleTextAndAttributeRelations(t *testing.T) {
	e := Extract("html", []byte(`<html><head><style>.x{color:red}</style><script>var a="otto://design/SCRIPT";</script></head><body><section id="hero"><h1>Rewards &amp; more</h1><img id="card" src="otto://design/CARD@approved#view:hero"><a data-id="nope" href="otto://design/FAQ">FAQ</a></section></body></html>`))
	if !findRef(e, "CARD", "embeds", "card") || !findRef(e, "FAQ", "references", "") {
		t.Fatalf("refs=%#v", e.Refs)
	}
	if !strings.Contains(e.Text, "Rewards & more") || strings.Contains(e.Text, "color") || strings.Contains(e.Text, "var a") {
		t.Fatalf("text=%q", e.Text)
	}
}
func TestExtractDiagramSourceNodes(t *testing.T) {
	e := Extract("mermaid", []byte("flowchart TD\n  Join --> Pay\n  click Join \"otto://design/SIGNUP@latest\"\n"))
	if len(e.Refs) != 1 || !findRef(e, "SIGNUP", "describes", "Join") {
		t.Fatalf("%#v", e)
	}
	e = Extract("d2", []byte("join: Join\njoin.link: otto://design/SIGNUP\n"))
	if !findRef(e, "SIGNUP", "describes", "join") {
		t.Fatalf("%#v", e)
	}
}
func TestExtractSceneLegacyAndSearchNames(t *testing.T) {
	e := Extract("scene3d", []byte(`{"type":"otto-scene3d","version":1,"objects":[{"id":"floor","type":"plane","name":"Floor"},{"id":"hero","type":"gltf","attachment_id":"01ATT","notes":"the gift box"}]}`))
	if len(e.Refs) != 1 || e.Refs[0].Target.LegacyID == nil || *e.Refs[0].Target.LegacyID != "01ATT" || e.Refs[0].Rel != "embeds" || *e.Refs[0].SrcNode != "hero" {
		t.Fatalf("refs=%#v", e.Refs)
	}
	if !strings.Contains(e.Text, "Floor") || !strings.Contains(e.Text, "gift box") {
		t.Fatal(e.Text)
	}
}
func TestExtractSceneV2ModelsBrandTokensAndViews(t *testing.T) {
	b := []byte(`{"type":"otto-scene3d","version":2,"brand":"otto://design/BRAND@approved","cameras":[{"id":"hero","name":"Hero angle","position":[1,1,1]}],"states":[{"id":"flipped","name":"Flipped"}],"objects":[{"id":"card","type":"box","material":{"color":"token:color.violet"}},{"id":"gift","type":"gltf","src":"otto://design/GIFT@v3"}]}`)
	e := Extract("scene3d", b)
	if !findRef(e, "BRAND", "uses_tokens", "") || !findRef(e, "GIFT", "embeds", "gift") {
		t.Fatalf("refs=%#v", e.Refs)
	}
	for _, s := range []string{"color.violet", "Hero angle", "Flipped"} {
		if !strings.Contains(e.Text, s) {
			t.Fatal(e.Text)
		}
	}
	ids := NodeIDs("scene3d", b)
	if !ids["view:hero"] || !ids["state:flipped"] || !ids["card"] || ids["view:card"] {
		t.Fatal(ids)
	}
}
func TestExtractSiteKeysAndMalformedRefs(t *testing.T) {
	e := Extract("otto-site", []byte(`{"type":"otto-site","brand":"otto://design/BRAND","pages":[{"id":"home","sections":[{"id":"s1","block":"media/3d-embed","props":{"src":"otto://design/CARD@v3#view:hero","headline":"Win more"}},{"id":"s2","block":"custom/html","props":{"link":"otto://design/@nope"}}]}]}`))
	if !findRef(e, "BRAND", "uses_tokens", "") || !findRef(e, "CARD", "embeds", "s1") || !strings.Contains(e.Text, "Win more") {
		t.Fatalf("%#v", e)
	}
	broken := false
	for _, r := range e.Refs {
		if r.Target.Malformed != nil && r.SrcNode != nil && *r.SrcNode == "s2" {
			broken = true
		}
		if r.Target.URI != nil && r.Target.URI.ArtifactID == "CARD" && r.Target.URI.Version.Seq != 3 {
			t.Fatal(r)
		}
	}
	if !broken {
		t.Fatal("missing malformed")
	}
}
func TestExtractCanvasInnerSource(t *testing.T) {
	e := Extract("otto-canvas", []byte(`{"type":"otto-canvas","version":1,"format":"mermaid","source":"flowchart LR\n A[Start] --> B\n click A \"otto://design/FRAME\"\n"}`))
	if len(e.Refs) != 1 || !findRef(e, "FRAME", "describes", "A") || !strings.Contains(e.Text, "Start") {
		t.Fatalf("%#v", e)
	}
}
func TestExtractBinariesAndGarbage(t *testing.T) {
	e := Extract("png", []byte{0x89, 0x50, 0xff})
	if len(e.Refs) != 0 || e.Text != "" {
		t.Fatal(e)
	}
	if len(Extract("excalidraw", []byte("not json otto://design/X1")).Refs) != 1 {
		t.Fatal("legacy")
	}
	if NodeIDs("glb", []byte("glTF")) != nil {
		t.Fatal("binary ids")
	}
}
func TestExtractNodeIDsJSONAndHTML(t *testing.T) {
	ids := NodeIDs("scene3d", []byte(`{"objects":[{"id":"a"},{"id":"b"}],"groups":[{"id":"g"}]}`))
	if !ids["a"] || !ids["g"] {
		t.Fatal(ids)
	}
	ids = NodeIDs("html", []byte(`<div id="hero"></div><p data-id="x" id='faq'>`))
	if !ids["hero"] || !ids["faq"] || ids["x"] {
		t.Fatal(ids)
	}
	if NodeIDs("mermaid", []byte("graph TD")) != nil {
		t.Fatal("diagram ids")
	}
}
func TestExtractBoundedOrderedDeduplicatedAndUTF8(t *testing.T) {
	e := Extract("mermaid", []byte(strings.Repeat("click A \"otto://design/X\"\n", 600)))
	if len(e.Refs) != 1 {
		t.Fatal(len(e.Refs))
	}
	var b strings.Builder
	for i := 0; i < 600; i++ {
		b.WriteString("otto://design/X")
		b.WriteString(strings.Repeat("a", i%60))
		b.WriteByte(' ')
	}
	if len(Extract("mermaid", []byte(b.String())).Refs) > 500 {
		t.Fatal("ref bound")
	}
	e = Extract("d2", []byte(strings.Repeat("é", 40000)))
	if len(e.Text) > 65536 || !strings.HasSuffix(e.Text, "é") {
		t.Fatal("text boundary")
	}
}
func TestExtractBrandLogosTokensAndVoice(t *testing.T) {
	e := Extract("otto-brand", []byte(`{"$schema":"otto-brand/1","name":"Acme Brand Kit","color":{"primary":{"$value":"#5B3DF5","$description":"Buttons and links"}},"font":{"display":{"$value":"Inter, system-ui"}},"logos":[{"name":"Acme wordmark","kind":"full","asset":"otto://design/LOGO@approved"},{"name":"Blob mark","kind":"mark","asset":"blob:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}],"imagery":{"summary":"Product renders","moodboard":"otto://design/MOOD"},"voice":{"summary":"Warm, confident, never salesy.","do":["Join free"],"dont":["Submit"]}}`))
	if !findRef(e, "LOGO", "embeds", "logos.full") || !findRef(e, "MOOD", "references", "") || len(e.Refs) != 2 {
		t.Fatalf("refs=%#v", e.Refs)
	}
	for _, needle := range []string{"Acme Brand Kit", "primary", "color.primary", "Buttons and links", "Inter, system-ui", "Acme wordmark", "Warm, confident", "Join free", "Submit", "Product renders"} {
		if !strings.Contains(e.Text, needle) {
			t.Errorf("%s absent in %q", needle, e.Text)
		}
	}
}
func TestExtractBrandMalformedAndNonJSON(t *testing.T) {
	e := Extract("otto-brand", []byte(`{"logos":[{"name":"x","kind":"mark","asset":"otto://design/@bad"}]}`))
	if len(e.Refs) == 0 || e.Refs[0].Target.Malformed == nil {
		t.Fatal(e)
	}
	if len(Extract("otto-brand", []byte("not json otto://design/X1")).Refs) != 1 {
		t.Fatal("legacy")
	}
	e = Extract("otto-brand", []byte("[1,2]"))
	if len(e.Refs) != 0 || e.Text != "" {
		t.Fatal(e)
	}
}
func TestExtractSiteOriginalEmbedBrandImagesProvenanceAndCopy(t *testing.T) {
	e := Extract("otto-site", []byte(`{"type":"otto-site","version":1,"title":"Rewards+","brand":"otto://design/KIT","pages":[{"id":"home","title":"Home","sections":[{"id":"hero","block":"hero/split","props":{"headline":"Every purchase moves you up.","primary_href":"page:tiers"},"blocks":[{"id":"card","block":"embed/3d","props":{"src":"otto://design/CARD@approved","alt":"A rotating card"}}]},{"id":"faq2","block":"faq/accordion","derived_from":"otto://design/SPRING@v12#faq","blocks":[{"id":"q1","block":"item/faq","props":{"question":"Do points expire?","answer":"Never."}}]},{"id":"feat","block":"features/alternating","blocks":[{"id":"f1","block":"item/feature","props":{"title":"Fast","image":"otto://design/SHOT@v3"}}]}]}]}`))
	if !findRef(e, "KIT", "uses_tokens", "") || !findRef(e, "CARD", "embeds", "card") || !findRef(e, "SPRING", "derived_from", "faq2") || !findRef(e, "SHOT", "embeds", "f1") {
		t.Fatal(e)
	}
	for _, r := range e.Refs {
		if r.Target.URI != nil {
			u := r.Target.URI
			if u.ArtifactID == "KIT" && u.Version.Kind != VersionDefault || u.ArtifactID == "CARD" && u.Version.Kind != VersionApproved || u.ArtifactID == "SPRING" && (u.Version.Kind != VersionSeq || u.Version.Seq != 12) || u.ArtifactID == "SHOT" && (u.Version.Kind != VersionSeq || u.Version.Seq != 3) {
				t.Fatal(u)
			}
		}
	}
	for _, want := range []string{"Rewards+", "Every purchase moves you up.", "Do points expire?", "Never.", "A rotating card", "Fast"} {
		if !strings.Contains(e.Text, want) {
			t.Error(want, e.Text)
		}
	}
	if strings.Contains(e.Text, "page:tiers") || strings.Contains(e.Text, "hero/split") {
		t.Fatal(e.Text)
	}
}
func TestExtractSiteOriginalMalformedAndLegacy(t *testing.T) {
	e := Extract("otto-site", []byte(`{"type":"otto-site","pages":[{"id":"p","sections":[{"id":"s2","block":"cta/band","props":{"link":"otto://design/@nope"}}]}]}`))
	found := false
	for _, r := range e.Refs {
		if r.Target.Malformed != nil && r.SrcNode != nil && *r.SrcNode == "s2" {
			found = true
		}
	}
	if !found {
		t.Fatal(e)
	}
	if len(Extract("otto-site", []byte("not json otto://design/X1")).Refs) != 1 {
		t.Fatal("legacy")
	}
}
