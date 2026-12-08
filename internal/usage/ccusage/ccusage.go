// Package ccusage is the opt-in source ccusage comparison leaf. Importing it
// never discovers or executes a process; only an explicit Run does so.
package ccusage

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"otto/internal/serdejson"
)

const Timeout = 120 * time.Second

type TheirCell struct {
	Day    string
	Model  string
	Totals TokenTotals
}
type Diff struct {
	Rows         []CcusageDiffRow
	Daily        []CcusageDayRow
	TotalsOurs   TokenTotals
	TotalsTheirs TokenTotals
}

func Args(since, until string) []string {
	return []string{"--yes", "ccusage", "daily", "--json", "--breakdown", "--since", strings.ReplaceAll(since, "-", ""), "--until", strings.ReplaceAll(until, "-", "")}
}

func decodeValue(raw []byte) (any, error) {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return nil, err
	}
	var value any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}
func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func firstString(v map[string]any, keys ...string) (string, bool) {
	for _, key := range keys {
		if text, ok := v[key].(string); ok {
			return text, true
		}
	}
	return "", false
}
func sourceNumber(value any) (json.Number, bool) {
	n, ok := value.(json.Number)
	if !ok {
		return "", false
	}
	n, err := serdejson.NormalizeNumber(string(n))
	return n, err == nil
}
func number(v map[string]any, keys ...string) uint64 {
	for _, key := range keys {
		value, exists := v[key]
		if !exists {
			continue
		}
		n, ok := sourceNumber(value)
		if !ok {
			return 0
		}
		if unsigned, err := strconv.ParseUint(string(n), 10, 64); err == nil {
			return unsigned
		}
		f, err := strconv.ParseFloat(string(n), 64)
		if err != nil || f <= 0 || math.IsNaN(f) {
			return 0
		}
		if f >= float64(math.MaxUint64) {
			return math.MaxUint64
		}
		return uint64(f)
	}
	return 0
}
func cost(v map[string]any) float64 {
	for _, key := range []string{"cost", "totalCost", "costUSD"} {
		if n, ok := sourceNumber(v[key]); ok {
			f, err := strconv.ParseFloat(string(n), 64)
			if err == nil {
				return f
			}
		}
	}
	return 0
}
func totalsOf(v any) TokenTotals {
	m := object(v)
	t := TokenTotals{InputTokens: number(m, "inputTokens", "input_tokens"), OutputTokens: number(m, "outputTokens", "output_tokens"), CacheReadTokens: number(m, "cacheReadTokens", "cache_read_tokens"), CacheWriteTokens: number(m, "cacheCreationTokens", "cache_creation_tokens"), CostUSD: cost(m)}
	t.TotalTokens = t.InputTokens + t.OutputTokens + t.CacheReadTokens + t.CacheWriteTokens
	return t
}
func ParseDaily(raw []byte) ([]TheirCell, error) {
	v, err := decodeValue(raw)
	if err != nil {
		return nil, err
	}
	out := []TheirCell{}
	days, _ := object(v)["daily"].([]any)
	for _, value := range days {
		d := object(value)
		day, ok := firstString(d, "period", "date", "day")
		if !ok {
			continue
		}
		if len(day) >= 10 && utf8.ValidString(day[:10]) {
			day = day[:10]
		}
		breakdown, present := d["modelBreakdowns"]
		if !present {
			breakdown = d["models"]
		}
		models, _ := breakdown.([]any)
		if len(models) == 0 {
			out = append(out, TheirCell{day, "(unknown)", totalsOf(value)})
			continue
		}
		for _, modelValue := range models {
			model, ok := firstString(object(modelValue), "modelName", "model", "name")
			if !ok {
				model = "(unknown)"
			}
			out = append(out, TheirCell{day, model, totalsOf(modelValue)})
		}
	}
	return out, nil
}
func inferProvider(model string) string {
	// Rust full lowercase expands dotted I; Go's simple lowercase would turn
	// HAİKU into an ASCII match that the source does not make.
	m := strings.ToLower(strings.ReplaceAll(model, "İ", "i\u0307"))
	for _, word := range []string{"claude", "opus", "sonnet", "haiku", "fable", "mythos"} {
		if strings.Contains(m, word) {
			return "claude"
		}
	}
	return "untracked"
}
func Compare(ours []DailyModelUsage, theirs []TheirCell) Diff {
	type pair struct{ ours, theirs TokenTotals }
	providers := map[string]string{}
	models, days := map[string]pair{}, map[string]pair{}
	out := Diff{Rows: []CcusageDiffRow{}, Daily: []CcusageDayRow{}}
	for _, row := range ours {
		t := TokenTotals{row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens, row.TotalTokens, row.CostUSD}
		if _, exists := providers[row.Model]; !exists {
			providers[row.Model] = row.Provider
		}
		m := models[row.Model]
		m.ours.Add(t)
		models[row.Model] = m
		d := days[row.Day]
		d.ours.Add(t)
		days[row.Day] = d
		out.TotalsOurs.Add(t)
	}
	for _, cell := range theirs {
		m := models[cell.Model]
		m.theirs.Add(cell.Totals)
		models[cell.Model] = m
		d := days[cell.Day]
		d.theirs.Add(cell.Totals)
		days[cell.Day] = d
		out.TotalsTheirs.Add(cell.Totals)
	}
	for model, totals := range models {
		provider, exists := providers[model]
		if !exists {
			provider = inferProvider(model)
		}
		out.Rows = append(out.Rows, CcusageDiffRow{provider, model, totals.ours, totals.theirs})
	}
	sort.Slice(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		ka, kb := max(a.Ours.TotalTokens, a.Theirs.TotalTokens), max(b.Ours.TotalTokens, b.Theirs.TotalTokens)
		if ka == kb {
			return a.Model < b.Model
		}
		return ka > kb
	})
	for day, totals := range days {
		out.Daily = append(out.Daily, CcusageDayRow{day, totals.ours, totals.theirs})
	}
	sort.Slice(out.Daily, func(i, j int) bool { return out.Daily[i].Day < out.Daily[j].Day })
	return out
}
