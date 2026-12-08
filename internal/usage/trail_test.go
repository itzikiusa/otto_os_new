package usage

import (
	"encoding/json"
	"otto/internal/activitymodel"
	"otto/internal/usage/pricing"
	"testing"
)

func TestSourceTrailMappingAndSignedCostRules(t *testing.T) {
	raw := json.RawMessage(`{"model":"claude-opus-4-1","cost_usd":0,"usage":{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":3,"cache_read_tokens":7,"cache_creation_input_tokens":9,"cache_write_tokens":4}}`)
	for _, kind := range []activitymodel.TrailKind{activitymodel.TrailKindPrompt, activitymodel.TrailKindCommand, activitymodel.TrailKindSkill, activitymodel.TrailKindTool, activitymodel.TrailKindFile, activitymodel.TrailKindWeb, activitymodel.TrailKindSession, activitymodel.TrailKindOther} {
		row := TrailToUsage("workspace", "session", "provider", activitymodel.TrailEvent{Kind: kind, Detail: &raw})
		if row == nil || row.Kind != string(kind) || row.InputTokens != 100 || row.OutputTokens != 20 || row.CacheReadTokens != 7 || row.CacheWriteTokens != 9 || row.CostUSD != pricing.EstimateCost("claude-opus-4-1", 100, 20, 7, 9) || row.Provider != "provider" || row.WorkspaceID != "workspace" || row.SessionID != "session" || row.TS != nil || row.DurationMS != 0 || row.Origin != "" {
			t.Fatal(kind, row)
		}
	}
	for _, kind := range []activitymodel.TrailKind{activitymodel.TrailKindTask, activitymodel.TrailKindNote} {
		if row := TrailToUsage("w", "s", "p", activitymodel.TrailEvent{Kind: kind}); row != nil {
			t.Fatal(row)
		}
	}
	negative := json.RawMessage(`{"cost_usd":-1,"usage":{"input_tokens":10,"output_tokens":"11","cache_read_tokens":1.0}}`)
	row := TrailToUsage("w", "s", "p", activitymodel.TrailEvent{Kind: activitymodel.TrailKindTool, Detail: &negative})
	if row.CostUSD != -1 || row.InputTokens != 10 || row.OutputTokens != 0 || row.CacheReadTokens != 0 {
		t.Fatal(row)
	}
}
func TestSourceWorkRefFromMaterializedMetadataWholeFallback(t *testing.T) {
	work := WorkFromMeta(json.RawMessage(`{"work":{"repo_id":"repo","pr_number":-7,"origin":"review","repo_id":"latest"}}`))
	row := TrailToUsageWithWork("w", "s", "p", activitymodel.TrailEvent{Kind: activitymodel.TrailKindTool}, &work)
	if row.RepoID != "latest" || row.PRNumber != "-7" || row.Origin != "review" {
		t.Fatal(row)
	}
	bad := WorkFromMeta(json.RawMessage(`{"work":{"repo_id":7,"origin":"review"}}`))
	row = TrailToUsageWithWork("w", "s", "p", activitymodel.TrailEvent{Kind: activitymodel.TrailKindTool}, &bad)
	if row.RepoID != "" || row.Origin != "" {
		t.Fatal("bad WorkRef partially accepted", row)
	}
	tuple := WorkFromMeta(json.RawMessage(`{"work":["repo","branch",23]}`))
	row = TrailToUsageWithWork("w", "s", "p", activitymodel.TrailEvent{Kind: activitymodel.TrailKindTool}, &tuple)
	if row.RepoID != "repo" || row.Branch != "branch" || row.PRNumber != "23" {
		t.Fatal(row)
	}
}
