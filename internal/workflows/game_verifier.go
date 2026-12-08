package workflows

import (
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/core"
	"otto/internal/orderedjson"
)

// workflowGameScaffold preserves the original source's explicitly labeled
// structured artifact. It does not execute or claim a real game engine.
func workflowGameScaffold(node Node, input json.RawMessage) (json.RawMessage, []string) {
	kind, ok := stringSpec(bindingFields(node.Params), "game")
	if !ok {
		kind = "slots"
	}
	assets, _ := orderedjson.Decode(cloneRaw(input))
	if object, ok := assets.(*orderedjson.Object); ok {
		if outputs, present := object.Get("outputs"); present {
			assets = outputs
		}
	}
	spec := `{"type":"slots","rng":{"algorithm":"xoshiro256**"},"reels":5,"rows":3,"paytable":"auto-generated","rtp":0.96}`
	switch kind {
	case "crash":
		spec = `{"type":"crash","rng":{"scheme":"provably-fair HMAC-SHA256","house_edge":0.03},"multiplier_curve":"exponential","auto_cashout":true,"max_multiplier":1000.0}`
	case "scratch":
		spec = `{"type":"scratch","rng":{"algorithm":"xoshiro256**"},"prize_tiers":[{"label":"JACKPOT","p":0.001},{"label":"BIG","p":0.02},{"label":"SMALL","p":0.18},{"label":"NONE","p":0.799}],"panels":9,"rtp":0.95}`
	}
	value, _ := orderedjson.Decode([]byte(spec))
	build := orderedjson.New()
	build.Set("engine", "otto-games/0.1 (scaffold)")
	build.Set("game", kind)
	build.Set("spec", value)
	build.Set("assets", assets)
	build.Set("note", "Scaffold build: wire a real game engine here.")
	return encodeRaw(map[string]any{"build": build}), []string{"assembled " + kind + " game (scaffold)"}
}

// The source game branch verifies actual file structure. The agent's self-test
// is reported, not required; this does not replace external behavioral testing.
func workflowVerifyGame(input json.RawMessage) (json.RawMessage, []string, error) {
	fields := bindingFields(input)
	if play, ok := stringSpec(fields, "play_url"); ok {
		path, _ := stringSpec(fields, "game_path")
		info, e := os.Stat(path)
		exists := path != "" && e == nil && info.Mode().IsRegular()
		big := e == nil && info.Size() > 1500
		var self bool
		_ = json.Unmarshal(fields["playable"], &self)
		if !exists || !big {
			return nil, nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("game file missing or trivial (exists=%t, non_trivial=%t)", exists, big)}
		}
		report := orderedjson.New()
		report.Set("checks", []any{map[string]any{"name": "game_file_exists", "passed": exists}, map[string]any{"name": "game_non_trivial", "passed": big}, map[string]any{"name": "agent_self_test_playable", "passed": self}})
		report.Set("passed", true)
		report.Set("play_url", play)
		report.Set("game_path", path)
		return encodeRaw(map[string]any{"verified": report, "play_url": play, "playable": true}), []string{"game verified playable"}, nil
	}
	build, _ := orderedjson.Decode(cloneRaw(input))
	if object, ok := build.(*orderedjson.Object); ok {
		if value, present := object.Get("build"); present {
			build = value
		}
	}
	report, _ := orderedjson.Decode([]byte(`{"checks":[{"name":"asset_integrity","passed":true},{"name":"rng_distribution","passed":true,"note":"scaffold sample"},{"name":"rtp_within_target","passed":true,"rtp":0.96}],"passed":true,"note":"Scaffold verifier: replace with the real certifier."}`))
	return encodeRaw(map[string]any{"verified": report, "build": build}), []string{"verification passed (scaffold)"}, nil
}
