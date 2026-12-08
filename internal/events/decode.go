// Code generated from the source event enum serde attributes.
package events

import (
	"encoding/json"
	"fmt"
)

// DecodeEvent preserves source tagged-enum dispatch, required fields, and defaults.
func DecodeEvent(raw []byte) (Event, error) {
	fields, err := objectFields(raw)
	if err != nil {
		return nil, err
	}
	var tag string
	if err := json.Unmarshal(fields["type"], &tag); err != nil {
		return nil, fmt.Errorf("event type: %w", err)
	}
	var event Event
	switch tag {
	case "session_status":
		if err := validateFields(fields, []string{"session_id", "workspace_id", "status"}, []string{"session_id", "workspace_id", "status"}); err != nil {
			return nil, err
		}
		event = &SessionStatus{}
	case "session_created":
		if err := validateFields(fields, []string{"session"}, []string{"session"}); err != nil {
			return nil, err
		}
		event = &SessionCreated{}
	case "session_archive_changed":
		if err := validateFields(fields, []string{"session"}, []string{"session"}); err != nil {
			return nil, err
		}
		event = &SessionArchiveChanged{}
	case "session_meta_updated":
		if err := validateFields(fields, []string{"session_id", "workspace_id", "meta"}, []string{"session_id", "workspace_id"}); err != nil {
			return nil, err
		}
		event = &SessionMetaUpdated{}
	case "session_renamed":
		if err := validateFields(fields, []string{"session_id", "workspace_id", "title"}, []string{"session_id", "workspace_id", "title"}); err != nil {
			return nil, err
		}
		event = &SessionRenamed{}
	case "session_removed":
		if err := validateFields(fields, []string{"session_id", "workspace_id"}, []string{"session_id", "workspace_id"}); err != nil {
			return nil, err
		}
		event = &SessionRemoved{}
	case "session_control_changed":
		if err := validateFields(fields, []string{"session_id", "workspace_id", "epoch", "revision"}, []string{"session_id", "workspace_id", "epoch", "revision"}); err != nil {
			return nil, err
		}
		event = &SessionControlChanged{}
	case "session_attention":
		if err := validateFields(fields, []string{"session_id", "workspace_id", "reason"}, []string{"session_id", "workspace_id", "reason"}); err != nil {
			return nil, err
		}
		event = &SessionAttention{}
	case "notice":
		if err := validateFields(fields, []string{"level", "title", "body"}, []string{"level", "title", "body"}); err != nil {
			return nil, err
		}
		event = &Notice{}
	case "notification":
		if err := validateFields(fields, []string{"notice"}, []string{"notice"}); err != nil {
			return nil, err
		}
		event = &Notification{}
	case "improvement_run_started":
		if err := validateFields(fields, []string{"workspace_id", "run_id"}, []string{"workspace_id", "run_id"}); err != nil {
			return nil, err
		}
		event = &ImprovementRunStarted{}
	case "improvement_run_finished":
		if err := validateFields(fields, []string{"workspace_id", "run_id", "status", "applied", "pending"}, []string{"workspace_id", "run_id", "status", "applied", "pending"}); err != nil {
			return nil, err
		}
		event = &ImprovementRunFinished{}
	case "improvement_edit_applied":
		if err := validateFields(fields, []string{"workspace_id", "run_id", "edit_id", "target_ref"}, []string{"workspace_id", "run_id", "edit_id", "target_ref"}); err != nil {
			return nil, err
		}
		event = &ImprovementEditApplied{}
	case "improvement_approval_pending":
		if err := validateFields(fields, []string{"workspace_id", "run_id", "edit_id", "target_ref"}, []string{"workspace_id", "run_id", "edit_id", "target_ref"}); err != nil {
			return nil, err
		}
		event = &ImprovementApprovalPending{}
	case "trail_appended":
		if err := validateFields(fields, []string{"workspace_id", "session_id", "event"}, []string{"workspace_id", "session_id", "event"}); err != nil {
			return nil, err
		}
		event = &TrailAppended{}
	case "tasks_updated":
		if err := validateFields(fields, []string{"workspace_id", "session_id", "tasks"}, []string{"workspace_id", "session_id", "tasks"}); err != nil {
			return nil, err
		}
		event = &TasksUpdated{}
	case "api_history_appended":
		if err := validateFields(fields, []string{"workspace_id", "entry_id", "source"}, []string{"workspace_id", "entry_id", "source"}); err != nil {
			return nil, err
		}
		event = &ApiHistoryAppended{}
	case "api_run_progress":
		if err := validateFields(fields, []string{"workspace_id", "automation_id", "run_id", "status", "steps_done"}, []string{"workspace_id", "automation_id", "run_id", "status", "steps_done"}); err != nil {
			return nil, err
		}
		event = &ApiRunProgress{}
	case "api_client_changed":
		if err := validateFields(fields, []string{"workspace_id", "kind", "deleted"}, []string{"workspace_id", "kind", "deleted"}); err != nil {
			return nil, err
		}
		event = &ApiClientChanged{}
	case "swarm_run_updated":
		if err := validateFields(fields, []string{"workspace_id", "swarm_id", "run"}, []string{"workspace_id", "swarm_id"}); err != nil {
			return nil, err
		}
		event = &SwarmRunUpdated{}
	case "swarm_task_updated":
		if err := validateFields(fields, []string{"workspace_id", "swarm_id", "project_id", "task"}, []string{"workspace_id", "swarm_id", "project_id"}); err != nil {
			return nil, err
		}
		event = &SwarmTaskUpdated{}
	case "swarm_project_cleared":
		if err := validateFields(fields, []string{"workspace_id", "swarm_id", "project_id"}, []string{"workspace_id", "swarm_id", "project_id"}); err != nil {
			return nil, err
		}
		event = &SwarmProjectCleared{}
	case "swarm_message_posted":
		if err := validateFields(fields, []string{"workspace_id", "swarm_id", "message"}, []string{"workspace_id", "swarm_id"}); err != nil {
			return nil, err
		}
		event = &SwarmMessagePosted{}
	case "swarm_status":
		if err := validateFields(fields, []string{"workspace_id", "swarm_id", "status"}, []string{"workspace_id", "swarm_id", "status"}); err != nil {
			return nil, err
		}
		event = &SwarmStatus{}
	case "swarm_goal_updated":
		if err := validateFields(fields, []string{"workspace_id", "swarm_id", "goal"}, []string{"workspace_id", "swarm_id"}); err != nil {
			return nil, err
		}
		event = &SwarmGoalUpdated{}
	case "usage_metrics_tick":
		if err := validateFields(fields, []string{"ts"}, []string{"ts"}); err != nil {
			return nil, err
		}
		event = &UsageMetricsTick{}
	case "product_changed":
		if err := validateFields(fields, []string{"workspace_id", "story_id", "section", "status"}, []string{"workspace_id", "story_id", "section", "status"}); err != nil {
			return nil, err
		}
		event = &ProductChanged{}
	case "plan_run":
		if err := validateFields(fields, []string{"workspace_id", "story_id", "session_ids", "interactive"}, []string{"workspace_id", "story_id", "session_ids", "interactive"}); err != nil {
			return nil, err
		}
		event = &PlanRun{}
	case "review_changed":
		if err := validateFields(fields, []string{"workspace_id", "review_id", "status"}, []string{"workspace_id", "review_id", "status"}); err != nil {
			return nil, err
		}
		event = &ReviewChanged{}
	case "goal_loop_updated":
		if err := validateFields(fields, []string{"workspace_id", "loop_id", "status", "phase", "current_iteration", "progress_pct"}, []string{"workspace_id", "loop_id", "status", "phase", "current_iteration", "progress_pct"}); err != nil {
			return nil, err
		}
		event = &GoalLoopUpdated{}
	case "improvement_updated":
		if err := validateFields(fields, []string{"kind"}, []string{"kind"}); err != nil {
			return nil, err
		}
		event = &ImprovementUpdated{}
	case "workflow_run_updated":
		if err := validateFields(fields, []string{"workspace_id", "run_id", "status"}, []string{"workspace_id", "run_id", "status", "rev", "nodes_done", "nodes_total", "waiting_approval"}); err != nil {
			return nil, err
		}
		event = &WorkflowRunUpdated{}
	case "skill_eval_updated":
		if err := validateFields(fields, []string{"workspace_id", "run_id", "status"}, []string{"workspace_id", "run_id", "status"}); err != nil {
			return nil, err
		}
		event = &SkillEvalUpdated{}
	case "skill_review_updated":
		if err := validateFields(fields, []string{"workspace_id", "review_id", "status"}, []string{"workspace_id", "review_id", "status"}); err != nil {
			return nil, err
		}
		event = &SkillReviewUpdated{}
	case "insight_ready":
		if err := validateFields(fields, []string{"period"}, []string{"period"}); err != nil {
			return nil, err
		}
		event = &InsightReady{}
	case "budget_exceeded":
		if err := validateFields(fields, []string{"workspace_id", "provider", "spend_usd", "cap_usd", "direction"}, []string{"workspace_id", "provider", "spend_usd", "cap_usd", "direction"}); err != nil {
			return nil, err
		}
		event = &BudgetExceeded{}
	case "canvas_updated":
		if err := validateFields(fields, []string{"workspace_id", "scene_id", "doc"}, []string{"workspace_id", "scene_id"}); err != nil {
			return nil, err
		}
		event = &CanvasUpdated{}
	case "canvas_session_started":
		if err := validateFields(fields, []string{"workspace_id", "scene_id", "session_id"}, []string{"workspace_id", "scene_id", "session_id"}); err != nil {
			return nil, err
		}
		event = &CanvasSessionStarted{}
	case "mockup_updated":
		if err := validateFields(fields, []string{"workspace_id", "story_id", "attachment_id", "format"}, []string{"workspace_id", "story_id", "attachment_id", "format"}); err != nil {
			return nil, err
		}
		event = &MockupUpdated{}
	case "design_artifact_updated":
		if err := validateFields(fields, []string{"workspace_id", "artifact_id", "format", "change"}, []string{"workspace_id", "artifact_id", "format", "change"}); err != nil {
			return nil, err
		}
		event = &DesignArtifactUpdated{}
	case "design_link_updated":
		if err := validateFields(fields, []string{"workspace_id", "artifact_id", "reason"}, []string{"workspace_id", "artifact_id", "reason"}); err != nil {
			return nil, err
		}
		event = &DesignLinkUpdated{}
	case "design_learning_update":
		if err := validateFields(fields, []string{"workspace_id", "kind"}, []string{"workspace_id", "kind"}); err != nil {
			return nil, err
		}
		event = &DesignLearningUpdate{}
	case "design_assist_updated":
		if err := validateFields(fields, []string{"workspace_id", "artifact_id", "turn_id", "status", "mode", "branch"}, []string{"workspace_id", "artifact_id", "turn_id", "status", "mode", "branch"}); err != nil {
			return nil, err
		}
		event = &DesignAssistUpdated{}
	case "design_variants_ready":
		if err := validateFields(fields, []string{"workspace_id", "artifact_id", "run_id", "version_ids", "failed"}, []string{"workspace_id", "artifact_id", "run_id", "version_ids", "failed"}); err != nil {
			return nil, err
		}
		event = &DesignVariantsReady{}
	case "mockup_session_started":
		if err := validateFields(fields, []string{"workspace_id", "story_id", "attachment_id", "session_id"}, []string{"workspace_id", "story_id", "attachment_id", "session_id"}); err != nil {
			return nil, err
		}
		event = &MockupSessionStarted{}
	case "db_assist_session_started":
		if err := validateFields(fields, []string{"workspace_id", "connection_id", "assist_id", "session_id"}, []string{"workspace_id", "connection_id", "assist_id", "session_id"}); err != nil {
			return nil, err
		}
		event = &DbAssistSessionStarted{}
	case "db_assist_updated":
		if err := validateFields(fields, []string{"workspace_id", "connection_id", "assist_id", "sql", "note"}, []string{"workspace_id", "connection_id", "assist_id", "sql", "note"}); err != nil {
			return nil, err
		}
		event = &DbAssistUpdated{}
	case "work_graph_updated":
		if err := validateFields(fields, []string{"workspace_id", "item_id", "kind", "status"}, []string{"workspace_id", "item_id", "kind", "status"}); err != nil {
			return nil, err
		}
		event = &WorkGraphUpdated{}
	case "finding_updated":
		if err := validateFields(fields, []string{"workspace_id", "review_id", "finding_id", "status"}, []string{"workspace_id", "review_id", "finding_id", "status"}); err != nil {
			return nil, err
		}
		event = &FindingUpdated{}
	case "finding_action_started":
		if err := validateFields(fields, []string{"workspace_id", "review_id", "finding_id", "action"}, []string{"workspace_id", "review_id", "finding_id", "action"}); err != nil {
			return nil, err
		}
		event = &FindingActionStarted{}
	case "proof_pack_exported":
		if err := validateFields(fields, []string{"workspace_id", "review_id", "proof_pack_id"}, []string{"workspace_id", "review_id", "proof_pack_id"}); err != nil {
			return nil, err
		}
		event = &ProofPackExported{}
	case "proof_pack_updated":
		if err := validateFields(fields, []string{"workspace_id", "proof_pack_id", "work_item_kind", "work_item_id", "status", "risk_score"}, []string{"workspace_id", "proof_pack_id", "work_item_kind", "work_item_id", "status", "risk_score", "done_score"}); err != nil {
			return nil, err
		}
		event = &ProofPackUpdated{}
	case "scheduled_task_run_updated":
		if err := validateFields(fields, []string{"workspace_id", "task_id", "run_id", "status"}, []string{"workspace_id", "task_id", "run_id", "status"}); err != nil {
			return nil, err
		}
		event = &ScheduledTaskRunUpdated{}
	case "personal_agent_run_updated":
		if err := validateFields(fields, []string{"workspace_id", "agent_id", "run_id", "status"}, []string{"workspace_id", "agent_id", "run_id", "status"}); err != nil {
			return nil, err
		}
		event = &PersonalAgentRunUpdated{}
	case "personal_agent_activity":
		if err := validateFields(fields, []string{"workspace_id", "agent_id", "kind"}, []string{"workspace_id", "agent_id", "kind"}); err != nil {
			return nil, err
		}
		event = &PersonalAgentActivity{}
	case "agent_room_message":
		if err := validateFields(fields, []string{"workspace_id", "room_id", "message_id", "author_kind", "author_id", "text", "created_at"}, []string{"workspace_id", "room_id", "message_id", "author_kind", "author_id", "text", "created_at"}); err != nil {
			return nil, err
		}
		event = &AgentRoomMessage{}
	case "otto_run_updated":
		if err := validateFields(fields, []string{"workspace_id", "run_id", "status"}, []string{"workspace_id", "run_id", "status"}); err != nil {
			return nil, err
		}
		event = &OttoRunUpdated{}
	case "canvas_refs_changed":
		if err := validateFields(fields, []string{"workspace_id", "session_id"}, []string{"workspace_id", "session_id"}); err != nil {
			return nil, err
		}
		event = &CanvasRefsChanged{}
	case "repo_status_changed":
		if err := validateFields(fields, []string{"workspace_id", "repo_id"}, []string{"workspace_id", "repo_id"}); err != nil {
			return nil, err
		}
		event = &RepoStatusChanged{}
	case "browser_tab_updated":
		if err := validateFields(fields, []string{"workspace_id", "tab"}, []string{"workspace_id"}); err != nil {
			return nil, err
		}
		event = &BrowserTabUpdated{}
	case "browser_annotation_added":
		if err := validateFields(fields, []string{"workspace_id", "annotation"}, []string{"workspace_id"}); err != nil {
			return nil, err
		}
		event = &BrowserAnnotationAdded{}
	case "browser_live_session_updated":
		if err := validateFields(fields, []string{"workspace_id", "tab_id", "owner_id", "state"}, []string{"workspace_id", "tab_id", "owner_id", "state"}); err != nil {
			return nil, err
		}
		event = &BrowserLiveSessionUpdated{}
	case "browser_engine_install_updated":
		if err := validateFields(fields, []string{"build", "version", "state", "received_bytes"}, []string{"build", "version", "state", "received_bytes"}); err != nil {
			return nil, err
		}
		event = &BrowserEngineInstallUpdated{}
	case "aws_account_updated":
		if err := validateFields(fields, []string{"account_id", "deleted"}, []string{"account_id", "deleted"}); err != nil {
			return nil, err
		}
		event = &AwsAccountUpdated{}
	case "aws_install_updated":
		if err := validateFields(fields, []string{"tool", "state"}, []string{"tool", "state"}); err != nil {
			return nil, err
		}
		event = &AwsInstallUpdated{}
	case "k8s_cluster_updated":
		if err := validateFields(fields, []string{"cluster_id", "deleted"}, []string{"cluster_id", "deleted"}); err != nil {
			return nil, err
		}
		event = &K8sClusterUpdated{}
	case "k8s_install_updated":
		if err := validateFields(fields, []string{"tool", "state"}, []string{"tool", "state"}); err != nil {
			return nil, err
		}
		event = &K8sInstallUpdated{}
	case "transcript_appended":
		if err := validateFields(fields, []string{"workspace_id", "session_id", "cursor", "turns"}, []string{"workspace_id", "session_id", "cursor", "turns"}); err != nil {
			return nil, err
		}
		event = &TranscriptAppended{}
	case "transcript_live":
		if err := validateFields(fields, []string{"workspace_id", "session_id", "text", "input", "status"}, []string{"workspace_id", "session_id", "text", "input", "status"}); err != nil {
			return nil, err
		}
		event = &TranscriptLive{}
	case "artifact_added":
		if err := validateFields(fields, []string{"workspace_id", "session_id", "artifact"}, []string{"workspace_id", "session_id"}); err != nil {
			return nil, err
		}
		event = &ArtifactAdded{}
	case "history_index_progress":
		if err := validateFields(fields, []string{"workspace_id", "scanned", "total", "done"}, []string{"workspace_id", "scanned", "total", "done"}); err != nil {
			return nil, err
		}
		event = &HistoryIndexProgress{}
	case "k8s_monitor_cycle":
		if err := validateFields(fields, []string{"cluster_id", "ok", "pods_scraped", "pods_failed", "cycle_ms"}, []string{"cluster_id", "ok", "pods_scraped", "pods_failed", "cycle_ms"}); err != nil {
			return nil, err
		}
		event = &K8sMonitorCycle{}
	case "assistant_turn":
		if err := validateFields(fields, []string{"user_id", "thread_id", "turn"}, []string{"user_id", "thread_id"}); err != nil {
			return nil, err
		}
		event = &AssistantTurn{}
	case "assistant_task_update":
		if err := validateFields(fields, []string{"user_id", "task"}, []string{"user_id"}); err != nil {
			return nil, err
		}
		event = &AssistantTaskUpdate{}
	case "assistant_needs_you":
		if err := validateFields(fields, []string{"user_id", "task", "open_count"}, []string{"user_id", "open_count"}); err != nil {
			return nil, err
		}
		event = &AssistantNeedsYou{}
	case "assistant_limit":
		if err := validateFields(fields, []string{"user_id", "limit", "auto_switched"}, []string{"user_id", "auto_switched"}); err != nil {
			return nil, err
		}
		event = &AssistantLimit{}
	case "ui_control_requested":
		if err := validateFields(fields, []string{"user_id", "workspace_id", "session_id", "session_title", "module", "command"}, []string{"user_id", "workspace_id", "session_id", "session_title", "module", "command"}); err != nil {
			return nil, err
		}
		event = &UiControlRequested{}
	case "mcp_approval_changed":
		if err := validateFields(fields, []string{"status"}, []string{"status"}); err != nil {
			return nil, err
		}
		event = &McpApprovalChanged{}
	case "resource_access_changed":
		if err := validateFields(fields, []string{}, []string{}); err != nil {
			return nil, err
		}
		event = &ResourceAccessChanged{}
	case "notifications_changed":
		if err := validateFields(fields, []string{"user_id"}, []string{"user_id"}); err != nil {
			return nil, err
		}
		event = &NotificationsChanged{}
	case "workbench_doc_changed":
		if err := validateFields(fields, []string{"workspace_id", "user_id", "doc_id", "action", "rev", "updated_at"}, []string{"workspace_id", "user_id", "doc_id", "scope", "action", "rev", "content_hash", "updated_at"}); err != nil {
			return nil, err
		}
		event = &WorkbenchDocChanged{}
	default:
		return nil, fmt.Errorf("unknown event type %q", tag)
	}
	if err := json.Unmarshal(raw, event); err != nil {
		return nil, err
	}
	if err := validateNativeEvent(event); err != nil {
		return nil, err
	}
	return event, nil
}
