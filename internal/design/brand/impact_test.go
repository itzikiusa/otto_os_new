package brand

import (
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/designhall"
	"reflect"
	"strings"
	"testing"
)

func sourceImpactKit(primary string, card float64) BrandModel {
	return FromBytes([]byte(fmt.Sprintf(`{"color":{"primary":{"$value":%q},"ink":{"$value":"#14122B"}},"type":{"display":{"size":64,"line":72,"weight":800}},"radius":{"card":{"$value":%v}}}`, primary, card)))
}
func sourceImpactArt(id, studio string, minute int64) designhall.DesignArtifact {
	at, _ := chronotime.FromUnix(1790164800+minute*60, 0)
	return designhall.DesignArtifact{ID: id, WorkspaceID: "w", Studio: studio, Format: "otto-site", Title: id, Status: "draft", Tags: []string{}, StoryIDs: []string{}, Meta: json.RawMessage("null"), CreatedBy: "u", CreatedByKind: "user", CreatedAt: at, UpdatedAt: at}
}
func strImpact(s string) *string { return &s }
func TestSourceBrandImpactDiffReportsChangedAddedRemoved(t *testing.T) {
	old := sourceImpactKit("#5B3DF5", 14)
	next := sourceImpactKit("#0F9D8A", 14)
	next.Space = append(next.Space, PxTok{Name: "md", PX: 16})
	next.Types = nil
	want := []TokenChange{{Token: "color.primary", Change: "changed", Before: strImpact("#5B3DF5"), After: strImpact("#0F9D8A")}, {Token: "space.md", Change: "added", After: strImpact("16px")}, {Token: "type.display", Change: "removed", Before: strImpact("64/72/800")}}
	if got := Diff(old, next); !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
	if len(Diff(old, old)) != 0 {
		t.Fatal("source unchanged diff")
	}
}
func TestSourceBrandImpactTokenRefsCoverBothForms(t *testing.T) {
	kit := sourceImpactKit("#5B3DF5", 14)
	css := CSSIndex(kit)
	site := `{"brand":"otto://design/KIT","hero":{"bg":"token:color.primary","radius":"token:radius.card"},"h1":{"size":"token:type.display.size"},"x":"mytoken:color.ink","y":"token:nope.thing","z":"token:color"}`
	want := []string{"color.primary", "radius.card", "type.display"}
	if got := TokenRefs(site, css); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	html := `<style>.cta{background:var(--brand-color-primary);border-radius:var(--brand-radius-card)}h1{font-size:var(--brand-type-display-size)} .x{color:var(--brand-color-unknown)} a{--my--brand-color-ink:1}</style>`
	if got := TokenRefs(html, css); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}
func TestSourceBrandImpactConsumersAndSummaryOriginalAssertions(t *testing.T) {
	old, next := sourceImpactKit("#5B3DF5", 14), sourceImpactKit("#0F9D8A", 14)
	changes := Diff(old, next)
	changed := map[string]bool{}
	for _, c := range changes {
		changed[c.Token] = true
	}
	css := CSSIndex(old, next)
	hero := Consumer(sourceImpactArt("hero", "site", 1), "follow_approved", nil, strImpact("token:color.primary token:radius.card"), css, changed)
	if !reflect.DeepEqual(hero.Tokens, []string{"color.primary", "radius.card"}) || !reflect.DeepEqual(hero.Affected, []string{"color.primary"}) || hero.WholeKit || !hero.Scanned {
		t.Fatal(hero)
	}
	card := Consumer(sourceImpactArt("card", "3d", 2), "pinned", strImpact("v4"), strImpact("var(--brand-radius-card)"), css, changed)
	if len(card.Affected) != 0 {
		t.Fatal("radius didn't change", card)
	}
	theme := Consumer(sourceImpactArt("theme", "site", 3), "follow_latest", nil, strImpact("{}"), css, changed)
	if !theme.WholeKit || !reflect.DeepEqual(theme.Affected, []string{"color.primary"}) {
		t.Fatal(theme)
	}
	png := Consumer(sourceImpactArt("png", "graphics", 4), "follow_approved", nil, nil, css, changed)
	if png.Scanned || !png.WholeKit || len(png.Affected) == 0 {
		t.Fatal(png)
	}
	resp := Summarize("kit", "approved", &designhall.DesignVersion{ID: "v4id", Seq: 4}, changes, []BrandConsumer{card, hero, theme, png}, 2, Report(next), []string{})
	if resp.ArtifactCount != 4 || resp.StudioCount != 3 || resp.AffectedCount != 3 || resp.AffectedStudioCount != 2 {
		t.Fatal(resp)
	}
	if resp.ByStudio[0] != (StudioCount{"site", 2}) || resp.HiddenCount != 2 || resp.BaseSeq == nil || *resp.BaseSeq != 4 {
		t.Fatal(resp)
	}
	order := []string{}
	for _, c := range resp.Consumers {
		order = append(order, c.Artifact.ID)
	}
	if !reflect.DeepEqual(order, []string{"png", "theme", "hero", "card"}) {
		t.Fatal(order)
	}
	encoded, e := json.Marshal(resp)
	if e != nil {
		t.Fatal(e)
	}
	var wire map[string]any
	if e = json.Unmarshal(encoded, &wire); e != nil {
		t.Fatal(e)
	}
	if wire["changes"].([]any)[0].(map[string]any)["token"] != "color.primary" {
		t.Fatal(wire)
	}
	if _, ok := wire["contrast"].(map[string]any)["colors"].([]any); !ok {
		t.Fatal(wire)
	}
}
func TestSourceBrandImpactStudioCountsSortCountThenName(t *testing.T) {
	got := StudioCounts([]string{"site", "3d", "site", "frames", "3d", "site"})
	if !reflect.DeepEqual(got, []StudioCount{{"site", 3}, {"3d", 2}, {"frames", 1}}) {
		t.Fatal(got)
	}
}
func TestBrandImpactBoundedRefsAndConservativeUnavailableHeads(t *testing.T) {
	css := CSSIndex(sourceImpactKit("#5B3DF5", 14))
	text := strings.Repeat("token:nope.thing ", MaxRefsPerDocument) + "token:color.primary var(--brand-color-primary)"
	if refs := TokenRefs(text, css); len(refs) != 0 {
		t.Fatal("combined source ref cap bypassed", refs)
	}
	text = "mytoken:color.ink --my--brand-color-ink token:..color..primary.size"
	if refs := TokenRefs(text, css); !reflect.DeepEqual(refs, []string{"color.primary"}) {
		t.Fatal(refs)
	}
	changed := map[string]bool{"space.md": true, "color.primary": true}
	out := Consumer(sourceImpactArt("binary", "graphics", 1), "pinned", strImpact("V"), nil, css, changed)
	if !out.WholeKit || out.Scanned || !reflect.DeepEqual(out.Affected, []string{"color.primary", "space.md"}) {
		t.Fatal(out)
	}
}
