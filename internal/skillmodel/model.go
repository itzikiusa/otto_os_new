package skillmodel

import "otto/internal/chronotime"

type SkillEvalStatus string

const (
	EvalRunning   SkillEvalStatus = "running"
	EvalDone      SkillEvalStatus = "done"
	EvalError     SkillEvalStatus = "error"
	EvalCancelled SkillEvalStatus = "cancelled"
)

func ParseSkillEvalStatus(s string) (SkillEvalStatus, bool) {
	v := SkillEvalStatus(s)
	switch v {
	case EvalRunning, EvalDone, EvalError, EvalCancelled:
		return v, true
	}
	return "", false
}

type SkillFinding struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Title    string `json:"title"`
	Evidence string `json:"evidence"`
	Why      string `json:"why"`
	Fix      string `json:"fix"`
}

func (v *SkillFinding) UnmarshalJSON(raw []byte) error {
	type plain SkillFinding
	var p plain
	if err := decodeDTO(raw, &p, "SkillFinding"); err != nil {
		return err
	}
	*v = SkillFinding(p)
	return nil
}

type SkillScoreRow struct {
	Area  string `json:"area"`
	Score uint8  `json:"score"`
	Notes string `json:"notes"`
}

func (v *SkillScoreRow) UnmarshalJSON(raw []byte) error {
	type plain SkillScoreRow
	var p plain
	if err := decodeDTO(raw, &p, "SkillScoreRow"); err != nil {
		return err
	}
	*v = SkillScoreRow(p)
	return nil
}

type SkillStaticReport struct {
	Verdict      string          `json:"verdict"`
	AverageScore float32         `json:"average_score"`
	Scorecard    []SkillScoreRow `json:"scorecard"`
	Findings     []SkillFinding  `json:"findings"`
}

func (v *SkillStaticReport) UnmarshalJSON(raw []byte) error {
	type plain SkillStaticReport
	var p plain
	if err := decodeDTO(raw, &p, "SkillStaticReport"); err != nil {
		return err
	}
	*v = SkillStaticReport(p)
	return nil
}

type SkillReviewAgent struct {
	Name      string         `json:"name"`
	Provider  string         `json:"provider"`
	Model     string         `json:"model"`
	Status    string         `json:"status"`
	Note      string         `json:"note"`
	SessionID *string        `json:"session_id"`
	Findings  []SkillFinding `json:"findings"`
}

func (v *SkillReviewAgent) UnmarshalJSON(raw []byte) error {
	type plain SkillReviewAgent
	var p plain
	if err := decodeDTO(raw, &p, "SkillReviewAgent"); err != nil {
		return err
	}
	*v = SkillReviewAgent(p)
	return nil
}

type SkillReviewSummary struct {
	Verdict      string          `json:"verdict"`
	AverageScore float32         `json:"average_score"`
	Scorecard    []SkillScoreRow `json:"scorecard"`
	Findings     []SkillFinding  `json:"findings"`
	PatchPlan    []string        `json:"patch_plan"`
}

func (v *SkillReviewSummary) UnmarshalJSON(raw []byte) error {
	type plain SkillReviewSummary
	var p plain
	if err := decodeDTO(raw, &p, "SkillReviewSummary"); err != nil {
		return err
	}
	*v = SkillReviewSummary(p)
	return nil
}

type SkillReview struct {
	ID           string              `json:"id"`
	WorkspaceID  string              `json:"workspace_id"`
	SkillName    string              `json:"skill_name"`
	SkillSource  string              `json:"skill_source"`
	Status       string              `json:"status"`
	AgentMode    string              `json:"agent_mode"`
	Instructions string              `json:"instructions"`
	Agents       []SkillReviewAgent  `json:"agents"`
	FixAgent     *SkillReviewAgent   `json:"fix_agent"`
	StaticReport *SkillStaticReport  `json:"static_report"`
	Summary      *SkillReviewSummary `json:"summary"`
	Error        *string             `json:"error"`
	CreatedAt    chronotime.Time     `json:"created_at"`
	UpdatedAt    chronotime.Time     `json:"updated_at"`
}

func (v *SkillReview) UnmarshalJSON(raw []byte) error {
	type plain SkillReview
	var p plain
	if err := decodeDTO(raw, &p, "SkillReview"); err != nil {
		return err
	}
	*v = SkillReview(p)
	return nil
}

type EvalFinding struct {
	Severity   string  `json:"severity"`
	Issue      string  `json:"issue"`
	Suggestion string  `json:"suggestion"`
	Location   *string `json:"location"`
}

