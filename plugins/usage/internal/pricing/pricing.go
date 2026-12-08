// Package pricing preserves Otto's frozen source estimation rules. These are
// parity rate cards dated PricedAsOf, not a statement of current provider prices.
package pricing

import (
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"strings"
)

const PricedAsOf = "2026-10-11"

type rates struct {
	input, output         float64
	cacheRead             *float64
	threshold             uint64
	longInput, longOutput float64
}

func explicitRead(input, output, read float64) rates {
	return rates{input: input, output: output, cacheRead: &read}
}
func lookup(model string) *rates {
	m := cases.Lower(language.Und).String(model)
	card := rates{}
	switch {
	case strings.Contains(m, "fable") || strings.Contains(m, "mythos"):
		if strings.Contains(m, "fable-5-1") || strings.Contains(m, "mythos-5-1") {
			card = explicitRead(10, 50, .25)
		} else {
			card = rates{input: 10, output: 50}
		}
	case strings.Contains(m, "haiku"):
		switch {
		case strings.Contains(m, "3-5-haiku") || strings.Contains(m, "haiku-3-5"):
			card = rates{input: .8, output: 4}
		case strings.Contains(m, "3-haiku") || strings.Contains(m, "haiku-3"):
			card = rates{input: .25, output: 1.25}
		case strings.Contains(m, "haiku-5-5"):
			card = rates{input: .1, output: .5, threshold: 100000, longInput: .5, longOutput: 2.5}
		default:
			card = rates{input: 1, output: 5}
		}
	case strings.Contains(m, "opus"):
		if strings.Contains(m, "opus-5-5") {
			card = explicitRead(4, 20, .2)
		} else if legacyOpus(m) {
			card = rates{input: 15, output: 75}
		} else {
			card = rates{input: 5, output: 25}
		}
	case strings.Contains(m, "sonnet"):
		if strings.Contains(m, "sonnet-5") {
			card = rates{input: 2, output: 10}
		} else {
			card = rates{input: 3, output: 15}
		}
	case strings.Contains(m, "gpt-4o-mini") || strings.Contains(m, "o4-mini") || strings.Contains(m, "-mini"):
		card = rates{input: .15, output: .6}
	case strings.Contains(m, "gpt") || strings.Contains(m, "codex") || strings.Contains(m, "o3") || strings.Contains(m, "o1"):
		card = rates{input: 2.5, output: 10}
	default:
		return nil
	}
	return &card
}
func legacyOpus(m string) bool {
	if strings.Contains(m, "3-opus") || strings.Contains(m, "opus-3") {
		return true
	}
	index := strings.Index(m, "opus-4")
	if index < 0 {
		return false
	}
	rest := m[index+len("opus-4"):]
	if !strings.HasPrefix(rest, "-") {
		return rest == "" || rest[0] < '0' || rest[0] > '9'
	}
	rest = rest[1:]
	length := 0
	for length < len(rest) && rest[length] >= '0' && rest[length] <= '9' {
		length++
	}
	minor := rest[:length]
	return minor == "" || len(minor) >= 8 || minor == "0" || minor == "1"
}
func IsPriced(model string) bool { return lookup(model) != nil }
func EstimateCost(model string, input, output, cacheRead, cacheWrite uint64) float64 {
	return EstimateCostWith1h(model, input, output, cacheRead, cacheWrite, 0)
}

// EstimateCostWith1h charges the reported one-hour cache writes at twice the
// input rate. The remaining five-minute cache writes cost 1.25 times input.
func EstimateCostWith1h(model string, input, output, cacheRead, cacheWrite, cacheWrite1h uint64) float64 {
	card := lookup(model)
	if card == nil {
		card = &rates{input: 5, output: 25}
	}
	if card.threshold > 0 && input+cacheRead+cacheWrite > card.threshold {
		card = &rates{input: card.longInput, output: card.longOutput}
	}
	read := card.input * .1
	if card.cacheRead != nil {
		read = *card.cacheRead
	}
	// Round each multiplication before summing. Go otherwise permits fused
	// multiply-add on platforms where the original Rust arithmetic rounds twice.
	perMillion := func(tokens uint64, rate float64) float64 {
		return float64(float64(tokens) / 1000000 * rate)
	}
	oneHour := min(cacheWrite1h, cacheWrite)
	return perMillion(input, card.input) +
		perMillion(output, card.output) +
		perMillion(cacheRead, read) +
		perMillion(cacheWrite-oneHour, card.input*1.25) +
		perMillion(oneHour, card.input*2)
}
