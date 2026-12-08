package runwithottorepo

type Status string

const (
	StatusQueued           Status = "queued"
	StatusResolvingSource  Status = "resolving_source"
	StatusBuildingContext  Status = "building_context"
	StatusProvisioning     Status = "provisioning"
	StatusExecuting        Status = "executing"
	StatusProving          Status = "proving"
	StatusReviewing        Status = "reviewing"
	StatusAwaitingApproval Status = "awaiting_approval"
	StatusDraftingPR       Status = "drafting_pr"
	StatusCompleted        Status = "completed"
	StatusFailed           Status = "failed"
	StatusRejected         Status = "rejected"
	StatusCancelled        Status = "cancelled"
)

func (s Status) Valid() bool {
	switch s {
	case StatusQueued, StatusResolvingSource, StatusBuildingContext, StatusProvisioning, StatusExecuting, StatusProving, StatusReviewing, StatusAwaitingApproval, StatusDraftingPR, StatusCompleted, StatusFailed, StatusRejected, StatusCancelled:
		return true
	}
	return false
}
func (s Status) NextOnSuccess() (Status, bool) {
	switch s {
	case StatusQueued:
		return StatusResolvingSource, true
	case StatusResolvingSource:
		return StatusBuildingContext, true
	case StatusBuildingContext:
		return StatusProvisioning, true
	case StatusProvisioning:
		return StatusExecuting, true
	case StatusExecuting:
		return StatusProving, true
	case StatusProving:
		return StatusReviewing, true
	case StatusReviewing:
		return StatusAwaitingApproval, true
	case StatusDraftingPR:
		return StatusCompleted, true
	}
	return "", false
}
func (s Status) Terminal() bool {
	return s == StatusCompleted || s == StatusFailed || s == StatusRejected || s == StatusCancelled
}
func (s Status) ResumableOnBoot() bool {
	switch s {
	case StatusQueued, StatusResolvingSource, StatusBuildingContext, StatusProvisioning, StatusProving, StatusDraftingPR:
		return true
	}
	return false
}

type SourceKind string

const (
	SourceJira            SourceKind = "jira"
	SourceConfluence      SourceKind = "confluence"
	SourceGithubPR        SourceKind = "github_pr"
	SourceGithubIssue     SourceKind = "github_issue"
	SourceChannel         SourceKind = "channel"
	SourceProductStory    SourceKind = "product_story"
	SourceFinding         SourceKind = "finding"
	SourceTest            SourceKind = "test"
	SourceScheduledReport SourceKind = "scheduled_report"
)

func (s SourceKind) Valid() bool {
	switch s {
	case SourceJira, SourceConfluence, SourceGithubPR, SourceGithubIssue, SourceChannel, SourceProductStory, SourceFinding, SourceTest, SourceScheduledReport:
		return true
	}
	return false
}

type Mode string

const (
	SingleAgent Mode = "single_agent"
	GoalLoop    Mode = "goal_loop"
)

func (m Mode) Valid() bool { return m == SingleAgent || m == GoalLoop }

type Origin string

const (
	OriginSlack    Origin = "slack"
	OriginTelegram Origin = "telegram"
	OriginWebhook  Origin = "webhook"
	OriginUI       Origin = "ui"
	OriginMCP      Origin = "mcp"
	OriginAPI      Origin = "api"
)

func (o Origin) Valid() bool {
	switch o {
	case OriginSlack, OriginTelegram, OriginWebhook, OriginUI, OriginMCP, OriginAPI:
		return true
	}
	return false
}

type OpenPRBlock string

const (
	NotApproved    OpenPRBlock = "run is not approved"
	ProofNotPassed OpenPRBlock = "proof pack is not passed/waived — cannot open a PR"
	NoDraft        OpenPRBlock = "run has no PR draft"
	NoRepo         OpenPRBlock = "run has no repo"
)

func OpenPRBlockReason(approval, proof *string, hasDraft, hasRepo bool) OpenPRBlock {
	if approval == nil || *approval != "approved" {
		return NotApproved
	}
	if proof == nil || (*proof != "passed" && *proof != "waived") {
		return ProofNotPassed
	}
	if !hasDraft {
		return NoDraft
	}
	if !hasRepo {
		return NoRepo
	}
	return ""
}
