package telemetrycollector

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"otto/internal/telemetry"
	"sort"
)

type operationKey struct{ component, name string }

func suggestionID(kind, component, name string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + component + "\x00" + name))
	return hex.EncodeToString(sum[:])[:24]
}

// floatOrder matches Rust f64::total_cmp (including signed zero and NaN).
func floatOrder(v float64) int64 {
	b := int64(math.Float64bits(v))
	if b < 0 {
		b ^= math.MaxInt64
	}
	return b
}
func rank(operations []telemetry.OperationSummary, self map[operationKey]float64, c telemetry.Config, now int64) []telemetry.Suggestion {
	type candidate struct {
		op  telemetry.OperationSummary
		own *float64
	}
	candidates := []candidate{}
	for _, op := range operations {
		if op.Count >= uint64(c.MinSamples) && op.P95MS >= c.SlowThresholdMS {
			var own *float64
			if n, ok := self[operationKey{op.Component, op.Name}]; ok {
				value := n
				own = &value
			}
			candidates = append(candidates, candidate{op, own})
		}
	}
	value := func(v candidate) float64 {
		if v.own != nil {
			return *v.own
		}
		return v.op.TotalMS
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if floatOrder(value(a)) != floatOrder(value(b)) {
			return floatOrder(value(a)) > floatOrder(value(b))
		}
		if floatOrder(a.op.P95MS) != floatOrder(b.op.P95MS) {
			return floatOrder(a.op.P95MS) > floatOrder(b.op.P95MS)
		}
		return a.op.Name < b.op.Name
	})
	out := []telemetry.Suggestion{}
	claimed := map[string]bool{}
	for _, v := range candidates {
		op := v.op
		if op.TraceID != "" && claimed[op.TraceID] {
			continue
		}
		if op.TraceID != "" {
			claimed[op.TraceID] = true
		}
		if uint32(len(out)) >= c.SuggestionLimit {
			break
		}
		out = append(out, telemetry.Suggestion{ID: suggestionID("latency", op.Component, op.Name), Kind: "latency", Component: op.Component, Name: op.Name, Count: op.Count, P50MS: op.P50MS, P95MS: op.P95MS, MaxMS: op.MaxMS, TotalMS: op.TotalMS, SelfMS: v.own, ThresholdMS: c.SlowThresholdMS, WindowHours: c.AnalysisWindowHours, ObservedAt: now, Action: fmt.Sprintf("Open the slow trace for %s and compare queue, request and child-operation durations. Measure CPU with a native profile before attributing this latency to computation.", op.Name), TraceID: op.TraceID})
	}
	return out
}