func (v *EvalFinding) UnmarshalJSON(raw []byte) error {
	type plain EvalFinding
	var p plain
	if err := decodeDTO(raw, &p, "EvalFinding"); err != nil {
		return err
	}
	*v = EvalFinding(p)
	return nil
}

type EvalValidationState struct {
	Validation string        `json:"validation"`
	Name       string        `json:"name"`
	Provider   string        `json:"provider"`
	Model      string        `json:"model"`
	Status     string        `json:"status"`
	Note       string        `json:"note"`
	Passed     bool          `json:"passed"`
	Score      float64       `json:"score"`
	SessionID  *string       `json:"session_id"`
	Findings   []EvalFinding `json:"findings"`
}

func (v *EvalValidationState) UnmarshalJSON(raw []byte) error {
	type plain EvalValidationState
	var p plain
	if err := decodeDTO(raw, &p, "EvalValidationState"); err != nil {
		return err
	}
	*v = EvalValidationState(p)
	return nil
}

type EvalIteration struct {
	ID                 string                `json:"id"`
	EvalID             string                `json:"eval_id"`
	Iter               uint32                `json:"iter"`
	BaseIter           *uint32               `json:"base_iter"`
	SkillName          string                `json:"skill_name"`
	SkillBefore        string                `json:"skill_before"`
	SkillAfter         *string               `json:"skill_after"`
	ImplProvider       string                `json:"impl_provider"`
	ImplSessionID      *string               `json:"impl_session_id"`
	ImplSummary        string                `json:"impl_summary"`
	WorktreePath       *string               `json:"worktree_path"`
	Status             string                `json:"status"`
	Note               string                `json:"note"`
	Score              float64               `json:"score"`
	Agents             []EvalValidationState `json:"agents"`
	ImprovementSummary string                `json:"improvement_summary"`
	SkillDiff          string                `json:"skill_diff"`
	Scoring            *EvalScore            `json:"scoring"`
	ProofPackID        *string               `json:"proof_pack_id"`
	HumanRating        *uint8                `json:"human_rating"`
	HumanNote          string                `json:"human_note"`
	HumanRater         string                `json:"human_rater"`
	CreatedAt          chronotime.Time       `json:"created_at"`
}

func (v *EvalIteration) UnmarshalJSON(raw []byte) error {
	type plain EvalIteration
	var p plain
	if err := decodeDTO(raw, &p, "EvalIteration"); err != nil {
		return err
	}
	*v = EvalIteration(p)
	return nil
}

type SkillEval struct {
	ID               string          `json:"id"`
	WorkspaceID      string          `json:"workspace_id"`
	SourceSkill      string          `json:"source_skill"`
	Task             string          `json:"task"`
	ImplCLI          string          `json:"impl_cli"`
	TargetIterations uint32          `json:"target_iterations"`
	Status           SkillEvalStatus `json:"status"`
	Error            *string         `json:"error"`
	Summary          string          `json:"summary"`
	BestIteration    *uint32         `json:"best_iteration"`
	BestScore        *float64        `json:"best_score"`
	Iterations       []EvalIteration `json:"iterations"`
	Config           any             `json:"config"`
	Mode             string          `json:"mode"`
	GoldenTaskID     *string         `json:"golden_task_id"`
	MatrixID         *string         `json:"matrix_id"`
	DimProvider      *string         `json:"dim_provider"`
	DimSkill         *string         `json:"dim_skill"`
	DimPrompt        *string         `json:"dim_prompt"`
	CompositeScore   *float64        `json:"composite_score"`
	Promoted         bool            `json:"promoted"`
	PromotedAt       *string         `json:"promoted_at"`
	PromotedBy       *string         `json:"promoted_by"`
	CreatedAt        chronotime.Time `json:"created_at"`
}

func (v *SkillEval) UnmarshalJSON(raw []byte) error {
	type plain SkillEval
	var p plain
	if err := decodeDTO(raw, &p, "SkillEval"); err != nil {
		return err
	}
	*v = SkillEval(p)
	return nil
}

type SignalScore struct {
	Ran    bool    `json:"ran"`
	Score  float64 `json:"score"`
	Detail string  `json:"detail"`
}

func (v *SignalScore) UnmarshalJSON(raw []byte) error {
	type plain SignalScore
	var p plain
	if err := decodeDTO(raw, &p, "SignalScore"); err != nil {
		return err
	}
	*v = SignalScore(p)
	return nil
}

