package brokers

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"otto/internal/rustfloat"
	"otto/internal/serdejson"
	"testing"
)

func metricRows(t *testing.T, path string) []json.RawMessage {
	t.Helper()
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	var rows []json.RawMessage
	for scanner.Scan() {
		rows = append(rows, append(json.RawMessage{}, scanner.Bytes()...))
	}
	if e = scanner.Err(); e != nil {
		t.Fatal(e)
	}
	return rows
}
func TestActualSourceMetricsFloatMatrix(t *testing.T) {
	reqs := metricRows(t, "../serdejson/testdata/brokers-metrics-float-requests.jsonl")
	results := metricRows(t, "../serdejson/testdata/brokers-metrics-float-source.jsonl")
	if len(reqs) != 45 || len(results) != 45 {
		t.Fatal(len(reqs), len(results))
	}
	for i, raw := range reqs {
		var req struct{ ID, Token string }
		var result struct {
			ID           string          `json:"id"`
			Retained     bool            `json:"retained"`
			Value        json.RawMessage `json:"value"`
			MaxZero      json.RawMessage `json:"max_zero"`
			Clamp        json.RawMessage `json:"clamp"`
			MaxZeroDebug string          `json:"max_zero_debug"`
			ClampDebug   string          `json:"clamp_debug"`
		}
		if e := json.Unmarshal(raw, &req); e != nil {
			t.Fatal(e)
		}
		if e := json.Unmarshal(results[i], &result); e != nil {
			t.Fatal(e)
		}

		if req.ID != result.ID {
			t.Fatal(req.ID, result.ID)
		}
		value, ok := rustfloat.Parse(req.Token)
		if req.Token == "NaN" || req.Token == "+Inf" || req.Token == "-Inf" {
			ok = false
		}
		if ok != result.Retained {
			t.Fatal(req.ID, req.Token, ok, result.Retained)
		}
		if !ok {
			continue
		}
		if string(serdejson.MarshalFloat64(value)) != string(result.Value) {
			t.Fatal(req.ID, value, string(result.Value))
		}
		clamped := clampCPUPercent(value)
		if string(serdejson.MarshalFloat64(clamped)) != string(result.Clamp) {
			t.Fatal(req.ID, clamped, string(result.Clamp))
		}
		if result.ClampDebug == "-0.0" && !math.Signbit(clamped) || result.ClampDebug == "0.0" && math.Signbit(clamped) {
			t.Fatal(req.ID, "clamp zero sign")
		}
		gotMax := rustfloat.Max(value, 0)
		if string(serdejson.MarshalFloat64(gotMax)) != string(result.MaxZero) {
			t.Fatal(req.ID, gotMax, string(result.MaxZero))
		}
		if result.MaxZeroDebug == "-0.0" && !math.Signbit(gotMax) || result.MaxZeroDebug == "0.0" && math.Signbit(gotMax) {
			t.Fatal(req.ID, "max zero sign")
		}
	}
}
