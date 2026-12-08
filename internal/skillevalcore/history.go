package skillevalcore

import (
	"encoding/json"
	"math"
	"os"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/skillmodel"
	"otto/internal/transcript"
	"strings"
)

type HistoryEntry struct {
	Index uint32
	Body  string
	Score float64
}
type DimensionFinding struct {
	Validation string
	Finding    skillmodel.EvalFinding
}

func BestIter(history []HistoryEntry) uint32 {
	if len(history) == 0 {
		return 1
	}
	best := history[0]
	for _, v := range history[1:] {
		equal := math.IsNaN(v.Score) || math.IsNaN(best.Score) || v.Score == best.Score
		if v.Score > best.Score && !equal || equal && v.Index >= best.Index {
			best = v
		}
	}
	return best.Index
}

// InstallSkill intentionally preserves source best-effort writes and raw
// PathBuf join behavior. The caller resolves/sanitizes the skill name earlier.
func InstallSkill(worktree, skillName, body string) {
	dir := transcript.JoinPath(worktree, ".claude", "skills", skillName)
	if os.MkdirAll(dir, 0777) == nil {
		_ = os.WriteFile(transcript.JoinPath(dir, "SKILL.md"), []byte(body), 0666)
	}
}
func ImplementationSummary(outcome AgentOutcome) (string, error) {
	if outcome.Errored {
		return "", core.Error{Kind: core.Upstream, Detail: "implementation agent failed before producing a complete result; validation was not started"}
	}
	return SummarizeImpl(outcome.Text), nil
}
func SummarizeImpl(text string) string {
	t := strings.TrimSpace(text)
	if t == "" {
		return "implementation completed"
	}
	if _, e := serdejson.ParseValue([]byte(t)); e == nil && strings.HasPrefix(t, "{") {
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte(t), &m) == nil {
			raw := m["summary"]
			if len(raw) > 0 && raw[0] == '"' {
				var s string
				if json.Unmarshal(raw, &s) == nil {
					return take(s, 400)
				}
			}
		}
	}
	return take(t, 400)
}