type DiffScore struct {
	Ran          bool    `json:"ran"`
	FilesChanged uint32  `json:"files_changed"`
	Additions    uint32  `json:"additions"`
	Deletions    uint32  `json:"deletions"`
	Risky        uint32  `json:"risky"`
	Score        float64 `json:"score"`
	Detail       string  `json:"detail"`
}

func (v *DiffScore) UnmarshalJSON(raw []byte) error {
	type plain DiffScore
	var p plain
	if err := decodeDTO(raw, &p, "DiffScore"); err != nil {
		return err
	}
	*v = DiffScore(p)
	return nil
}

type HumanScore struct {
	Rating *uint8  `json:"rating"`
	Note   string  `json:"note"`
	Rater  string  `json:"rater"`
	Score  float64 `json:"score"`
}

func (v *HumanScore) UnmarshalJSON(raw []byte) error {
	type plain HumanScore
	var p plain
	if err := decodeDTO(raw, &p, "HumanScore"); err != nil {
		return err
	}
	*v = HumanScore(p)
	return nil
}

type ScoreWeights struct {
	Tests  float64 `json:"tests"`
	Lint   float64 `json:"lint"`
	Diff   float64 `json:"diff"`
	Review float64 `json:"review"`
	Human  float64 `json:"human"`
}

func (v *ScoreWeights) UnmarshalJSON(raw []byte) error {
	type plain ScoreWeights
	var p plain
	if err := decodeDTO(raw, &p, "ScoreWeights"); err != nil {
		return err
	}
	*v = ScoreWeights(p)
	return nil
}

type EvalScore struct {
	Tests       SignalScore  `json:"tests"`
	Lint        SignalScore  `json:"lint"`
	Diff        DiffScore    `json:"diff"`
	Review      SignalScore  `json:"review"`
	Human       HumanScore   `json:"human"`
	Weights     ScoreWeights `json:"weights"`
	Composite   float64      `json:"composite"`
	ProofStatus string       `json:"proof_status"`
	DoneScore   uint8        `json:"done_score"`
}

func (v *EvalScore) UnmarshalJSON(raw []byte) error {
	type plain EvalScore
	var p plain
	if err := decodeDTO(raw, &p, "EvalScore"); err != nil {
		return err
	}
	*v = EvalScore(p)
	return nil
}

type GoldenTask struct {
	ID           string   `json:"id"`
	WorkspaceID  string   `json:"workspace_id"`
	RepoKey      string   `json:"repo_key"`
	Name         string   `json:"name"`
	Prompt       string   `json:"prompt"`
	Skill        string   `json:"skill"`
	TestCmd      string   `json:"test_cmd"`
	LintCmd      string   `json:"lint_cmd"`
	BuildCmd     string   `json:"build_cmd"`
	Rubric       string   `json:"rubric"`
	Tags         []string `json:"tags"`
	Origin       string   `json:"origin"`
	SourceEvalID *string  `json:"source_eval_id"`
	SourceIterID *string  `json:"source_iter_id"`
	Enabled      bool     `json:"enabled"`
	CreatedBy    string   `json:"created_by"`
	CreatedAt    string   `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`
}

func (v *GoldenTask) UnmarshalJSON(raw []byte) error {
	type plain GoldenTask
	var p plain
	if err := decodeDTO(raw, &p, "GoldenTask"); err != nil {
		return err
	}
	*v = GoldenTask(p)
	return nil
}

type PromoteGate struct {
	Allowed      bool     `json:"allowed"`
	Score        float64  `json:"score"`
	Threshold    float64  `json:"threshold"`
	ProofStatus  string   `json:"proof_status"`
	RequireProof bool     `json:"require_proof"`
	ScoreOk      bool     `json:"score_ok"`
	ProofOk      bool     `json:"proof_ok"`
	Reasons      []string `json:"reasons"`
}

func (v *PromoteGate) UnmarshalJSON(raw []byte) error {
	type plain PromoteGate
	var p plain
	if err := decodeDTO(raw, &p, "PromoteGate"); err != nil {
		return err
	}
	*v = PromoteGate(p)
	return nil
}

type MatrixPrompt struct {
	Label        string  `json:"label"`
	Task         string  `json:"task"`
	GoldenTaskID *string `json:"golden_task_id"`
}

