// Code generated from crates/otto-core/src/event.rs field declarations; DO NOT EDIT field mappings independently.
package events

import "encoding/json"

// SessionStatus matches Event::SessionStatus.
type SessionStatus struct {
	SessionID   string       `json:"session_id"`
	WorkspaceID string       `json:"workspace_id"`
	Status      SessionState `json:"status"`
}

func (e SessionStatus) TypeName() string  { return "session_status" }
func (e SessionStatus) IsStreaming() bool { return false }
func (e SessionStatus) Clone() Event {
	return e
}
func (e SessionStatus) MarshalJSON() ([]byte, error) {
	type payload SessionStatus
	return marshalTagged(e.TypeName(), payload(e))
}

// SessionCreated matches Event::SessionCreated.
type SessionCreated struct {
	Session SessionRecord `json:"session"`
}

func (e SessionCreated) TypeName() string  { return "session_created" }
func (e SessionCreated) IsStreaming() bool { return false }
func (e SessionCreated) Clone() Event {
	e.Session = e.Session.Clone()
	return e
}
func (e SessionCreated) MarshalJSON() ([]byte, error) {
	type payload SessionCreated
	return marshalTagged(e.TypeName(), payload(e))
}

// SessionArchiveChanged matches Event::SessionArchiveChanged.
type SessionArchiveChanged struct {
	Session SessionRecord `json:"session"`
}

func (e SessionArchiveChanged) TypeName() string  { return "session_archive_changed" }
func (e SessionArchiveChanged) IsStreaming() bool { return false }
func (e SessionArchiveChanged) Clone() Event {
	e.Session = e.Session.Clone()
	return e
}
func (e SessionArchiveChanged) MarshalJSON() ([]byte, error) {
	type payload SessionArchiveChanged
	return marshalTagged(e.TypeName(), payload(e))
}

// SessionMetaUpdated matches Event::SessionMetaUpdated.
type SessionMetaUpdated struct {
	SessionID   string          `json:"session_id"`
	WorkspaceID string          `json:"workspace_id"`
	Meta        json.RawMessage `json:"meta"`
}

