package metrics

import (
	"encoding/json"
	"math"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
	"sort"
)

func BuildQueries(ns Namespace, defs []MetricDef, dimValue string, period uint32) any {
	out := make([]any, 0, len(defs))
	for _, d := range defs {
		out = append(out, map[string]any{"Id": d.ID, "Label": d.Label, "ReturnData": true, "MetricStat": map[string]any{"Metric": map[string]any{"Namespace": ns.String(), "MetricName": d.Metric, "Dimensions": []any{map[string]any{"Name": ns.Dimension(), "Value": dimValue}}}, "Period": period, "Stat": d.Stat}})
	}
	return out
}
func field(v any, key string) any { m, _ := v.(map[string]any); return m[key] }
func array(v any) []any           { a, _ := v.([]any); return a }
func number(v any) (float64, bool) {
	var out float64
	switch v := v.(type) {
	case json.Number:
		n, e := serdejson.NormalizeNumber(string(v))
		if e != nil {
			return 0, false
		}
		f, e := n.Float64()
		if e != nil {
			return 0, false
		}
		out = f
	case float64:
		out = v
	case float32:
		out = float64(v)
	case int:
		out = float64(v)
	case int64:
		out = float64(v)
	case uint64:
		out = float64(v)
	default:
		return 0, false
	}
	return out, !math.IsNaN(out) && !math.IsInf(out, 0)
}
func ParseResults(v any, defs []MetricDef, start, end chronotime.Time, period uint32) []Series {
	byID := map[string]map[chronotime.Time]float64{}
	for _, r := range array(field(v, "MetricDataResults")) {
		id, ok := field(r, "Id").(string)
		if !ok {
			continue
		}
		entry := byID[id]
		if entry == nil {
			entry = map[chronotime.Time]float64{}
			byID[id] = entry
		}
		times, values := array(field(r, "Timestamps")), array(field(r, "Values"))
		for i := 0; i < min(len(times), len(values)); i++ {
			raw, ok := times[i].(string)
			if !ok {
				continue
			}
			t, e := chronotime.ParseRFC3339(raw)
			if e != nil {
				continue
			}
			val, ok := number(values[i])
			if !ok {
				continue
			}
			if _, present := entry[t]; !present {
				entry[t] = val
			}
		}
	}
	aligned := Align(start, period)
	step, _ := chronotime.DeltaSeconds(int64(period))
	grid := []chronotime.Time{}
	for t := aligned; !t.After(end); {
		grid = append(grid, t)
		next, e := t.CheckedAdd(step)
		if e != nil {
			panic(e)
		}
		t = next
	}
	result := make([]Series, 0, len(defs))
	for _, d := range defs {
		slots := make(map[chronotime.Time]*float64, len(grid))
		for _, t := range grid {
			slots[t] = nil
		}
		for t, v := range byID[d.ID] {
			n := v
			slots[t] = &n
		}
		times := make([]chronotime.Time, 0, len(slots))
		for t := range slots {
			times = append(times, t)
		}
		sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
		out := Series{ID: d.ID, Metric: d.Metric, Stat: d.Stat, Unit: d.Unit, Label: d.Label, Points: make([]Point, 0, len(times))}
		sum := math.Copysign(0, -1)
		minValue, maxValue := math.Inf(1), math.Inf(-1)
		count := 0
		for _, t := range times {
			value := slots[t]
			out.Points = append(out.Points, Point{T: t, V: value})
			if value != nil {
				current := *value
				out.Current = &current
				sum += *value
				minValue = math.Min(minValue, *value)
				maxValue = math.Max(maxValue, *value)
				count++
			}
		}
		if count > 0 {
			avg := sum / float64(count)
			out.Min = &minValue
			out.Max = &maxValue
			out.Sum = &sum
			out.Avg = &avg
		}
		result = append(result, out)
	}
	return result
}