func (v *MatrixPrompt) UnmarshalJSON(raw []byte) error {
	type plain MatrixPrompt
	var p plain
	if err := decodeDTO(raw, &p, "MatrixPrompt"); err != nil {
		return err
	}
	*v = MatrixPrompt(p)
	return nil
}

type MatrixCell struct {
	EvalID         string   `json:"eval_id"`
	Provider       string   `json:"provider"`
	Skill          string   `json:"skill"`
	Prompt         string   `json:"prompt"`
	Status         string   `json:"status"`
	CompositeScore *float64 `json:"composite_score"`
	ProofStatus    string   `json:"proof_status"`
	BestIteration  *uint32  `json:"best_iteration"`
}

func (v *MatrixCell) UnmarshalJSON(raw []byte) error {
	type plain MatrixCell
	var p plain
	if err := decodeDTO(raw, &p, "MatrixCell"); err != nil {
		return err
	}
	*v = MatrixCell(p)
	return nil
}

type EvalMatrix struct {
	ID          string         `json:"id"`
	WorkspaceID string         `json:"workspace_id"`
	Name        string         `json:"name"`
	Status      string         `json:"status"`
	RepoKey     string         `json:"repo_key"`
	Mode        string         `json:"mode"`
	Providers   []string       `json:"providers"`
	Skills      []string       `json:"skills"`
	Prompts     []MatrixPrompt `json:"prompts"`
	Cells       []MatrixCell   `json:"cells"`
	CreatedAt   string         `json:"created_at"`
}

func (v *EvalMatrix) UnmarshalJSON(raw []byte) error {
	type plain EvalMatrix
	var p plain
	if err := decodeDTO(raw, &p, "EvalMatrix"); err != nil {
		return err
	}
	*v = EvalMatrix(p)
	return nil
}

type SkillEvalValidationCfg struct {
	Name      string   `json:"name"`
	Criteria  string   `json:"criteria"`
	Providers []string `json:"providers"`
	Model     string   `json:"model"`
}

func (v *SkillEvalValidationCfg) UnmarshalJSON(raw []byte) error {
	type plain SkillEvalValidationCfg
	var p plain
	if err := decodeDTO(raw, &p, "SkillEvalValidationCfg"); err != nil {
		return err
	}
	*v = SkillEvalValidationCfg(p)
	return nil
}

type SkillEvalImproverCfg struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

func (v *SkillEvalImproverCfg) UnmarshalJSON(raw []byte) error {
	type plain SkillEvalImproverCfg
	var p plain
	if err := decodeDTO(raw, &p, "SkillEvalImproverCfg"); err != nil {
		return err
	}
	*v = SkillEvalImproverCfg(p)
	return nil
}

type SkillEvalConfig struct {
	Validations      []SkillEvalValidationCfg `json:"validations"`
	Improver         SkillEvalImproverCfg     `json:"improver"`
	Iterations       uint32                   `json:"iterations"`
	ValidatorPasses  uint32                   `json:"validator_passes"`
	Weights          ScoreWeights             `json:"weights"`
	PromoteMinScore  float64                  `json:"promote_min_score"`
	RequireProofPass bool                     `json:"require_proof_pass"`
	DefaultTestCmd   string                   `json:"default_test_cmd"`
	DefaultLintCmd   string                   `json:"default_lint_cmd"`
}

func (v *SkillEvalConfig) UnmarshalJSON(raw []byte) error {
	type plain SkillEvalConfig
	var p plain
	if err := decodeDTO(raw, &p, "SkillEvalConfig"); err != nil {
		return err
	}
	*v = SkillEvalConfig(p)
	return nil
}

type EvalTarget struct {
	Kind   string  `json:"kind"`
	GitRef *string `json:"git_ref"`
	Path   *string `json:"path"`
}

func (v *EvalTarget) UnmarshalJSON(raw []byte) error {
	type plain EvalTarget
	var p plain
	if err := decodeDTO(raw, &p, "EvalTarget"); err != nil {
		return err
	}
	*v = EvalTarget(p)
	return nil
}

type SkillSourceReq struct {
	Kind      string  `json:"kind"`
	Reference string  `json:"reference"`
	Provider  *string `json:"provider"`
}

func (v *SkillSourceReq) UnmarshalJSON(raw []byte) error {
	type plain SkillSourceReq
	var p plain
	if err := decodeDTO(raw, &p, "SkillSourceReq"); err != nil {
		return err
	}
	*v = SkillSourceReq(p)
	return nil
}

