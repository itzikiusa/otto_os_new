package automation

import (
	"otto/internal/chronotime"
)

type AcceptanceCriterion struct {
	ID         string  `json:"id"`
	Text       string  `json:"text"`
	Verify     string  `json:"verify"`
	VerifyKind string  `json:"verify_kind"`
	VerifyCmd  *string `json:"verify_cmd"`
}

func (v *AcceptanceCriterion) UnmarshalJSON(raw []byte) error {
	type plain AcceptanceCriterion
	var p plain
	p.VerifyKind = "manual"
	if e := decodeTyped(raw, acceptanceCriterionSchema(), &p); e != nil {
		return e
	}
	*v = AcceptanceCriterion(p)
	return nil
}

type GoalLoopDefinition struct {
	Title              string                `json:"title"`
	Summary            string                `json:"summary"`
	Objectives         []string              `json:"objectives"`
	AcceptanceCriteria []AcceptanceCriterion `json:"acceptance_criteria"`
	Constraints        []string              `json:"constraints"`
	OutOfScope         []string              `json:"out_of_scope"`
	SuccessSignal      string                `json:"success_signal"`
}

func (v *GoalLoopDefinition) UnmarshalJSON(raw []byte) error {
	type plain GoalLoopDefinition
	var p plain
	p.Objectives = []string{}
	p.Constraints = []string{}
	p.OutOfScope = []string{}
	if e := decodeTyped(raw, goalLoopDefinitionSchema(), &p); e != nil {
		return e
	}
	*v = GoalLoopDefinition(p)
	return nil
}
func (v GoalLoopDefinition) MarshalJSON() ([]byte, error) {
	type plain GoalLoopDefinition
	p := plain(v)
	if p.Objectives == nil {
		p.Objectives = []string{}
	}
	if p.AcceptanceCriteria == nil {
		p.AcceptanceCriteria = []AcceptanceCriterion{}
	}
	if p.Constraints == nil {
		p.Constraints = []string{}
	}
	if p.OutOfScope == nil {
		p.OutOfScope = []string{}
	}
	return sourceJSON(p)
}

type GoalLoopLimits struct {
	MaxIterations          uint32   `json:"max_iterations"`
	MaxRuntimeSecs         uint64   `json:"max_runtime_secs"`
	PerPhaseTimeoutSecs    uint64   `json:"per_phase_timeout_secs"`
	MaxCostUSD             *float64 `json:"max_cost_usd"`
	MaxAttemptsPerExecutor uint32   `json:"max_attempts_per_executor"`
}

func (v *GoalLoopLimits) UnmarshalJSON(raw []byte) error {
	type plain GoalLoopLimits
	var p plain
	p.MaxAttemptsPerExecutor = 3
	if e := decodeTyped(raw, goalLoopLimitsSchema(), &p); e != nil {
		return e
	}
	*v = GoalLoopLimits(p)
	return nil
}

type GoalLoopAgentCfg struct {
	Name        string `json:"name"`
	Provider    string `json:"provider"`
	Model       string `json:"model"`
	PromptExtra string `json:"prompt_extra"`
}

func (v *GoalLoopAgentCfg) UnmarshalJSON(raw []byte) error {
	type plain GoalLoopAgentCfg
	var p plain
	if e := decodeTyped(raw, goalLoopAgentCfgSchema(), &p); e != nil {
		return e
	}
	*v = GoalLoopAgentCfg(p)
	return nil
}

type GoalLoopRoleCfg struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Prompt   string `json:"prompt"`
}

func (v *GoalLoopRoleCfg) UnmarshalJSON(raw []byte) error {
	type plain GoalLoopRoleCfg
	var p plain
	if e := decodeTyped(raw, goalLoopRoleCfgSchema(), &p); e != nil {
		return e
	}
	*v = GoalLoopRoleCfg(p)
	return nil
}

type GoalLoopConfig struct {
	AllowCommits  bool               `json:"allow_commits"`
	Mode          string             `json:"mode"`
	SourceLinks   []string           `json:"source_links"`
	Skills        []string           `json:"skills"`
	RequireReview bool               `json:"require_review"`
	Executors     []GoalLoopAgentCfg `json:"executors"`
	Planner       GoalLoopRoleCfg    `json:"planner"`
	Evaluator     GoalLoopRoleCfg    `json:"evaluator"`
	Digester      GoalLoopRoleCfg    `json:"digester"`
	Definer       GoalLoopRoleCfg    `json:"definer"`
}

func (v *GoalLoopConfig) UnmarshalJSON(raw []byte) error {
	type plain GoalLoopConfig
	var p plain
	p.Mode = "build"
	p.SourceLinks = []string{}
	p.Skills = []string{}
	if e := decodeTyped(raw, goalLoopConfigSchema(), &p); e != nil {
		return e
	}
	*v = GoalLoopConfig(p)
	return nil
}
func (v GoalLoopConfig) MarshalJSON() ([]byte, error) {
	type plain GoalLoopConfig
	p := plain(v)
	if p.SourceLinks == nil {
		p.SourceLinks = []string{}
	}
	if p.Skills == nil {
		p.Skills = []string{}
	}
	if p.Executors == nil {
		p.Executors = []GoalLoopAgentCfg{}
	}
	return sourceJSON(p)
}

