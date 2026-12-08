package improve

import "otto/internal/chronotime"

type Trigger string

const (
	TriggerScheduled Trigger = "scheduled"
	TriggerManual    Trigger = "manual"
	TriggerLive      Trigger = "live"
)

type RunStatus string

const (
	RunRunning RunStatus = "running"
	RunDone    RunStatus = "done"
	RunSkipped RunStatus = "skipped"
	RunFailed  RunStatus = "failed"
)

type EditStatus string

const (
	EditPending    EditStatus = "pending"
	EditApplied    EditStatus = "applied"
	EditRejected   EditStatus = "rejected"
	EditRolledBack EditStatus = "rolled_back"
	EditConflict   EditStatus = "conflict"
)

// Run and Edit retain the domain's complete serde wire shape. The frozen
// feedback-only repository rows remain private and are projected explicitly.
type Run struct {
	ID               string           `json:"id"`
	WorkspaceID      string           `json:"workspace_id"`
	Trigger          Trigger          `json:"trigger"`
	Status           RunStatus        `json:"status"`
	Summary          string           `json:"summary"`
	SessionsReviewed int64            `json:"sessions_reviewed"`
	Applied          int64            `json:"applied"`
	Pending          int64            `json:"pending"`
	Error            *string          `json:"error"`
	StartedAt        chronotime.Time  `json:"started_at"`
	FinishedAt       *chronotime.Time `json:"finished_at"`
}
type Edit struct {
	ID            string           `json:"id"`
	RunID         string           `json:"run_id"`
	WorkspaceID   string           `json:"workspace_id"`
	Target        Target           `json:"target"`
	TargetRef     string           `json:"target_ref"`
	TargetPath    string           `json:"target_path"`
	Kind          EditKind         `json:"kind"`
	Risk          Risk             `json:"risk"`
	Status        EditStatus       `json:"status"`
	Rationale     string           `json:"rationale"`
	Evidence      []string         `json:"evidence"`
	BeforeContent *string          `json:"before_content"`
	AfterContent  string           `json:"after_content"`
	AppliedAt     *chronotime.Time `json:"applied_at"`
	Actor         *string          `json:"actor"`
	CreatedAt     chronotime.Time  `json:"created_at"`
}

func publicRun(r run) Run {
	return Run{r.ID, r.WorkspaceID, Trigger(r.Trigger), RunStatus(r.Status), r.Summary, r.SessionsReviewed, r.Applied, r.Pending, r.Error, r.StartedAt, r.FinishedAt}
}
func publicEdit(r editRow) Edit {
	return Edit{r.ID, r.RunID, r.WorkspaceID, Target(r.Target), r.TargetRef, r.TargetPath, EditKind(r.Kind), Risk(r.Risk), EditStatus(r.Status), r.Rationale, append([]string{}, r.Evidence...), r.BeforeContent, r.AfterContent, r.AppliedAt, r.Actor, r.CreatedAt}
}