type StartSkillEvalReq struct {
	Source          SkillSourceReq           `json:"source"`
	Task            string                   `json:"task"`
	ImplCLI         string                   `json:"impl_cli"`
	Validations     []SkillEvalValidationCfg `json:"validations"`
	Iterations      uint32                   `json:"iterations"`
	Improver        *SkillEvalImproverCfg    `json:"improver"`
	BaseRef         *string                  `json:"base_ref"`
	ValidatorPasses uint32                   `json:"validator_passes"`
	Mode            string                   `json:"mode"`
	GoldenTaskID    *string                  `json:"golden_task_id"`
	Target          *EvalTarget              `json:"target"`
	TestCmd         *string                  `json:"test_cmd"`
	LintCmd         *string                  `json:"lint_cmd"`
	Weights         *ScoreWeights            `json:"weights"`
}

func (v *StartSkillEvalReq) UnmarshalJSON(raw []byte) error {
	type plain StartSkillEvalReq
	var p plain
	if err := decodeDTO(raw, &p, "StartSkillEvalReq"); err != nil {
		return err
	}
	*v = StartSkillEvalReq(p)
	return nil
}

type PromoteSkillReq struct {
	IterationID string `json:"iteration_id"`
	Source      string `json:"source"`
	Name        string `json:"name"`
	Force       bool   `json:"force"`
}

func (v *PromoteSkillReq) UnmarshalJSON(raw []byte) error {
	type plain PromoteSkillReq
	var p plain
	if err := decodeDTO(raw, &p, "PromoteSkillReq"); err != nil {
		return err
	}
	*v = PromoteSkillReq(p)
	return nil
}

type ImplDiffResp struct {
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated"`
}

func (v *ImplDiffResp) UnmarshalJSON(raw []byte) error {
	type plain ImplDiffResp
	var p plain
	if err := decodeDTO(raw, &p, "ImplDiffResp"); err != nil {
		return err
	}
	*v = ImplDiffResp(p)
	return nil
}

type GoldenTaskReq struct {
	Name     string   `json:"name"`
	Prompt   string   `json:"prompt"`
	Skill    string   `json:"skill"`
	TestCmd  string   `json:"test_cmd"`
	LintCmd  string   `json:"lint_cmd"`
	BuildCmd string   `json:"build_cmd"`
	Rubric   string   `json:"rubric"`
	Tags     []string `json:"tags"`
	RepoKey  *string  `json:"repo_key"`
	Enabled  bool     `json:"enabled"`
}

func (v *GoldenTaskReq) UnmarshalJSON(raw []byte) error {
	type plain GoldenTaskReq
	var p plain
	if err := decodeDTO(raw, &p, "GoldenTaskReq"); err != nil {
		return err
	}
	*v = GoldenTaskReq(p)
	return nil
}

type RunGoldenReq struct {
	Mode     string      `json:"mode"`
	Provider *string     `json:"provider"`
	Target   *EvalTarget `json:"target"`
}

func (v *RunGoldenReq) UnmarshalJSON(raw []byte) error {
	type plain RunGoldenReq
	var p plain
	if err := decodeDTO(raw, &p, "RunGoldenReq"); err != nil {
		return err
	}
	*v = RunGoldenReq(p)
	return nil
}

type RateIterationReq struct {
	Rating uint8  `json:"rating"`
	Note   string `json:"note"`
}

func (v *RateIterationReq) UnmarshalJSON(raw []byte) error {
	type plain RateIterationReq
	var p plain
	if err := decodeDTO(raw, &p, "RateIterationReq"); err != nil {
		return err
	}
	*v = RateIterationReq(p)
	return nil
}

type RegressionReq struct {
	Name *string `json:"name"`
}

func (v *RegressionReq) UnmarshalJSON(raw []byte) error {
	type plain RegressionReq
	var p plain
	if err := decodeDTO(raw, &p, "RegressionReq"); err != nil {
		return err
	}
	*v = RegressionReq(p)
	return nil
}

type StartMatrixReq struct {
	Name        string                   `json:"name"`
	Mode        string                   `json:"mode"`
	Providers   []string                 `json:"providers"`
	Skills      []SkillSourceReq         `json:"skills"`
	Prompts     []MatrixPrompt           `json:"prompts"`
	Target      *EvalTarget              `json:"target"`
	TestCmd     *string                  `json:"test_cmd"`
	LintCmd     *string                  `json:"lint_cmd"`
	BaseRef     *string                  `json:"base_ref"`
	Weights     *ScoreWeights            `json:"weights"`
	Validations []SkillEvalValidationCfg `json:"validations"`
	Iterations  uint32                   `json:"iterations"`
}

