package runwithottorepo

import "otto/internal/chronotime"

type Run struct {
	ID               string          `json:"id"`
	WorkspaceID      string          `json:"workspace_id"`
	Title            string          `json:"title"`
	SourceKind       SourceKind      `json:"source_kind"`
	SourceRef        string          `json:"source_ref"`
	SourceURL        *string         `json:"source_url"`
	Goal             string          `json:"goal"`
	Mode             Mode            `json:"mode"`
	Provider         string          `json:"provider"`
	Model            string          `json:"model"`
	RepoID           *string         `json:"repo_id"`
	RepoPath         *string         `json:"repo_path"`
	BaseBranch       *string         `json:"base_branch"`
	Branch           *string         `json:"branch"`
	WorktreePath     *string         `json:"worktree_path"`
	BaseCommit       *string         `json:"base_commit"`
	Status           Status          `json:"status"`
	Error            *string         `json:"error"`
	OriginKind       Origin          `json:"origin_kind"`
	OriginChat       *string         `json:"origin_chat"`
	OriginThread     *string         `json:"origin_thread"`
	OriginUser       *string         `json:"origin_user"`
	CallbackURL      *string         `json:"callback_url"`
	GoalLoopID       *string         `json:"goal_loop_id"`
	ReviewID         *string         `json:"review_id"`
	ProofPackID      *string         `json:"proof_pack_id"`
	ProofStatus      *string         `json:"proof_status"`
	RiskScore        *int64          `json:"risk_score"`
	FindingsTotal    int64           `json:"findings_total"`
	FindingsBlocking int64           `json:"findings_blocking"`
	PRDraftJSON      *string         `json:"pr_draft_json"`
	PRURL            *string         `json:"pr_url"`
	AutoOpenPR       bool            `json:"auto_open_pr"`
	ApprovalDecision *string         `json:"approval_decision"`
	ApprovedBy       *string         `json:"approved_by"`
	ApprovedAt       *string         `json:"approved_at"`
	ResultSummary    *string         `json:"result_summary"`
	ContextSummary   *string         `json:"context_summary"`
	CreatedBy        string          `json:"created_by"`
	CreatedAt        chronotime.Time `json:"created_at"`
	UpdatedAt        chronotime.Time `json:"updated_at"`
}

type Event struct {
	ID          string          `json:"id"`
	RunID       string          `json:"run_id"`
	WorkspaceID string          `json:"workspace_id"`
	Kind        string          `json:"kind"`
	Status      *string         `json:"status"`
	Message     string          `json:"message"`
	Detail      any             `json:"detail"`
	CreatedAt   chronotime.Time `json:"created_at"`
}

type NewRun struct {
	WorkspaceID    string     `json:"workspace_id"`
	Title          string     `json:"title"`
	SourceKind     SourceKind `json:"source_kind"`
	SourceRef      string     `json:"source_ref"`
	SourceURL      *string    `json:"source_url"`
	Goal           string     `json:"goal"`
	Mode           Mode       `json:"mode"`
	Provider       string     `json:"provider"`
	Model          string     `json:"model"`
	RepoID         *string    `json:"repo_id"`
	OriginKind     Origin     `json:"origin_kind"`
	OriginChat     *string    `json:"origin_chat"`
	OriginThread   *string    `json:"origin_thread"`
	OriginUser     *string    `json:"origin_user"`
	CallbackURL    *string    `json:"callback_url"`
	AutoOpenPR     bool       `json:"auto_open_pr"`
	ContextSummary *string    `json:"context_summary"`
	CreatedBy      string     `json:"created_by"`
}

type Patch struct {
	Title            *string `json:"title"`
	Goal             *string `json:"goal"`
	SourceURL        *string `json:"source_url"`
	RepoID           *string `json:"repo_id"`
	RepoPath         *string `json:"repo_path"`
	BaseBranch       *string `json:"base_branch"`
	Branch           *string `json:"branch"`
	WorktreePath     *string `json:"worktree_path"`
	BaseCommit       *string `json:"base_commit"`
	GoalLoopID       *string `json:"goal_loop_id"`
	ReviewID         *string `json:"review_id"`
	ProofPackID      *string `json:"proof_pack_id"`
	ProofStatus      *string `json:"proof_status"`
	RiskScore        *int64  `json:"risk_score"`
	FindingsTotal    *int64  `json:"findings_total"`
	FindingsBlocking *int64  `json:"findings_blocking"`
	PRDraftJSON      *string `json:"pr_draft_json"`
	PRURL            *string `json:"pr_url"`
	ApprovalDecision *string `json:"approval_decision"`
	ApprovedBy       *string `json:"approved_by"`
	ApprovedAt       *string `json:"approved_at"`
	ResultSummary    *string `json:"result_summary"`
	ContextSummary   *string `json:"context_summary"`
}

type NewEvent struct {
	RunID       string  `json:"run_id"`
	WorkspaceID string  `json:"workspace_id"`
	Kind        string  `json:"kind"`
	Status      *string `json:"status"`
	Message     string  `json:"message"`
	Detail      any     `json:"detail"`
}
