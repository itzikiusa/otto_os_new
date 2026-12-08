package sessionmodel

import "encoding/json"

// These are the source BACKGROUND_SESSION_SOURCES in their original order.
var backgroundSources = [...]string{
	"channel", "review", "review_summarizer", "skilleval", "skillreview",
	"product-analysis", "product_refine", "swarm", "canvas_assist", "canvas_assist_preview",
	"mockup_assist", "db_assist", "workflow", "vault-docs", "vault-docs-review",
	"pr-draft", "commit-draft", "insights", "run_with_otto", "goal_loop", "discovery_chat",
	"scheduled_task", "finding", "assistant", "design_assist", "browser_summarize",
}

func BackgroundSources() []string { return append([]string(nil), backgroundSources[:]...) }

func (s Session) IsForegroundAgent() bool {
	if s.Kind != Agent {
		return false
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(s.Meta, &object); err != nil {
		return true
	}
	var source string
	if err := json.Unmarshal(object["source"], &source); err != nil {
		return true
	}
	for _, background := range backgroundSources {
		if source == background {
			return false
		}
	}
	return true
}