type LoopAgentState struct {
	Name          string  `json:"name"`
	Provider      string  `json:"provider"`
	Model         string  `json:"model"`
	Status        string  `json:"status"`
	Note          string  `json:"note"`
	SessionID     *string `json:"session_id"`
	OutputSummary *string `json:"output_summary"`
}

func (v *LoopAgentState) UnmarshalJSON(raw []byte) error {
	type plain LoopAgentState
	var p plain
	if e := decodeTyped(raw, loopAgentStateSchema(), &p); e != nil {
		return e
	}
	*v = LoopAgentState(p)
	return nil
}

type EvalCriterion struct {
	ID       string `json:"id"`
	Met      bool   `json:"met"`
	Evidence string `json:"evidence"`
}

func (v *EvalCriterion) UnmarshalJSON(raw []byte) error {
	type plain EvalCriterion
	var p plain
	if e := decodeTyped(raw, evalCriterionSchema(), &p); e != nil {
		return e
	}
	*v = EvalCriterion(p)
	return nil
}

type GoalLoopEvaluation struct {
	ProgressPct uint32          `json:"progress_pct"`
	Verdict     string          `json:"verdict"`
	Criteria    []EvalCriterion `json:"criteria"`
	Feedback    string          `json:"feedback"`
	Rationale   string          `json:"rationale"`
}

func (v *GoalLoopEvaluation) UnmarshalJSON(raw []byte) error {
	type plain GoalLoopEvaluation
	var p plain
	p.Criteria = []EvalCriterion{}
	if e := decodeTyped(raw, goalLoopEvaluationSchema(), &p); e != nil {
		return e
	}
	*v = GoalLoopEvaluation(p)
	return nil
}
func (v GoalLoopEvaluation) MarshalJSON() ([]byte, error) {
	type plain GoalLoopEvaluation
	p := plain(v)
	if p.Criteria == nil {
		p.Criteria = []EvalCriterion{}
	}
	return sourceJSON(p)
}

type GoalHumanVerification struct {
	CriterionID       string          `json:"criterion_id"`
	CriterionRevision string          `json:"criterion_revision"`
	VerifiedBy        string          `json:"verified_by"`
	Evidence          string          `json:"evidence"`
	VerifiedAt        chronotime.Time `json:"verified_at"`
}

func (v *GoalHumanVerification) UnmarshalJSON(raw []byte) error {
	type plain GoalHumanVerification
	var p plain
	if e := decodeTyped(raw, goalHumanVerificationSchema(), &p); e != nil {
		return e
	}
	*v = GoalHumanVerification(p)
	return nil
}

type GoalQuestion struct {
	ID         string           `json:"id"`
	Question   string           `json:"question"`
	Answer     *string          `json:"answer"`
	AnsweredBy *string          `json:"answered_by"`
	AnsweredAt *chronotime.Time `json:"answered_at"`
}

func (v *GoalQuestion) UnmarshalJSON(raw []byte) error {
	type plain GoalQuestion
	var p plain
	if e := decodeTyped(raw, goalQuestionSchema(), &p); e != nil {
		return e
	}
	*v = GoalQuestion(p)
	return nil
}

type GoalLoopLedger struct {
	ResumeEvaluationIteration *uint32                 `json:"resume_evaluation_iteration"`
	Verifications             []GoalHumanVerification `json:"verifications"`
	Questions                 []GoalQuestion          `json:"questions"`
	NextAction                string                  `json:"next_action"`
	LastFailureSignature      string                  `json:"last_failure_signature"`
	RepeatedFailures          uint32                  `json:"repeated_failures"`
	ReviewSummary             string                  `json:"review_summary"`
	ReviewPassed              bool                    `json:"review_passed"`
}

func (v *GoalLoopLedger) UnmarshalJSON(raw []byte) error {
	type plain GoalLoopLedger
	var p plain
	p.Verifications = []GoalHumanVerification{}
	p.Questions = []GoalQuestion{}
	if e := decodeTyped(raw, goalLoopLedgerSchema(), &p); e != nil {
		return e
	}
	*v = GoalLoopLedger(p)
	return nil
}
func (v GoalLoopLedger) MarshalJSON() ([]byte, error) {
	type plain GoalLoopLedger
	p := plain(v)
	if p.Verifications == nil {
		p.Verifications = []GoalHumanVerification{}
	}
	if p.Questions == nil {
		p.Questions = []GoalQuestion{}
	}
	return sourceJSON(p)
}