func (v *StartMatrixReq) UnmarshalJSON(raw []byte) error {
	type plain StartMatrixReq
	var p plain
	if err := decodeDTO(raw, &p, "StartMatrixReq"); err != nil {
		return err
	}
	*v = StartMatrixReq(p)
	return nil
}

type SkillSourceInfo struct {
	Kind        string  `json:"kind"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Provider    *string `json:"provider"`
}

func (v *SkillSourceInfo) UnmarshalJSON(raw []byte) error {
	type plain SkillSourceInfo
	var p plain
	if err := decodeDTO(raw, &p, "SkillSourceInfo"); err != nil {
		return err
	}
	*v = SkillSourceInfo(p)
	return nil
}

type SkillSourcesResp struct {
	Sources []SkillSourceInfo `json:"sources"`
}

func (v *SkillSourcesResp) UnmarshalJSON(raw []byte) error {
	type plain SkillSourcesResp
	var p plain
	if err := decodeDTO(raw, &p, "SkillSourcesResp"); err != nil {
		return err
	}
	*v = SkillSourcesResp(p)
	return nil
}

type StartSkillReviewReq struct {
	SkillName    string   `json:"skill_name"`
	SkillSource  string   `json:"skill_source"`
	Providers    []string `json:"providers"`
	AgentMode    string   `json:"agent_mode"`
	Instructions string   `json:"instructions"`
}

func (v *StartSkillReviewReq) UnmarshalJSON(raw []byte) error {
	type plain StartSkillReviewReq
	var p plain
	if err := decodeDTO(raw, &p, "StartSkillReviewReq"); err != nil {
		return err
	}
	*v = StartSkillReviewReq(p)
	return nil
}

type ApplySkillFixReq struct {
	Provider     string `json:"provider"`
	Instructions string `json:"instructions"`
}

func (v *ApplySkillFixReq) UnmarshalJSON(raw []byte) error {
	type plain ApplySkillFixReq
	var p plain
	if err := decodeDTO(raw, &p, "ApplySkillFixReq"); err != nil {
		return err
	}
	*v = ApplySkillFixReq(p)
	return nil
}

type SkillEvalSummary struct {
	ID               string          `json:"id"`
	WorkspaceID      string          `json:"workspace_id"`
	SourceSkill      string          `json:"source_skill"`
	Task             string          `json:"task"`
	ImplCLI          string          `json:"impl_cli"`
	TargetIterations uint32          `json:"target_iterations"`
	Status           SkillEvalStatus `json:"status"`
	Error            *string         `json:"error"`
	Summary          string          `json:"summary"`
	BestIteration    *uint32         `json:"best_iteration"`
	BestScore        *float64        `json:"best_score"`
	Mode             string          `json:"mode"`
	GoldenTaskID     *string         `json:"golden_task_id"`
	MatrixID         *string         `json:"matrix_id"`
	DimProvider      *string         `json:"dim_provider"`
	DimSkill         *string         `json:"dim_skill"`
	DimPrompt        *string         `json:"dim_prompt"`
	CompositeScore   *float64        `json:"composite_score"`
	Promoted         bool            `json:"promoted"`
	IterationCount   uint32          `json:"iteration_count"`
	CreatedAt        chronotime.Time `json:"created_at"`
}

func (v *SkillEvalSummary) UnmarshalJSON(raw []byte) error {
	type plain SkillEvalSummary
	var p plain
	if err := decodeDTO(raw, &p, "SkillEvalSummary"); err != nil {
		return err
	}
	*v = SkillEvalSummary(p)
	return nil
}

type SkillEvalSummaryPage struct {
	Items      []SkillEvalSummary `json:"items"`
	NextCursor *string            `json:"next_cursor"`
}

func (v *SkillEvalSummaryPage) UnmarshalJSON(raw []byte) error {
	type plain SkillEvalSummaryPage
	var p plain
	if err := decodeDTO(raw, &p, "SkillEvalSummaryPage"); err != nil {
		return err
	}
	*v = SkillEvalSummaryPage(p)
	return nil
}

type GoldenTaskInput struct {
	Name     string   `json:"name"`
	Prompt   string   `json:"prompt"`
	Skill    string   `json:"skill"`
	TestCmd  string   `json:"test_cmd"`
	LintCmd  string   `json:"lint_cmd"`
	BuildCmd string   `json:"build_cmd"`
	Rubric   string   `json:"rubric"`
	Tags     []string `json:"tags"`
	Enabled  bool     `json:"enabled"`
}

func (v *GoldenTaskInput) UnmarshalJSON(raw []byte) error {
	type plain GoldenTaskInput
	var p plain
	if err := decodeDTO(raw, &p, "GoldenTaskInput"); err != nil {
		return err
	}
	*v = GoldenTaskInput(p)
	return nil
}

var defaults = map[string]map[string]string{
	"SkillFinding":           {},
	"SkillScoreRow":          {},
	"SkillStaticReport":      {},
	"SkillReviewAgent":       {"session_id": "zero", "findings": "zero"},
	"SkillReviewSummary":     {"patch_plan": "zero"},
	"SkillReview":            {"instructions": "zero", "agents": "zero", "fix_agent": "zero", "static_report": "zero", "summary": "zero"},
	"EvalFinding":            {"suggestion": "zero", "location": "zero"},
	"EvalValidationState":    {"passed": "zero", "score": "zero", "session_id": "zero", "findings": "zero"},
	"EvalIteration":          {"base_iter": "zero", "skill_after": "zero", "impl_session_id": "zero", "impl_summary": "zero", "worktree_path": "zero", "note": "zero", "score": "zero", "agents": "zero", "improvement_summary": "zero", "skill_diff": "zero", "scoring": "zero", "proof_pack_id": "zero", "human_rating": "zero", "human_note": "zero", "human_rater": "zero"},
	"SkillEval":              {"error": "zero", "summary": "zero", "best_iteration": "zero", "best_score": "zero", "iterations": "zero", "config": "zero", "mode": "zero", "golden_task_id": "zero", "matrix_id": "zero", "dim_provider": "zero", "dim_skill": "zero", "dim_prompt": "zero", "composite_score": "zero", "promoted": "zero", "promoted_at": "zero", "promoted_by": "zero"},
	"SignalScore":            {"detail": "zero"},
	"DiffScore":              {"detail": "zero"},
	"HumanScore":             {"note": "zero", "rater": "zero"},
	"ScoreWeights":           {},
	"EvalScore":              {"proof_status": "zero", "done_score": "zero"},
	"GoldenTask":             {"skill": "zero", "test_cmd": "zero", "lint_cmd": "zero", "build_cmd": "zero", "rubric": "zero", "tags": "zero", "source_eval_id": "zero", "source_iter_id": "zero"},
	"PromoteGate":            {},
	"MatrixPrompt":           {"golden_task_id": "zero"},
	"MatrixCell":             {"composite_score": "zero", "proof_status": "zero", "best_iteration": "zero"},
	"EvalMatrix":             {"repo_key": "zero", "mode": "zero", "providers": "zero", "skills": "zero", "prompts": "zero", "cells": "zero"},
	"SkillEvalValidationCfg": {"providers": "zero", "model": "zero"},
	"SkillEvalImproverCfg":   {"model": "zero"},
	"SkillEvalConfig":        {"iterations": "default_iterations", "validator_passes": "default_validator_passes", "weights": "zero", "promote_min_score": "default_promote_min_score", "require_proof_pass": "default_true", "default_test_cmd": "zero", "default_lint_cmd": "zero"},
	"EvalTarget":             {"git_ref": "zero", "path": "zero"},
	"SkillSourceReq":         {"provider": "zero"},
	"StartSkillEvalReq":      {"improver": "zero", "base_ref": "zero", "validator_passes": "default_validator_passes", "mode": "zero", "golden_task_id": "zero", "target": "zero", "test_cmd": "zero", "lint_cmd": "zero", "weights": "zero"},
	"PromoteSkillReq":        {"force": "zero"},
	"ImplDiffResp":           {},
	"GoldenTaskReq":          {"skill": "zero", "test_cmd": "zero", "lint_cmd": "zero", "build_cmd": "zero", "rubric": "zero", "tags": "zero", "repo_key": "zero", "enabled": "default_true"},
	"RunGoldenReq":           {"mode": "zero", "provider": "zero", "target": "zero"},
	"RateIterationReq":       {"note": "zero"},
	"RegressionReq":          {"name": "zero"},
	"StartMatrixReq":         {"mode": "zero", "target": "zero", "test_cmd": "zero", "lint_cmd": "zero", "base_ref": "zero", "weights": "zero", "validations": "zero", "iterations": "default_iterations"},
	"SkillSourceInfo":        {"description": "zero", "provider": "zero"},
	"SkillSourcesResp":       {},
	"StartSkillReviewReq":    {"skill_source": "zero", "providers": "zero", "agent_mode": "zero", "instructions": "zero"},
	"ApplySkillFixReq":       {"provider": "zero", "instructions": "zero"},
	"SkillEvalSummary":       {},
	"SkillEvalSummaryPage":   {},
	"GoldenTaskInput":        {},
}

func (v SkillFinding) MarshalJSON() ([]byte, error)           { return Marshal(v) }
func (v SkillScoreRow) MarshalJSON() ([]byte, error)          { return Marshal(v) }
func (v SkillStaticReport) MarshalJSON() ([]byte, error)      { return Marshal(v) }
func (v SkillReviewAgent) MarshalJSON() ([]byte, error)       { return Marshal(v) }
func (v SkillReviewSummary) MarshalJSON() ([]byte, error)     { return Marshal(v) }
func (v SkillReview) MarshalJSON() ([]byte, error)            { return Marshal(v) }
func (v EvalFinding) MarshalJSON() ([]byte, error)            { return Marshal(v) }
func (v EvalValidationState) MarshalJSON() ([]byte, error)    { return Marshal(v) }
func (v EvalIteration) MarshalJSON() ([]byte, error)          { return Marshal(v) }
func (v SkillEval) MarshalJSON() ([]byte, error)              { return Marshal(v) }
func (v SignalScore) MarshalJSON() ([]byte, error)            { return Marshal(v) }
func (v DiffScore) MarshalJSON() ([]byte, error)              { return Marshal(v) }
func (v HumanScore) MarshalJSON() ([]byte, error)             { return Marshal(v) }
func (v ScoreWeights) MarshalJSON() ([]byte, error)           { return Marshal(v) }
func (v EvalScore) MarshalJSON() ([]byte, error)              { return Marshal(v) }
func (v GoldenTask) MarshalJSON() ([]byte, error)             { return Marshal(v) }
func (v PromoteGate) MarshalJSON() ([]byte, error)            { return Marshal(v) }
func (v MatrixPrompt) MarshalJSON() ([]byte, error)           { return Marshal(v) }
func (v MatrixCell) MarshalJSON() ([]byte, error)             { return Marshal(v) }
func (v EvalMatrix) MarshalJSON() ([]byte, error)             { return Marshal(v) }
func (v SkillEvalValidationCfg) MarshalJSON() ([]byte, error) { return Marshal(v) }
func (v SkillEvalImproverCfg) MarshalJSON() ([]byte, error)   { return Marshal(v) }
func (v SkillEvalConfig) MarshalJSON() ([]byte, error)        { return Marshal(v) }
func (v EvalTarget) MarshalJSON() ([]byte, error)             { return Marshal(v) }
func (v SkillSourceReq) MarshalJSON() ([]byte, error)         { return Marshal(v) }
func (v StartSkillEvalReq) MarshalJSON() ([]byte, error)      { return Marshal(v) }
func (v PromoteSkillReq) MarshalJSON() ([]byte, error)        { return Marshal(v) }
func (v ImplDiffResp) MarshalJSON() ([]byte, error)           { return Marshal(v) }
func (v GoldenTaskReq) MarshalJSON() ([]byte, error)          { return Marshal(v) }
func (v RunGoldenReq) MarshalJSON() ([]byte, error)           { return Marshal(v) }
func (v RateIterationReq) MarshalJSON() ([]byte, error)       { return Marshal(v) }
func (v RegressionReq) MarshalJSON() ([]byte, error)          { return Marshal(v) }
func (v StartMatrixReq) MarshalJSON() ([]byte, error)         { return Marshal(v) }
func (v SkillSourceInfo) MarshalJSON() ([]byte, error)        { return Marshal(v) }
func (v SkillSourcesResp) MarshalJSON() ([]byte, error)       { return Marshal(v) }
func (v StartSkillReviewReq) MarshalJSON() ([]byte, error)    { return Marshal(v) }
func (v ApplySkillFixReq) MarshalJSON() ([]byte, error)       { return Marshal(v) }
func (v SkillEvalSummary) MarshalJSON() ([]byte, error)       { return Marshal(v) }
func (v SkillEvalSummaryPage) MarshalJSON() ([]byte, error)   { return Marshal(v) }
func (v GoldenTaskInput) MarshalJSON() ([]byte, error)        { return Marshal(v) }
