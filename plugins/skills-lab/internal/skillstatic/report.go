package skillstatic

import (
	"encoding/json"

	"github.com/itzikiusa/otto-plugin-skills-lab/internal/orderedjson"
	"github.com/itzikiusa/otto-plugin-skills-lab/internal/serdejson"
)

// SkillFinding describes one issue and its corrective action.
type SkillFinding struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Title    string `json:"title"`
	Evidence string `json:"evidence"`
	Why      string `json:"why"`
	Fix      string `json:"fix"`
}

// SkillScoreRow carries one scorecard area and its score out of five.
type SkillScoreRow struct {
	Area  string `json:"area"`
	Score uint8  `json:"score"`
	Notes string `json:"notes"`
}

// SkillStaticReport is the report returned by the deterministic review.
type SkillStaticReport struct {
	Verdict      string          `json:"verdict"`
	AverageScore float32         `json:"average_score"`
	Scorecard    []SkillScoreRow `json:"scorecard"`
	Findings     []SkillFinding  `json:"findings"`
}

// MarshalJSON retains the source f32 number spelling and empty vectors.
func (r SkillStaticReport) MarshalJSON() ([]byte, error) {
	if r.Scorecard == nil {
		r.Scorecard = []SkillScoreRow{}
	}
	if r.Findings == nil {
		r.Findings = []SkillFinding{}
	}
	return orderedjson.Marshal(struct {
		Verdict      string          `json:"verdict"`
		AverageScore json.RawMessage `json:"average_score"`
		Scorecard    []SkillScoreRow `json:"scorecard"`
		Findings     []SkillFinding  `json:"findings"`
	}{r.Verdict, serdejson.MarshalFloat32(r.AverageScore), r.Scorecard, r.Findings})
}
