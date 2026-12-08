package pricing

import (
	"math"
	"testing"
)

func TestCacheEstimateMatchesRustRounding(t *testing.T) {
	got := EstimateCostWith1h("claude-opus-5-5", 1067006, 1226740, 394180, 1876905, 1393252)
	if bits := math.Float64bits(got); bits != 0x40453914983d7906 {
		t.Fatalf("cost = %.17g (%#x), want Rust rounding", got, bits)
	}
}

func TestFrozenSourceRateCardsAndSpecificPrecedence(t *testing.T) {
	for _, tt := range []struct {
		model string
		want  float64
	}{{"claude-opus-4-20250514", 110.25}, {"claude-opus-4-1", 110.25}, {"claude-opus-4-5", 36.75}, {"claude-opus-5-5", 29.2}, {"claude-fable-5-1-opus", 72.75}, {"claude-fable-5", 73.5}, {"claude-sonnet-5-5", 14.7}, {"claude-sonnet-4-6", 22.05}, {"claude-haiku-3-5", 5.88}, {"claude-3-haiku", 1.8375}, {"gpt-4o-mini", 0.9525}, {"codex", 15.875}, {"unrecognized", 36.75}} {
		got := EstimateCost(tt.model, 1000000, 1000000, 1000000, 1000000)
		if math.Abs(got-tt.want) > 1e-9 {
			t.Fatal(tt.model, got, tt.want)
		}
	}
	if IsPriced("unrecognized") || !IsPriced("CLAUDE-SONNET-4") || PricedAsOf != "2026-10-11" {
		t.Fatal("source metadata/matching")
	}
}
func TestFrozenLongPromptThresholdUsesAllPromptClasses(t *testing.T) {
	if got := EstimateCost("claude-haiku-5-5", 100000, 0, 0, 0); math.Abs(got-0.01) > 1e-12 {
		t.Fatal(got)
	}
	if got := EstimateCost("claude-haiku-5-5", 100001, 0, 0, 0); math.Abs(got-0.0500005) > 1e-12 {
		t.Fatal(got)
	}
	if got := EstimateCost("claude-haiku-5-5", 1, 1, 100000, 0); math.Abs(got-0.005003) > 1e-12 {
		t.Fatal(got)
	}
	if EstimateCost("anything", 0, 0, 0, 0) != 0 {
		t.Fatal("empty turn")
	}
}

func TestSourceUnicodeLowercaseDoesNotInventMiniTier(t *testing.T) {
	// Rust's Unicode lowercase expands U+0130 into i + combining dot.
	// That model still matches the generic gpt family, not the ASCII -mini arm.
	got := EstimateCost("GPT-MİNİ", 1000000, 0, 0, 0)
	if got != 2.5 {
		t.Fatal(got)
	}
}

func TestCacheWriteTTLsUseCurrentSourceRates(t *testing.T) {
	const model = "claude-opus-4-8"
	for _, tt := range []struct {
		oneHour uint64
		want    float64
	}{
		{0, 6.25},
		{1_000_000, 10},
		{400_000, 7.75},
		{5_000_000, 10},
	} {
		got := EstimateCostWith1h(model, 0, 0, 0, 1_000_000, tt.oneHour)
		if math.Abs(got-tt.want) > 1e-9 {
			t.Errorf("%d one-hour tokens: got %f, want %f", tt.oneHour, got, tt.want)
		}
	}
}