func (e SessionMetaUpdated) TypeName() string  { return "session_meta_updated" }
func (e SessionMetaUpdated) IsStreaming() bool { return false }
func (e SessionMetaUpdated) Clone() Event {
	e.Meta = cloneRaw(e.Meta)
	return e
}
func (e SessionMetaUpdated) MarshalJSON() ([]byte, error) {
	type payload SessionMetaUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// SessionRenamed matches Event::SessionRenamed.
type SessionRenamed struct {
	SessionID   string `json:"session_id"`
	WorkspaceID string `json:"workspace_id"`
	Title       string `json:"title"`
}

func (e SessionRenamed) TypeName() string  { return "session_renamed" }
func (e SessionRenamed) IsStreaming() bool { return false }
func (e SessionRenamed) Clone() Event {
	return e
}
func (e SessionRenamed) MarshalJSON() ([]byte, error) {
	type payload SessionRenamed
	return marshalTagged(e.TypeName(), payload(e))
}

// SessionRemoved matches Event::SessionRemoved.
type SessionRemoved struct {
	SessionID   string `json:"session_id"`
	WorkspaceID string `json:"workspace_id"`
}

func (e SessionRemoved) TypeName() string  { return "session_removed" }
func (e SessionRemoved) IsStreaming() bool { return false }
func (e SessionRemoved) Clone() Event {
	return e
}
func (e SessionRemoved) MarshalJSON() ([]byte, error) {
	type payload SessionRemoved
	return marshalTagged(e.TypeName(), payload(e))
}

// SessionAttention matches Event::SessionAttention.
type SessionAttention struct {
	SessionID   string `json:"session_id"`
	WorkspaceID string `json:"workspace_id"`
	Reason      string `json:"reason"`
	// Native-only immutable producer tuple. PTY wire stays unchanged.
	NoticeID *string `json:"notice_id,omitempty"`
	Epoch    *string `json:"epoch,omitempty"`
	Revision *string `json:"revision,omitempty"`
}

func (e SessionAttention) TypeName() string  { return "session_attention" }
func (e SessionAttention) IsStreaming() bool { return false }
func (e SessionAttention) Clone() Event {
	e.NoticeID = clonePointer(e.NoticeID)
	e.Epoch = clonePointer(e.Epoch)
	e.Revision = clonePointer(e.Revision)
	return e
}
func (e SessionAttention) MarshalJSON() ([]byte, error) {
	type payload SessionAttention
	return marshalTagged(e.TypeName(), payload(e))
}

// Notification matches Event::Notification.
type Notification struct {
	Notice NotificationRecord `json:"notice"`
	UserID *string            `json:"user_id,omitempty"`
}

func (e Notification) TypeName() string  { return "notification" }
func (e Notification) IsStreaming() bool { return false }
func (e Notification) Clone() Event {
	e.Notice = e.Notice.clone()
	e.UserID = clonePointer(e.UserID)
	return e
}
func (e Notification) MarshalJSON() ([]byte, error) {
	type payload Notification
	return marshalTagged(e.TypeName(), payload(e))
}

// ImprovementRunStarted matches Event::ImprovementRunStarted.
type ImprovementRunStarted struct {
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
}

func (e ImprovementRunStarted) TypeName() string  { return "improvement_run_started" }
func (e ImprovementRunStarted) IsStreaming() bool { return false }
func (e ImprovementRunStarted) Clone() Event {
	return e
}
func (e ImprovementRunStarted) MarshalJSON() ([]byte, error) {
	type payload ImprovementRunStarted
	return marshalTagged(e.TypeName(), payload(e))
}

// ImprovementRunFinished matches Event::ImprovementRunFinished.
type ImprovementRunFinished struct {
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
	Status      string `json:"status"`
	Applied     int64  `json:"applied"`
	Pending     int64  `json:"pending"`
}

func (e ImprovementRunFinished) TypeName() string  { return "improvement_run_finished" }
func (e ImprovementRunFinished) IsStreaming() bool { return false }
func (e ImprovementRunFinished) Clone() Event {
	return e
}
func (e ImprovementRunFinished) MarshalJSON() ([]byte, error) {
	type payload ImprovementRunFinished
	return marshalTagged(e.TypeName(), payload(e))
}

// ImprovementEditApplied matches Event::ImprovementEditApplied.
type ImprovementEditApplied struct {
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
	EditID      string `json:"edit_id"`
	TargetRef   string `json:"target_ref"`
}

func (e ImprovementEditApplied) TypeName() string  { return "improvement_edit_applied" }
func (e ImprovementEditApplied) IsStreaming() bool { return false }
func (e ImprovementEditApplied) Clone() Event {
	return e
}
func (e ImprovementEditApplied) MarshalJSON() ([]byte, error) {
	type payload ImprovementEditApplied
	return marshalTagged(e.TypeName(), payload(e))
}

// ImprovementApprovalPending matches Event::ImprovementApprovalPending.
type ImprovementApprovalPending struct {
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
	EditID      string `json:"edit_id"`
	TargetRef   string `json:"target_ref"`
}

func (e ImprovementApprovalPending) TypeName() string  { return "improvement_approval_pending" }
func (e ImprovementApprovalPending) IsStreaming() bool { return false }
func (e ImprovementApprovalPending) Clone() Event {
	return e
}
func (e ImprovementApprovalPending) MarshalJSON() ([]byte, error) {
	type payload ImprovementApprovalPending
	return marshalTagged(e.TypeName(), payload(e))
}

// TrailAppended matches Event::TrailAppended.
type TrailAppended struct {
	WorkspaceID string      `json:"workspace_id"`
	SessionID   string      `json:"session_id"`
	Event       TrailRecord `json:"event"`
}

func (e TrailAppended) TypeName() string  { return "trail_appended" }
func (e TrailAppended) IsStreaming() bool { return false }
func (e TrailAppended) Clone() Event {
	e.Event = e.Event.Clone()
	return e
}
func (e TrailAppended) MarshalJSON() ([]byte, error) {
	type payload TrailAppended
	return marshalTagged(e.TypeName(), payload(e))
}

// TasksUpdated matches Event::TasksUpdated.
type TasksUpdated struct {
	WorkspaceID string                `json:"workspace_id"`
	SessionID   string                `json:"session_id"`
	Tasks       List[AgentTaskRecord] `json:"tasks"`
}

func (e TasksUpdated) TypeName() string  { return "tasks_updated" }
func (e TasksUpdated) IsStreaming() bool { return false }
func (e TasksUpdated) Clone() Event {
	e.Tasks = cloneList(e.Tasks, func(value AgentTaskRecord) AgentTaskRecord { return value.Clone() })
	return e
}
func (e TasksUpdated) MarshalJSON() ([]byte, error) {
	type payload TasksUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// ApiHistoryAppended matches Event::ApiHistoryAppended.
type ApiHistoryAppended struct {
	WorkspaceID string  `json:"workspace_id"`
	EntryID     string  `json:"entry_id"`
	Source      string  `json:"source"`
	SessionID   *string `json:"session_id"`
	RequestID   *string `json:"request_id"`
}

func (e ApiHistoryAppended) TypeName() string  { return "api_history_appended" }
func (e ApiHistoryAppended) IsStreaming() bool { return false }
func (e ApiHistoryAppended) Clone() Event {
	e.SessionID = clonePointer(e.SessionID)
	e.RequestID = clonePointer(e.RequestID)
	return e
}
func (e ApiHistoryAppended) MarshalJSON() ([]byte, error) {
	type payload ApiHistoryAppended
	return marshalTagged(e.TypeName(), payload(e))
}

// ApiRunProgress matches Event::ApiRunProgress.
type ApiRunProgress struct {
	WorkspaceID  string `json:"workspace_id"`
	AutomationID string `json:"automation_id"`
	RunID        string `json:"run_id"`
	Status       string `json:"status"`
	StepsDone    uint64 `json:"steps_done"`
}

func (e ApiRunProgress) TypeName() string  { return "api_run_progress" }
func (e ApiRunProgress) IsStreaming() bool { return false }
func (e ApiRunProgress) Clone() Event {
	return e
}
func (e ApiRunProgress) MarshalJSON() ([]byte, error) {
	type payload ApiRunProgress
	return marshalTagged(e.TypeName(), payload(e))
}

// ApiClientChanged matches Event::ApiClientChanged.
type ApiClientChanged struct {
	WorkspaceID string  `json:"workspace_id"`
	Kind        string  `json:"kind"`
	ID          *string `json:"id"`
	Deleted     bool    `json:"deleted"`
}

func (e ApiClientChanged) TypeName() string  { return "api_client_changed" }
func (e ApiClientChanged) IsStreaming() bool { return false }
func (e ApiClientChanged) Clone() Event {
	e.ID = clonePointer(e.ID)
	return e
}
func (e ApiClientChanged) MarshalJSON() ([]byte, error) {
	type payload ApiClientChanged
	return marshalTagged(e.TypeName(), payload(e))
}

// SwarmRunUpdated matches Event::SwarmRunUpdated.
type SwarmRunUpdated struct {
	WorkspaceID string          `json:"workspace_id"`
	SwarmID     string          `json:"swarm_id"`
	Run         json.RawMessage `json:"run"`
}

func (e SwarmRunUpdated) TypeName() string  { return "swarm_run_updated" }
func (e SwarmRunUpdated) IsStreaming() bool { return false }
func (e SwarmRunUpdated) Clone() Event {
	e.Run = cloneRaw(e.Run)
	return e
}
func (e SwarmRunUpdated) MarshalJSON() ([]byte, error) {
	type payload SwarmRunUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// SwarmTaskUpdated matches Event::SwarmTaskUpdated.
type SwarmTaskUpdated struct {
	WorkspaceID string          `json:"workspace_id"`
	SwarmID     string          `json:"swarm_id"`
	ProjectID   string          `json:"project_id"`
	Task        json.RawMessage `json:"task"`
}

func (e SwarmTaskUpdated) TypeName() string  { return "swarm_task_updated" }
func (e SwarmTaskUpdated) IsStreaming() bool { return false }
func (e SwarmTaskUpdated) Clone() Event {
	e.Task = cloneRaw(e.Task)
	return e
}
func (e SwarmTaskUpdated) MarshalJSON() ([]byte, error) {
	type payload SwarmTaskUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// SwarmProjectCleared matches Event::SwarmProjectCleared.
type SwarmProjectCleared struct {
	WorkspaceID string `json:"workspace_id"`
	SwarmID     string `json:"swarm_id"`
	ProjectID   string `json:"project_id"`
}

func (e SwarmProjectCleared) TypeName() string  { return "swarm_project_cleared" }
func (e SwarmProjectCleared) IsStreaming() bool { return false }
func (e SwarmProjectCleared) Clone() Event {
	return e
}
func (e SwarmProjectCleared) MarshalJSON() ([]byte, error) {
	type payload SwarmProjectCleared
	return marshalTagged(e.TypeName(), payload(e))
}

// SwarmMessagePosted matches Event::SwarmMessagePosted.
type SwarmMessagePosted struct {
	WorkspaceID string          `json:"workspace_id"`
	SwarmID     string          `json:"swarm_id"`
	Message     json.RawMessage `json:"message"`
}

func (e SwarmMessagePosted) TypeName() string  { return "swarm_message_posted" }
func (e SwarmMessagePosted) IsStreaming() bool { return false }
func (e SwarmMessagePosted) Clone() Event {
	e.Message = cloneRaw(e.Message)
	return e
}
func (e SwarmMessagePosted) MarshalJSON() ([]byte, error) {
	type payload SwarmMessagePosted
	return marshalTagged(e.TypeName(), payload(e))
}

// SwarmStatus matches Event::SwarmStatus.
type SwarmStatus struct {
	WorkspaceID string `json:"workspace_id"`
	SwarmID     string `json:"swarm_id"`
	Status      string `json:"status"`
}

func (e SwarmStatus) TypeName() string  { return "swarm_status" }
func (e SwarmStatus) IsStreaming() bool { return false }
func (e SwarmStatus) Clone() Event {
	return e
}
func (e SwarmStatus) MarshalJSON() ([]byte, error) {
	type payload SwarmStatus
	return marshalTagged(e.TypeName(), payload(e))
}

// SwarmGoalUpdated matches Event::SwarmGoalUpdated.
type SwarmGoalUpdated struct {
	WorkspaceID string          `json:"workspace_id"`
	SwarmID     string          `json:"swarm_id"`
	TaskID      *string         `json:"task_id,omitempty"`
	Goal        json.RawMessage `json:"goal"`
}

func (e SwarmGoalUpdated) TypeName() string  { return "swarm_goal_updated" }
func (e SwarmGoalUpdated) IsStreaming() bool { return false }
func (e SwarmGoalUpdated) Clone() Event {
	e.TaskID = clonePointer(e.TaskID)
	e.Goal = cloneRaw(e.Goal)
	return e
}
func (e SwarmGoalUpdated) MarshalJSON() ([]byte, error) {
	type payload SwarmGoalUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// UsageMetricsTick matches Event::UsageMetricsTick.
type UsageMetricsTick struct {
	TS string `json:"ts"`
}

func (e UsageMetricsTick) TypeName() string  { return "usage_metrics_tick" }
func (e UsageMetricsTick) IsStreaming() bool { return false }
func (e UsageMetricsTick) Clone() Event {
	return e
}
func (e UsageMetricsTick) MarshalJSON() ([]byte, error) {
	type payload UsageMetricsTick
	return marshalTagged(e.TypeName(), payload(e))
}

// ProductChanged matches Event::ProductChanged.
type ProductChanged struct {
	WorkspaceID string `json:"workspace_id"`
	StoryID     string `json:"story_id"`
	Section     string `json:"section"`
	Status      string `json:"status"`
}

func (e ProductChanged) TypeName() string  { return "product_changed" }
func (e ProductChanged) IsStreaming() bool { return false }
func (e ProductChanged) Clone() Event {
	return e
}
func (e ProductChanged) MarshalJSON() ([]byte, error) {
	type payload ProductChanged
	return marshalTagged(e.TypeName(), payload(e))
}

// PlanRun matches Event::PlanRun.
type PlanRun struct {
	WorkspaceID string       `json:"workspace_id"`
	StoryID     string       `json:"story_id"`
	SessionIDs  List[string] `json:"session_ids"`
	Interactive bool         `json:"interactive"`
}

func (e PlanRun) TypeName() string  { return "plan_run" }
func (e PlanRun) IsStreaming() bool { return false }
func (e PlanRun) Clone() Event {
	e.SessionIDs = cloneList(e.SessionIDs, func(value string) string { return value })
	return e
}
func (e PlanRun) MarshalJSON() ([]byte, error) {
	type payload PlanRun
	return marshalTagged(e.TypeName(), payload(e))
}

// ReviewChanged matches Event::ReviewChanged.
type ReviewChanged struct {
	WorkspaceID string  `json:"workspace_id"`
	SessionID   *string `json:"session_id"`
	ReviewID    string  `json:"review_id"`
	Status      string  `json:"status"`
}

func (e ReviewChanged) TypeName() string  { return "review_changed" }
func (e ReviewChanged) IsStreaming() bool { return false }
func (e ReviewChanged) Clone() Event {
	e.SessionID = clonePointer(e.SessionID)
	return e
}
func (e ReviewChanged) MarshalJSON() ([]byte, error) {
	type payload ReviewChanged
	return marshalTagged(e.TypeName(), payload(e))
}

// GoalLoopUpdated matches Event::GoalLoopUpdated.
type GoalLoopUpdated struct {
	WorkspaceID      string `json:"workspace_id"`
	LoopID           string `json:"loop_id"`
	Status           string `json:"status"`
	Phase            string `json:"phase"`
	CurrentIteration uint32 `json:"current_iteration"`
	ProgressPct      uint32 `json:"progress_pct"`
}

func (e GoalLoopUpdated) TypeName() string  { return "goal_loop_updated" }
func (e GoalLoopUpdated) IsStreaming() bool { return false }
func (e GoalLoopUpdated) Clone() Event {
	return e
}
func (e GoalLoopUpdated) MarshalJSON() ([]byte, error) {
	type payload GoalLoopUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// ImprovementUpdated matches Event::ImprovementUpdated.
type ImprovementUpdated struct {
	Kind string  `json:"kind"`
	ID   *string `json:"id"`
}

func (e ImprovementUpdated) TypeName() string  { return "improvement_updated" }
func (e ImprovementUpdated) IsStreaming() bool { return false }
func (e ImprovementUpdated) Clone() Event {
	e.ID = clonePointer(e.ID)
	return e
}
func (e ImprovementUpdated) MarshalJSON() ([]byte, error) {
	type payload ImprovementUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// WorkflowRunUpdated matches Event::WorkflowRunUpdated.
type WorkflowRunUpdated struct {
	WorkspaceID     string           `json:"workspace_id"`
	RunID           string           `json:"run_id"`
	Status          string           `json:"status"`
	NodeID          *string          `json:"node_id"`
	Rev             int64            `json:"rev"`
	Node            *json.RawMessage `json:"node,omitempty"`
	NodesDone       uint32           `json:"nodes_done"`
	NodesTotal      uint32           `json:"nodes_total"`
	WaitingApproval bool             `json:"waiting_approval"`
	Overview        *json.RawMessage `json:"overview,omitempty"`
}

func (e WorkflowRunUpdated) TypeName() string  { return "workflow_run_updated" }
func (e WorkflowRunUpdated) IsStreaming() bool { return false }
func (e WorkflowRunUpdated) Clone() Event {
	e.NodeID = clonePointer(e.NodeID)
	e.Node = cloneRawPointer(e.Node)
	e.Overview = cloneRawPointer(e.Overview)
	return e
}
func (e WorkflowRunUpdated) MarshalJSON() ([]byte, error) {
	type payload WorkflowRunUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// SkillEvalUpdated matches Event::SkillEvalUpdated.
type SkillEvalUpdated struct {
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
	Status      string `json:"status"`
}

func (e SkillEvalUpdated) TypeName() string  { return "skill_eval_updated" }
func (e SkillEvalUpdated) IsStreaming() bool { return false }
func (e SkillEvalUpdated) Clone() Event {
	return e
}
func (e SkillEvalUpdated) MarshalJSON() ([]byte, error) {
	type payload SkillEvalUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// SkillReviewUpdated matches Event::SkillReviewUpdated.
type SkillReviewUpdated struct {
	WorkspaceID string `json:"workspace_id"`
	ReviewID    string `json:"review_id"`
	Status      string `json:"status"`
}

func (e SkillReviewUpdated) TypeName() string  { return "skill_review_updated" }
func (e SkillReviewUpdated) IsStreaming() bool { return false }
func (e SkillReviewUpdated) Clone() Event {
	return e
}
func (e SkillReviewUpdated) MarshalJSON() ([]byte, error) {
	type payload SkillReviewUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// InsightReady matches Event::InsightReady.
type InsightReady struct {
	Period    string  `json:"period"`
	SessionID *string `json:"session_id,omitempty"`
}

func (e InsightReady) TypeName() string  { return "insight_ready" }
func (e InsightReady) IsStreaming() bool { return false }
func (e InsightReady) Clone() Event {
	e.SessionID = clonePointer(e.SessionID)
	return e
}
func (e InsightReady) MarshalJSON() ([]byte, error) {
	type payload InsightReady
	return marshalTagged(e.TypeName(), payload(e))
}

// BudgetExceeded matches Event::BudgetExceeded.
type BudgetExceeded struct {
	WorkspaceID string  `json:"workspace_id"`
	Provider    string  `json:"provider"`
	SpendUSD    Float64 `json:"spend_usd"`
	CapUSD      Float64 `json:"cap_usd"`
	Direction   string  `json:"direction"`
}

func (e BudgetExceeded) TypeName() string  { return "budget_exceeded" }
func (e BudgetExceeded) IsStreaming() bool { return false }
func (e BudgetExceeded) Clone() Event {
	return e
}
func (e BudgetExceeded) MarshalJSON() ([]byte, error) {
	type payload BudgetExceeded
	return marshalTagged(e.TypeName(), payload(e))
}

// CanvasUpdated matches Event::CanvasUpdated.
type CanvasUpdated struct {
	WorkspaceID string          `json:"workspace_id"`
	SceneID     string          `json:"scene_id"`
	Doc         json.RawMessage `json:"doc"`
}

func (e CanvasUpdated) TypeName() string  { return "canvas_updated" }
func (e CanvasUpdated) IsStreaming() bool { return false }
func (e CanvasUpdated) Clone() Event {
	e.Doc = cloneRaw(e.Doc)
	return e
}
func (e CanvasUpdated) MarshalJSON() ([]byte, error) {
	type payload CanvasUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// CanvasSessionStarted matches Event::CanvasSessionStarted.
type CanvasSessionStarted struct {
	WorkspaceID string `json:"workspace_id"`
	SceneID     string `json:"scene_id"`
	SessionID   string `json:"session_id"`
}

func (e CanvasSessionStarted) TypeName() string  { return "canvas_session_started" }
func (e CanvasSessionStarted) IsStreaming() bool { return false }
func (e CanvasSessionStarted) Clone() Event {
	return e
}
func (e CanvasSessionStarted) MarshalJSON() ([]byte, error) {
	type payload CanvasSessionStarted
	return marshalTagged(e.TypeName(), payload(e))
}

// MockupUpdated matches Event::MockupUpdated.
type MockupUpdated struct {
	WorkspaceID  string  `json:"workspace_id"`
	StoryID      string  `json:"story_id"`
	AttachmentID string  `json:"attachment_id"`
	Format       string  `json:"format"`
	Content      *string `json:"content"`
}

func (e MockupUpdated) TypeName() string  { return "mockup_updated" }
func (e MockupUpdated) IsStreaming() bool { return false }
func (e MockupUpdated) Clone() Event {
	e.Content = clonePointer(e.Content)
	return e
}
func (e MockupUpdated) MarshalJSON() ([]byte, error) {
	type payload MockupUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// DesignArtifactUpdated matches Event::DesignArtifactUpdated.
type DesignArtifactUpdated struct {
	WorkspaceID string  `json:"workspace_id"`
	ArtifactID  string  `json:"artifact_id"`
	Format      string  `json:"format"`
	Change      string  `json:"change"`
	VersionID   *string `json:"version_id"`
	Content     *string `json:"content"`
}

func (e DesignArtifactUpdated) TypeName() string  { return "design_artifact_updated" }
func (e DesignArtifactUpdated) IsStreaming() bool { return false }
func (e DesignArtifactUpdated) Clone() Event {
	e.VersionID = clonePointer(e.VersionID)
	e.Content = clonePointer(e.Content)
	return e
}
func (e DesignArtifactUpdated) MarshalJSON() ([]byte, error) {
	type payload DesignArtifactUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// DesignLinkUpdated matches Event::DesignLinkUpdated.
type DesignLinkUpdated struct {
	WorkspaceID      string  `json:"workspace_id"`
	ArtifactID       string  `json:"artifact_id"`
	LinkID           *string `json:"link_id"`
	TargetArtifactID *string `json:"target_artifact_id"`
	TargetVersionID  *string `json:"target_version_id"`
	Reason           string  `json:"reason"`
}

func (e DesignLinkUpdated) TypeName() string  { return "design_link_updated" }
func (e DesignLinkUpdated) IsStreaming() bool { return false }
func (e DesignLinkUpdated) Clone() Event {
	e.LinkID = clonePointer(e.LinkID)
	e.TargetArtifactID = clonePointer(e.TargetArtifactID)
	e.TargetVersionID = clonePointer(e.TargetVersionID)
	return e
}
func (e DesignLinkUpdated) MarshalJSON() ([]byte, error) {
	type payload DesignLinkUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// DesignLearningUpdate matches Event::DesignLearningUpdate.
type DesignLearningUpdate struct {
	WorkspaceID string  `json:"workspace_id"`
	Kind        string  `json:"kind"`
	SignalID    *string `json:"signal_id"`
	ArtifactID  *string `json:"artifact_id"`
}

func (e DesignLearningUpdate) TypeName() string  { return "design_learning_update" }
func (e DesignLearningUpdate) IsStreaming() bool { return false }
func (e DesignLearningUpdate) Clone() Event {
	e.SignalID = clonePointer(e.SignalID)
	e.ArtifactID = clonePointer(e.ArtifactID)
	return e
}
func (e DesignLearningUpdate) MarshalJSON() ([]byte, error) {
	type payload DesignLearningUpdate
	return marshalTagged(e.TypeName(), payload(e))
}

// DesignAssistUpdated matches Event::DesignAssistUpdated.
type DesignAssistUpdated struct {
	WorkspaceID string  `json:"workspace_id"`
	ArtifactID  string  `json:"artifact_id"`
	TurnID      string  `json:"turn_id"`
	Status      string  `json:"status"`
	Mode        string  `json:"mode"`
	Branch      string  `json:"branch"`
	SessionID   *string `json:"session_id"`
	VersionID   *string `json:"version_id"`
	Error       *string `json:"error"`
}

func (e DesignAssistUpdated) TypeName() string  { return "design_assist_updated" }
func (e DesignAssistUpdated) IsStreaming() bool { return false }
func (e DesignAssistUpdated) Clone() Event {
	e.SessionID = clonePointer(e.SessionID)
	e.VersionID = clonePointer(e.VersionID)
	e.Error = clonePointer(e.Error)
	return e
}
func (e DesignAssistUpdated) MarshalJSON() ([]byte, error) {
	type payload DesignAssistUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// DesignVariantsReady matches Event::DesignVariantsReady.
type DesignVariantsReady struct {
	WorkspaceID   string       `json:"workspace_id"`
	ArtifactID    string       `json:"artifact_id"`
	RunID         string       `json:"run_id"`
	BaseVersionID *string      `json:"base_version_id"`
	VersionIDs    List[string] `json:"version_ids"`
	Failed        uint64       `json:"failed"`
}

func (e DesignVariantsReady) TypeName() string  { return "design_variants_ready" }
func (e DesignVariantsReady) IsStreaming() bool { return false }
func (e DesignVariantsReady) Clone() Event {
	e.BaseVersionID = clonePointer(e.BaseVersionID)
	e.VersionIDs = cloneList(e.VersionIDs, func(value string) string { return value })
	return e
}
func (e DesignVariantsReady) MarshalJSON() ([]byte, error) {
	type payload DesignVariantsReady
	return marshalTagged(e.TypeName(), payload(e))
}

// MockupSessionStarted matches Event::MockupSessionStarted.
type MockupSessionStarted struct {
	WorkspaceID  string `json:"workspace_id"`
	StoryID      string `json:"story_id"`
	AttachmentID string `json:"attachment_id"`
	SessionID    string `json:"session_id"`
}

func (e MockupSessionStarted) TypeName() string  { return "mockup_session_started" }
func (e MockupSessionStarted) IsStreaming() bool { return false }
func (e MockupSessionStarted) Clone() Event {
	return e
}
func (e MockupSessionStarted) MarshalJSON() ([]byte, error) {
	type payload MockupSessionStarted
	return marshalTagged(e.TypeName(), payload(e))
}

// DbAssistSessionStarted matches Event::DbAssistSessionStarted.
type DbAssistSessionStarted struct {
	WorkspaceID     string `json:"workspace_id"`
	ConnectionID    string `json:"connection_id"`
	AssistID        string `json:"assist_id"`
	SessionID       string `json:"session_id"`
	ClientRequestID string `json:"client_request_id,omitempty"`
}

func (e DbAssistSessionStarted) TypeName() string  { return "db_assist_session_started" }
func (e DbAssistSessionStarted) IsStreaming() bool { return false }
func (e DbAssistSessionStarted) Clone() Event {
	return e
}
func (e DbAssistSessionStarted) MarshalJSON() ([]byte, error) {
	type payload DbAssistSessionStarted
	return marshalTagged(e.TypeName(), payload(e))
}

// DbAssistUpdated matches Event::DbAssistUpdated.
type DbAssistUpdated struct {
	WorkspaceID     string `json:"workspace_id"`
	ConnectionID    string `json:"connection_id"`
	AssistID        string `json:"assist_id"`
	SQL             string `json:"sql"`
	Note            string `json:"note"`
	ClientRequestID string `json:"client_request_id,omitempty"`
}

func (e DbAssistUpdated) TypeName() string  { return "db_assist_updated" }
func (e DbAssistUpdated) IsStreaming() bool { return false }
func (e DbAssistUpdated) Clone() Event {
	return e
}
func (e DbAssistUpdated) MarshalJSON() ([]byte, error) {
	type payload DbAssistUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// WorkGraphUpdated matches Event::WorkGraphUpdated.
type WorkGraphUpdated struct {
	WorkspaceID string `json:"workspace_id"`
	ItemID      string `json:"item_id"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
}

func (e WorkGraphUpdated) TypeName() string  { return "work_graph_updated" }
func (e WorkGraphUpdated) IsStreaming() bool { return false }
func (e WorkGraphUpdated) Clone() Event {
	return e
}
func (e WorkGraphUpdated) MarshalJSON() ([]byte, error) {
	type payload WorkGraphUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// FindingUpdated matches Event::FindingUpdated.
type FindingUpdated struct {
	WorkspaceID string `json:"workspace_id"`
	ReviewID    string `json:"review_id"`
	FindingID   string `json:"finding_id"`
	Status      string `json:"status"`
}

func (e FindingUpdated) TypeName() string  { return "finding_updated" }
func (e FindingUpdated) IsStreaming() bool { return false }
func (e FindingUpdated) Clone() Event {
	return e
}
func (e FindingUpdated) MarshalJSON() ([]byte, error) {
	type payload FindingUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// FindingActionStarted matches Event::FindingActionStarted.
type FindingActionStarted struct {
	WorkspaceID string  `json:"workspace_id"`
	ReviewID    string  `json:"review_id"`
	FindingID   string  `json:"finding_id"`
	Action      string  `json:"action"`
	SessionID   *string `json:"session_id,omitempty"`
}

func (e FindingActionStarted) TypeName() string  { return "finding_action_started" }
func (e FindingActionStarted) IsStreaming() bool { return false }
func (e FindingActionStarted) Clone() Event {
	e.SessionID = clonePointer(e.SessionID)
	return e
}
func (e FindingActionStarted) MarshalJSON() ([]byte, error) {
	type payload FindingActionStarted
	return marshalTagged(e.TypeName(), payload(e))
}

// ProofPackExported matches Event::ProofPackExported.
type ProofPackExported struct {
	WorkspaceID string `json:"workspace_id"`
	ReviewID    string `json:"review_id"`
	ProofPackID string `json:"proof_pack_id"`
}

func (e ProofPackExported) TypeName() string  { return "proof_pack_exported" }
func (e ProofPackExported) IsStreaming() bool { return false }
func (e ProofPackExported) Clone() Event {
	return e
}
func (e ProofPackExported) MarshalJSON() ([]byte, error) {
	type payload ProofPackExported
	return marshalTagged(e.TypeName(), payload(e))
}

// ProofPackUpdated matches Event::ProofPackUpdated.
type ProofPackUpdated struct {
	WorkspaceID   string        `json:"workspace_id"`
	ProofPackID   string        `json:"proof_pack_id"`
	WorkItemKind  string        `json:"work_item_kind"`
	WorkItemID    string        `json:"work_item_id"`
	Status        string        `json:"status"`
	RiskScore     uint8         `json:"risk_score"`
	DoneScore     uint8         `json:"done_score"`
	Badges        *List[string] `json:"badges,omitempty"`
	ArtifactCount *uint32       `json:"artifact_count,omitempty"`
}

func (e ProofPackUpdated) TypeName() string  { return "proof_pack_updated" }
func (e ProofPackUpdated) IsStreaming() bool { return false }
func (e ProofPackUpdated) Clone() Event {
	e.Badges = cloneListPointer(e.Badges, func(value string) string { return value })
	e.ArtifactCount = clonePointer(e.ArtifactCount)
	return e
}
func (e ProofPackUpdated) MarshalJSON() ([]byte, error) {
	type payload ProofPackUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// ScheduledTaskRunUpdated matches Event::ScheduledTaskRunUpdated.
type ScheduledTaskRunUpdated struct {
	WorkspaceID string `json:"workspace_id"`
	TaskID      string `json:"task_id"`
	RunID       string `json:"run_id"`
	Status      string `json:"status"`
}

func (e ScheduledTaskRunUpdated) TypeName() string  { return "scheduled_task_run_updated" }
func (e ScheduledTaskRunUpdated) IsStreaming() bool { return false }
func (e ScheduledTaskRunUpdated) Clone() Event {
	return e
}
func (e ScheduledTaskRunUpdated) MarshalJSON() ([]byte, error) {
	type payload ScheduledTaskRunUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// PersonalAgentRunUpdated matches Event::PersonalAgentRunUpdated.
type PersonalAgentRunUpdated struct {
	WorkspaceID string `json:"workspace_id"`
	AgentID     string `json:"agent_id"`
	RunID       string `json:"run_id"`
	Status      string `json:"status"`
}

func (e PersonalAgentRunUpdated) TypeName() string  { return "personal_agent_run_updated" }
func (e PersonalAgentRunUpdated) IsStreaming() bool { return false }
func (e PersonalAgentRunUpdated) Clone() Event {
	return e
}
func (e PersonalAgentRunUpdated) MarshalJSON() ([]byte, error) {
	type payload PersonalAgentRunUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// PersonalAgentActivity matches Event::PersonalAgentActivity.
type PersonalAgentActivity struct {
	WorkspaceID string `json:"workspace_id"`
	AgentID     string `json:"agent_id"`
	Kind        string `json:"kind"`
}

func (e PersonalAgentActivity) TypeName() string  { return "personal_agent_activity" }
func (e PersonalAgentActivity) IsStreaming() bool { return false }
func (e PersonalAgentActivity) Clone() Event {
	return e
}
func (e PersonalAgentActivity) MarshalJSON() ([]byte, error) {
	type payload PersonalAgentActivity
	return marshalTagged(e.TypeName(), payload(e))
}

// AgentRoomMessage matches Event::AgentRoomMessage.
type AgentRoomMessage struct {
	WorkspaceID string `json:"workspace_id"`
	RoomID      string `json:"room_id"`
	MessageID   string `json:"message_id"`
	AuthorKind  string `json:"author_kind"`
	AuthorID    string `json:"author_id"`
	Text        string `json:"text"`
	CreatedAt   string `json:"created_at"`
}

func (e AgentRoomMessage) TypeName() string  { return "agent_room_message" }
func (e AgentRoomMessage) IsStreaming() bool { return false }
func (e AgentRoomMessage) Clone() Event {
	return e
}
func (e AgentRoomMessage) MarshalJSON() ([]byte, error) {
	type payload AgentRoomMessage
	return marshalTagged(e.TypeName(), payload(e))
}

// OttoRunUpdated matches Event::OttoRunUpdated.
type OttoRunUpdated struct {
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
	Status      string `json:"status"`
}

func (e OttoRunUpdated) TypeName() string  { return "otto_run_updated" }
func (e OttoRunUpdated) IsStreaming() bool { return false }
func (e OttoRunUpdated) Clone() Event {
	return e
}
func (e OttoRunUpdated) MarshalJSON() ([]byte, error) {
	type payload OttoRunUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// CanvasRefsChanged matches Event::CanvasRefsChanged.
type CanvasRefsChanged struct {
	WorkspaceID string `json:"workspace_id"`
	SessionID   string `json:"session_id"`
}

func (e CanvasRefsChanged) TypeName() string  { return "canvas_refs_changed" }
func (e CanvasRefsChanged) IsStreaming() bool { return false }
func (e CanvasRefsChanged) Clone() Event {
	return e
}
func (e CanvasRefsChanged) MarshalJSON() ([]byte, error) {
	type payload CanvasRefsChanged
	return marshalTagged(e.TypeName(), payload(e))
}

// RepoStatusChanged matches Event::RepoStatusChanged.
type RepoStatusChanged struct {
	WorkspaceID string        `json:"workspace_id"`
	RepoID      string        `json:"repo_id"`
	Paths       *List[string] `json:"paths,omitempty"`
}

func (e RepoStatusChanged) TypeName() string  { return "repo_status_changed" }
func (e RepoStatusChanged) IsStreaming() bool { return false }
func (e RepoStatusChanged) Clone() Event {
	e.Paths = cloneListPointer(e.Paths, func(value string) string { return value })
	return e
}
func (e RepoStatusChanged) MarshalJSON() ([]byte, error) {
	type payload RepoStatusChanged
	return marshalTagged(e.TypeName(), payload(e))
}

// BrowserTabUpdated matches Event::BrowserTabUpdated.
type BrowserTabUpdated struct {
	WorkspaceID string          `json:"workspace_id"`
	Tab         json.RawMessage `json:"tab"`
}

func (e BrowserTabUpdated) TypeName() string  { return "browser_tab_updated" }
func (e BrowserTabUpdated) IsStreaming() bool { return false }
func (e BrowserTabUpdated) Clone() Event {
	e.Tab = cloneRaw(e.Tab)
	return e
}
func (e BrowserTabUpdated) MarshalJSON() ([]byte, error) {
	type payload BrowserTabUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// BrowserAnnotationAdded matches Event::BrowserAnnotationAdded.
type BrowserAnnotationAdded struct {
	WorkspaceID string          `json:"workspace_id"`
	Annotation  json.RawMessage `json:"annotation"`
}

func (e BrowserAnnotationAdded) TypeName() string  { return "browser_annotation_added" }
func (e BrowserAnnotationAdded) IsStreaming() bool { return false }
func (e BrowserAnnotationAdded) Clone() Event {
	e.Annotation = cloneRaw(e.Annotation)
	return e
}
func (e BrowserAnnotationAdded) MarshalJSON() ([]byte, error) {
	type payload BrowserAnnotationAdded
	return marshalTagged(e.TypeName(), payload(e))
}

// BrowserLiveSessionUpdated matches Event::BrowserLiveSessionUpdated.
type BrowserLiveSessionUpdated struct {
	WorkspaceID string `json:"workspace_id"`
	TabID       string `json:"tab_id"`
	OwnerID     string `json:"owner_id"`
	State       string `json:"state"`
}

func (e BrowserLiveSessionUpdated) TypeName() string  { return "browser_live_session_updated" }
func (e BrowserLiveSessionUpdated) IsStreaming() bool { return false }
func (e BrowserLiveSessionUpdated) Clone() Event {
	return e
}
func (e BrowserLiveSessionUpdated) MarshalJSON() ([]byte, error) {
	type payload BrowserLiveSessionUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// BrowserEngineInstallUpdated matches Event::BrowserEngineInstallUpdated.
type BrowserEngineInstallUpdated struct {
	Build         string  `json:"build"`
	Version       string  `json:"version"`
	State         string  `json:"state"`
	ReceivedBytes uint64  `json:"received_bytes"`
	TotalBytes    *uint64 `json:"total_bytes"`
	Error         *string `json:"error"`
}

func (e BrowserEngineInstallUpdated) TypeName() string  { return "browser_engine_install_updated" }
func (e BrowserEngineInstallUpdated) IsStreaming() bool { return false }
func (e BrowserEngineInstallUpdated) Clone() Event {
	e.TotalBytes = clonePointer(e.TotalBytes)
	e.Error = clonePointer(e.Error)
	return e
}
func (e BrowserEngineInstallUpdated) MarshalJSON() ([]byte, error) {
	type payload BrowserEngineInstallUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// AwsAccountUpdated matches Event::AwsAccountUpdated.
type AwsAccountUpdated struct {
	AccountID string `json:"account_id"`
	Deleted   bool   `json:"deleted"`
}

func (e AwsAccountUpdated) TypeName() string  { return "aws_account_updated" }
func (e AwsAccountUpdated) IsStreaming() bool { return false }
func (e AwsAccountUpdated) Clone() Event {
	return e
}
func (e AwsAccountUpdated) MarshalJSON() ([]byte, error) {
	type payload AwsAccountUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// AwsInstallUpdated matches Event::AwsInstallUpdated.
type AwsInstallUpdated struct {
	Tool  string `json:"tool"`
	State string `json:"state"`
}

func (e AwsInstallUpdated) TypeName() string  { return "aws_install_updated" }
func (e AwsInstallUpdated) IsStreaming() bool { return false }
func (e AwsInstallUpdated) Clone() Event {
	return e
}
func (e AwsInstallUpdated) MarshalJSON() ([]byte, error) {
	type payload AwsInstallUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// K8sClusterUpdated matches Event::K8sClusterUpdated.
type K8sClusterUpdated struct {
	ClusterID string `json:"cluster_id"`
	Deleted   bool   `json:"deleted"`
}

func (e K8sClusterUpdated) TypeName() string  { return "k8s_cluster_updated" }
func (e K8sClusterUpdated) IsStreaming() bool { return false }
func (e K8sClusterUpdated) Clone() Event {
	return e
}
func (e K8sClusterUpdated) MarshalJSON() ([]byte, error) {
	type payload K8sClusterUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// K8sInstallUpdated matches Event::K8sInstallUpdated.
type K8sInstallUpdated struct {
	Tool  string `json:"tool"`
	State string `json:"state"`
}

func (e K8sInstallUpdated) TypeName() string  { return "k8s_install_updated" }
func (e K8sInstallUpdated) IsStreaming() bool { return false }
func (e K8sInstallUpdated) Clone() Event {
	return e
}
func (e K8sInstallUpdated) MarshalJSON() ([]byte, error) {
	type payload K8sInstallUpdated
	return marshalTagged(e.TypeName(), payload(e))
}

// ArtifactAdded matches Event::ArtifactAdded.
type ArtifactAdded struct {
	WorkspaceID string          `json:"workspace_id"`
	SessionID   string          `json:"session_id"`
	Artifact    json.RawMessage `json:"artifact"`
}

func (e ArtifactAdded) TypeName() string  { return "artifact_added" }
func (e ArtifactAdded) IsStreaming() bool { return false }
func (e ArtifactAdded) Clone() Event {
	e.Artifact = cloneRaw(e.Artifact)
	return e
}
func (e ArtifactAdded) MarshalJSON() ([]byte, error) {
	type payload ArtifactAdded
	return marshalTagged(e.TypeName(), payload(e))
}

// HistoryIndexProgress matches Event::HistoryIndexProgress.
type HistoryIndexProgress struct {
	WorkspaceID string `json:"workspace_id"`
	Scanned     uint64 `json:"scanned"`
	Total       uint64 `json:"total"`
	Done        bool   `json:"done"`
}

func (e HistoryIndexProgress) TypeName() string  { return "history_index_progress" }
func (e HistoryIndexProgress) IsStreaming() bool { return false }
func (e HistoryIndexProgress) Clone() Event {
	return e
}
func (e HistoryIndexProgress) MarshalJSON() ([]byte, error) {
	type payload HistoryIndexProgress
	return marshalTagged(e.TypeName(), payload(e))
}

// K8sMonitorCycle matches Event::K8sMonitorCycle.
type K8sMonitorCycle struct {
	ClusterID   string `json:"cluster_id"`
	Ok          bool   `json:"ok"`
	PodsScraped uint32 `json:"pods_scraped"`
	PodsFailed  uint32 `json:"pods_failed"`
	CycleMs     uint64 `json:"cycle_ms"`
}

func (e K8sMonitorCycle) TypeName() string  { return "k8s_monitor_cycle" }
func (e K8sMonitorCycle) IsStreaming() bool { return false }
func (e K8sMonitorCycle) Clone() Event {
	return e
}
func (e K8sMonitorCycle) MarshalJSON() ([]byte, error) {
	type payload K8sMonitorCycle
	return marshalTagged(e.TypeName(), payload(e))
}

// AssistantTurn matches Event::AssistantTurn.
type AssistantTurn struct {
	UserID   string           `json:"user_id"`
	ThreadID string           `json:"thread_id"`
	Turn     json.RawMessage  `json:"turn"`
	Thread   *json.RawMessage `json:"thread"`
}

func (e AssistantTurn) TypeName() string  { return "assistant_turn" }
func (e AssistantTurn) IsStreaming() bool { return false }
func (e AssistantTurn) Clone() Event {
	e.Turn = cloneRaw(e.Turn)
	e.Thread = cloneRawPointer(e.Thread)
	return e
}
func (e AssistantTurn) MarshalJSON() ([]byte, error) {
	type payload AssistantTurn
	return marshalTagged(e.TypeName(), payload(e))
}

// AssistantTaskUpdate matches Event::AssistantTaskUpdate.
type AssistantTaskUpdate struct {
	UserID string          `json:"user_id"`
	Task   json.RawMessage `json:"task"`
}

func (e AssistantTaskUpdate) TypeName() string  { return "assistant_task_update" }
func (e AssistantTaskUpdate) IsStreaming() bool { return false }
func (e AssistantTaskUpdate) Clone() Event {
	e.Task = cloneRaw(e.Task)
	return e
}
func (e AssistantTaskUpdate) MarshalJSON() ([]byte, error) {
	type payload AssistantTaskUpdate
	return marshalTagged(e.TypeName(), payload(e))
}

// AssistantNeedsYou matches Event::AssistantNeedsYou.
type AssistantNeedsYou struct {
	UserID    string          `json:"user_id"`
	Task      json.RawMessage `json:"task"`
	OpenCount int64           `json:"open_count"`
}

func (e AssistantNeedsYou) TypeName() string  { return "assistant_needs_you" }
func (e AssistantNeedsYou) IsStreaming() bool { return false }
func (e AssistantNeedsYou) Clone() Event {
	e.Task = cloneRaw(e.Task)
	return e
}
func (e AssistantNeedsYou) MarshalJSON() ([]byte, error) {
	type payload AssistantNeedsYou
	return marshalTagged(e.TypeName(), payload(e))
}

// AssistantLimit matches Event::AssistantLimit.
type AssistantLimit struct {
	UserID       string           `json:"user_id"`
	ThreadID     *string          `json:"thread_id"`
	Limit        json.RawMessage  `json:"limit"`
	Suggestion   *json.RawMessage `json:"suggestion"`
	TaskID       *string          `json:"task_id"`
	AutoSwitched bool             `json:"auto_switched"`
}

func (e AssistantLimit) TypeName() string  { return "assistant_limit" }
func (e AssistantLimit) IsStreaming() bool { return false }
func (e AssistantLimit) Clone() Event {
	e.ThreadID = clonePointer(e.ThreadID)
	e.Limit = cloneRaw(e.Limit)
	e.Suggestion = cloneRawPointer(e.Suggestion)
	e.TaskID = clonePointer(e.TaskID)
	return e
}
func (e AssistantLimit) MarshalJSON() ([]byte, error) {
	type payload AssistantLimit
	return marshalTagged(e.TypeName(), payload(e))
}

// UiControlRequested matches Event::UiControlRequested.
type UiControlRequested struct {
	UserID       string `json:"user_id"`
	WorkspaceID  string `json:"workspace_id"`
	SessionID    string `json:"session_id"`
	SessionTitle string `json:"session_title"`
	Module       string `json:"module"`
	Command      string `json:"command"`
}

func (e UiControlRequested) TypeName() string  { return "ui_control_requested" }
func (e UiControlRequested) IsStreaming() bool { return false }
func (e UiControlRequested) Clone() Event {
	return e
}
func (e UiControlRequested) MarshalJSON() ([]byte, error) {
	type payload UiControlRequested
	return marshalTagged(e.TypeName(), payload(e))
}

// McpApprovalChanged matches Event::McpApprovalChanged.
type McpApprovalChanged struct {
	ApprovalID  *string `json:"approval_id,omitempty"`
	WorkspaceID *string `json:"workspace_id,omitempty"`
	Status      string  `json:"status"`
}

func (e McpApprovalChanged) TypeName() string  { return "mcp_approval_changed" }
func (e McpApprovalChanged) IsStreaming() bool { return false }
func (e McpApprovalChanged) Clone() Event {
	e.ApprovalID = clonePointer(e.ApprovalID)
	e.WorkspaceID = clonePointer(e.WorkspaceID)
	return e
}
func (e McpApprovalChanged) MarshalJSON() ([]byte, error) {
	type payload McpApprovalChanged
	return marshalTagged(e.TypeName(), payload(e))
}

// ResourceAccessChanged matches Event::ResourceAccessChanged.
type ResourceAccessChanged struct {
	Kind       *string `json:"kind,omitempty"`
	ResourceID *string `json:"resource_id,omitempty"`
}

func (e ResourceAccessChanged) TypeName() string  { return "resource_access_changed" }
func (e ResourceAccessChanged) IsStreaming() bool { return false }
func (e ResourceAccessChanged) Clone() Event {
	e.Kind = clonePointer(e.Kind)
	e.ResourceID = clonePointer(e.ResourceID)
	return e
}
func (e ResourceAccessChanged) MarshalJSON() ([]byte, error) {
	type payload ResourceAccessChanged
	return marshalTagged(e.TypeName(), payload(e))
}

// NotificationsChanged matches Event::NotificationsChanged.
type NotificationsChanged struct {
	UserID string `json:"user_id"`
}

func (e NotificationsChanged) TypeName() string  { return "notifications_changed" }
func (e NotificationsChanged) IsStreaming() bool { return false }
func (e NotificationsChanged) Clone() Event {
	return e
}
func (e NotificationsChanged) MarshalJSON() ([]byte, error) {
	type payload NotificationsChanged
	return marshalTagged(e.TypeName(), payload(e))
}

// WorkbenchDocChanged matches Event::WorkbenchDocChanged.
type WorkbenchDocChanged struct {
	WorkspaceID string  `json:"workspace_id"`
	UserID      string  `json:"user_id"`
	DocID       string  `json:"doc_id"`
	Scope       string  `json:"scope"`
	Action      string  `json:"action"`
	Rev         int64   `json:"rev"`
	ContentHash string  `json:"content_hash"`
	UpdatedAt   string  `json:"updated_at"`
	ClientID    *string `json:"client_id,omitempty"`
}

func (e WorkbenchDocChanged) TypeName() string  { return "workbench_doc_changed" }
func (e WorkbenchDocChanged) IsStreaming() bool { return false }
func (e WorkbenchDocChanged) Clone() Event {
	e.ClientID = clonePointer(e.ClientID)
	return e
}
func (e WorkbenchDocChanged) MarshalJSON() ([]byte, error) {
	type payload WorkbenchDocChanged
	return marshalTagged(e.TypeName(), payload(e))
}