type GoalLoop struct {
	ID                string             `json:"id"`
	WorkspaceID       string             `json:"workspace_id"`
	Name              string             `json:"name"`
	RepoPath          string             `json:"repo_path"`
	Definition        GoalLoopDefinition `json:"definition"`
	Limits            GoalLoopLimits     `json:"limits"`
	Config            GoalLoopConfig     `json:"config"`
	Status            GoalLoopStatus     `json:"status"`
	Phase             GoalLoopPhase      `json:"phase"`
	IterationsStarted uint32             `json:"iterations_started"`
	CurrentIteration  uint32             `json:"current_iteration"`
	ProgressPct       uint32             `json:"progress_pct"`
	ContextDigest     string             `json:"context_digest"`
	Ledger            GoalLoopLedger     `json:"ledger"`
	Branch            *string            `json:"branch"`
	WorktreePath      *string            `json:"worktree_path"`
	BaseCommit        *string            `json:"base_commit"`
	Summary           *string            `json:"summary"`
	Error             *string            `json:"error"`
	RunStartedAt      *chronotime.Time   `json:"run_started_at"`
	ElapsedSecs       uint64             `json:"elapsed_secs"`
	CostUSD           float64            `json:"cost_usd"`
	CreatedBy         string             `json:"created_by"`
	CreatedAt         chronotime.Time    `json:"created_at"`
	UpdatedAt         chronotime.Time    `json:"updated_at"`
	FinishedAt        *chronotime.Time   `json:"finished_at"`
}

func (v *GoalLoop) UnmarshalJSON(raw []byte) error {
	type plain GoalLoop
	var p plain
	if e := decodeTyped(raw, goalLoopSchema(), &p); e != nil {
		return e
	}
	*v = GoalLoop(p)
	return nil
}

type GoalLoopIteration struct {
	ID           string              `json:"id"`
	LoopID       string              `json:"loop_id"`
	WorkspaceID  string              `json:"workspace_id"`
	Idx          uint32              `json:"idx"`
	Status       string              `json:"status"`
	Plan         string              `json:"plan"`
	Agents       []LoopAgentState    `json:"agents"`
	Evaluation   *GoalLoopEvaluation `json:"evaluation"`
	ContextIn    string              `json:"context_in"`
	ContextOut   string              `json:"context_out"`
	TokensInput  uint64              `json:"tokens_input"`
	TokensOutput uint64              `json:"tokens_output"`
	CostUSD      float64             `json:"cost_usd"`
	StartedAt    chronotime.Time     `json:"started_at"`
	FinishedAt   *chronotime.Time    `json:"finished_at"`
}

func (v *GoalLoopIteration) UnmarshalJSON(raw []byte) error {
	type plain GoalLoopIteration
	var p plain
	p.Agents = []LoopAgentState{}
	if e := decodeTyped(raw, goalLoopIterationSchema(), &p); e != nil {
		return e
	}
	*v = GoalLoopIteration(p)
	return nil
}
func (v GoalLoopIteration) MarshalJSON() ([]byte, error) {
	type plain GoalLoopIteration
	p := plain(v)
	if p.Agents == nil {
		p.Agents = []LoopAgentState{}
	}
	p.CostUSD = 0
	return goalFloatWire(p, "cost_usd", v.CostUSD)
}

type GoalLoopDetail struct {
	Loop       GoalLoop            `json:"loop"`
	Iterations []GoalLoopIteration `json:"iterations"`
}

func (v *GoalLoopDetail) UnmarshalJSON(raw []byte) error {
	type plain GoalLoopDetail
	var p plain
	if e := decodeTyped(raw, goalLoopDetailSchema(), &p); e != nil {
		return e
	}
	*v = GoalLoopDetail(p)
	return nil
}
func (v GoalLoopDetail) MarshalJSON() ([]byte, error) {
	type plain GoalLoopDetail
	p := plain(v)
	if p.Iterations == nil {
		p.Iterations = []GoalLoopIteration{}
	}
	return sourceJSON(p)
}

const DefaultDefinerPrompt = "You are refining a rough goal into a precise, loop-executable spec for an autonomous coding loop working in this repository. Read the codebase as needed. Produce a goal a small team of agents can iterate toward, with acceptance criteria that are CONCRETE and ideally machine-checkable (a test command, a file/behavior to verify). Avoid vague criteria like \"works correctly\"."
const DefaultPlannerPrompt = "You are the planner for one iteration of a goal loop. Given the goal, its acceptance criteria, the running context digest, and the previous iteration's evaluation (unmet criteria + feedback), produce a concrete, minimal plan for THIS iteration: what to change and why, and (if multiple executors) what each should do. Focus on closing the unmet criteria. Keep it actionable."
const DefaultEvaluatorPrompt = "You are the evaluator for a goal loop. The executors just worked in this repository (worktree). For EACH acceptance criterion decide met=true/false with concrete EVIDENCE (run the verify command, read the file, check the behavior). Be skeptical: do not mark a criterion met without evidence. Then give an overall progress_pct (0-100), a verdict (achieved only if ALL criteria are met; continue if more work remains; blocked if progress requires human input), and feedback for the next iteration."
const DefaultDigesterPrompt = "You are the memory of a goal loop. Compress the prior context plus this iteration's plan, executor results, and evaluation into a concise running summary (a few hundred words max): what is done, the current state, what remains, key decisions, and blockers. This summary is auxiliary memory; the git worktree is the source of truth."
