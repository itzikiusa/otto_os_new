package events

import "otto/internal/activitymodel"

// Aliases preserve every existing event payload name and share the domain leaf
// with actual state persistence. Timestamp fields retain Chrono identity.
type TrailSource = activitymodel.TrailSource
type TrailKind = activitymodel.TrailKind
type TrailLevel = activitymodel.TrailLevel
type TaskStatus = activitymodel.TaskStatus
type TrailRecord = activitymodel.TrailEvent
type AgentTaskRecord = activitymodel.AgentTask

const (
	TrailSourceUser      = activitymodel.TrailSourceUser
	TrailSourceAgent     = activitymodel.TrailSourceAgent
	TrailSourceOtto      = activitymodel.TrailSourceOtto
	TrailKindSession     = activitymodel.TrailKindSession
	TrailKindPrompt      = activitymodel.TrailKindPrompt
	TrailKindSkill       = activitymodel.TrailKindSkill
	TrailKindCommand     = activitymodel.TrailKindCommand
	TrailKindTool        = activitymodel.TrailKindTool
	TrailKindFile        = activitymodel.TrailKindFile
	TrailKindWeb         = activitymodel.TrailKindWeb
	TrailKindTask        = activitymodel.TrailKindTask
	TrailKindNote        = activitymodel.TrailKindNote
	TrailKindOther       = activitymodel.TrailKindOther
	TrailLevelInfo       = activitymodel.TrailLevelInfo
	TrailLevelWarn       = activitymodel.TrailLevelWarn
	TrailLevelError      = activitymodel.TrailLevelError
	TaskStatusPending    = activitymodel.TaskStatusPending
	TaskStatusInProgress = activitymodel.TaskStatusInProgress
	TaskStatusCompleted  = activitymodel.TaskStatusCompleted
	TaskStatusBlocked    = activitymodel.TaskStatusBlocked
	TaskStatusCancelled  = activitymodel.TaskStatusCancelled
)
