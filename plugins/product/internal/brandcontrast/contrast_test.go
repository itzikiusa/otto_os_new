package brandcontrast

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestContrastRatiosNormalizeHexAndIgnoreAlpha(t *testing.T) {
	for _, test := range []struct {
		left, right string
		want        float64
	}{
		{"#000000", "#FFFFFF", 21},
		{" #fff ", "#FFFFFF00", 1},
		{"#5B3DF5", "#FFFFFF", 6.12},
	} {
		if got, ok := Ratio(test.left, test.right); !ok || got != test.want {
			t.Errorf("Ratio(%q, %q) = %v, %v; want %v", test.left, test.right, got, ok, test.want)
		}
	}
	if _, ok := Ratio("red", White); ok {
		t.Fatal("named colors must be rejected")
	}
	for ratio, want := range map[float64]string{21: "AAA", 7: "AAA", 4.5: "AA", 3: "AA-large", 2.9: "fail"} {
		if got := Level(ratio); got != want {
			t.Errorf("Level(%v) = %s; want %s", ratio, got, want)
		}
	}
}

func TestReportKeepsColorOrderAndUsesInkForWarnings(t *testing.T) {
	colors := []Color{{"primary", "#5B3DF5"}, {"mid", "#9A9A9A"}, {"ink", "#595959"}, {"text", "#000000"}}
	got := Report(colors)
	if got.Ink.Name == nil || *got.Ink.Name != "ink" || len(got.Colors) != 4 || len(got.Pairs) != 6 {
		t.Fatalf("unexpected report: %+v", got)
	}
	if got.Pairs[0].A != "primary" || got.Pairs[0].B != "mid" || got.Colors[2].OnInk != 1 {
		t.Fatalf("unexpected pair order or same-color ratio: %+v", got)
	}
	want := "color.mid (#9A9A9A) is below 3:1 on both white (2.8) and ink (2.5) — don't use it for text or icons"
	for _, warning := range Warnings(got) {
		if warning == want {
			return
		}
	}
	t.Fatalf("expected current impact warning %q, got %v", want, Warnings(got))
}

func TestReportDefaultsAndBoundsMatchLegacyImpact(t *testing.T) {
	empty, err := json.Marshal(Report(nil))
	if err != nil || string(empty) != `{"ink":{"name":null,"hex":"#000000"},"colors":[],"pairs":[]}` {
		t.Fatalf("empty report: %s, %v", empty, err)
	}
	colors := []Color{{"first", "#222222"}, {"second", "#222222"}}
	if ink := InkOf(colors); ink.Name == nil || *ink.Name != "first" {
		t.Fatalf("expected first darkest color: %+v", ink)
	}
	for i := 0; i < 70; i++ {
		colors = append(colors, Color{fmt.Sprint(i), "#FFFFFF"})
	}
	if got := len(Report(colors).Pairs); got != 2100 {
		t.Fatalf("pair cap: %d", got)
	}
}
