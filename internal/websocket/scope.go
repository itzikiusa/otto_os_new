package websocket

import (
	"context"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
	"time"
)

type deliveryScope struct {
	kind               uint8
	workspace, session string
	owner              *string
}

const (
	scopeEveryone uint8 = iota
	scopeUser
	scopeOwner
	scopeWorkspace
	scopeSession
	scopeStructuredThread
)

// scopeOf is exhaustive for the source Event enum; foreign Go variants fail closed.
func scopeOf(event events.Event) (deliveryScope, bool) {
	switch e := event.(type) {
	case events.AgentRuntimeEvent:
		return deliveryScope{kind: scopeStructuredThread, workspace: e.WorkspaceID, session: e.SessionID, owner: &e.OwnerID}, true
	case events.SessionStatus:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	case events.SessionCreated:
		return deliveryScope{kind: scopeSession, workspace: e.Session.WorkspaceID, session: e.Session.ID, owner: &e.Session.CreatedBy}, true
	case events.SessionArchiveChanged:
		return deliveryScope{kind: scopeSession, workspace: e.Session.WorkspaceID, session: e.Session.ID, owner: &e.Session.CreatedBy}, true
	case events.SessionMetaUpdated:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	case events.SessionRenamed:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	case events.SessionRemoved:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	case events.SessionControlChanged:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	case events.SessionAttention:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	case events.Notification:
		return deliveryScope{kind: scopeUser, owner: e.UserID}, true
	case events.ImprovementRunStarted:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.ImprovementRunFinished:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.ImprovementEditApplied:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.ImprovementApprovalPending:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.TrailAppended:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	case events.TasksUpdated:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	case events.ApiHistoryAppended:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.ApiRunProgress:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.ApiClientChanged:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.SwarmRunUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.SwarmTaskUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.SwarmProjectCleared:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.SwarmMessagePosted:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.SwarmStatus:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.SwarmGoalUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.UsageMetricsTick:
		return deliveryScope{kind: scopeEveryone}, true
	case events.ProductChanged:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.PlanRun:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.ReviewChanged:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.GoalLoopUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.ImprovementUpdated:
		return deliveryScope{kind: scopeEveryone}, true
	case events.WorkflowRunUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.SkillEvalUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.SkillReviewUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.InsightReady:
		return deliveryScope{kind: scopeEveryone}, true
	case events.BudgetExceeded:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.CanvasUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.CanvasSessionStarted:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.MockupUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.DesignArtifactUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.DesignLinkUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.DesignLearningUpdate:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.DesignAssistUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.DesignVariantsReady:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.MockupSessionStarted:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.DbAssistSessionStarted:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.DbAssistUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.WorkGraphUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.FindingUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.FindingActionStarted:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.ProofPackExported:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.ProofPackUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.ScheduledTaskRunUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.PersonalAgentRunUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.PersonalAgentActivity:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.AgentRoomMessage:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.OttoRunUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.CanvasRefsChanged:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.RepoStatusChanged:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.BrowserTabUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.BrowserAnnotationAdded:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.BrowserLiveSessionUpdated:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.BrowserEngineInstallUpdated:
		return deliveryScope{kind: scopeEveryone}, true
	case events.AwsAccountUpdated:
		return deliveryScope{kind: scopeEveryone}, true
	case events.AwsInstallUpdated:
		return deliveryScope{kind: scopeEveryone}, true
	case events.K8sClusterUpdated:
		return deliveryScope{kind: scopeEveryone}, true
	case events.K8sInstallUpdated:
		return deliveryScope{kind: scopeEveryone}, true
	case events.ArtifactAdded:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	case events.HistoryIndexProgress:
		return deliveryScope{kind: scopeWorkspace, workspace: e.WorkspaceID}, true
	case events.K8sMonitorCycle:
		return deliveryScope{kind: scopeEveryone}, true
	case events.AssistantTurn:
		return deliveryScope{kind: scopeOwner, owner: &e.UserID}, true
	case events.AssistantTaskUpdate:
		return deliveryScope{kind: scopeOwner, owner: &e.UserID}, true
	case events.AssistantNeedsYou:
		return deliveryScope{kind: scopeOwner, owner: &e.UserID}, true
	case events.AssistantLimit:
		return deliveryScope{kind: scopeOwner, owner: &e.UserID}, true
	case events.UiControlRequested:
		return deliveryScope{kind: scopeOwner, owner: &e.UserID}, true
	case events.McpApprovalChanged:
		if e.WorkspaceID == nil {
			return deliveryScope{kind: scopeEveryone}, true
		}
		return deliveryScope{kind: scopeWorkspace, workspace: *e.WorkspaceID}, true
	case events.ResourceAccessChanged:
		return deliveryScope{kind: scopeEveryone}, true
	case events.NotificationsChanged:
		return deliveryScope{kind: scopeOwner, owner: &e.UserID}, true
	case events.WorkbenchDocChanged:
		return deliveryScope{kind: scopeOwner, owner: &e.UserID}, true
	case events.Notice:
		return deliveryScope{kind: scopeEveryone}, true
	case events.TranscriptLive:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	case events.TranscriptAppended:
		return deliveryScope{kind: scopeSession, workspace: e.WorkspaceID, session: e.SessionID}, true
	default:
		return deliveryScope{}, false
	}
}

type authCaches struct {
	role, admin map[string]bool
	owner       map[string]*string
	refreshed   time.Time
}

func newAuthCaches(now time.Time) *authCaches {
	return &authCaches{role: map[string]bool{}, admin: map[string]bool{}, owner: map[string]*string{}, refreshed: now}
}
func (c *authCaches) expire(now time.Time) {
	if now.Sub(c.refreshed) >= 60*time.Second {
		clear(c.role)
		clear(c.admin)
		c.refreshed = now
	}
	if len(c.owner) >= 4096 {
		clear(c.owner)
	}
}
func (c *authCaches) forget(event events.Event) {
	if e, ok := event.(events.SessionRemoved); ok {
		delete(c.owner, e.SessionID)
	}
}
func allowed(ctx context.Context, cfg EventsConfig, user identity.User, event events.Event, cache *authCaches) bool {
	s, ok := scopeOf(event)
	return allowedScope(ctx, cfg, user, s, ok, cache)
}
func allowedScope(ctx context.Context, cfg EventsConfig, user identity.User, s deliveryScope, ok bool, cache *authCaches) bool {
	if !ok {
		return false
	}
	switch s.kind {
	case scopeEveryone:
		return true
	case scopeUser:
		return s.owner == nil || user.IsRoot || *s.owner == user.ID
	case scopeOwner:
		return s.owner != nil && *s.owner == user.ID
	case scopeStructuredThread:
		// A retained payload may include the actual prompt. Recheck the live
		// membership rather than using the PTY socket's cached role decision.
		return s.owner != nil && cfg.Roles.Check(ctx, user, s.workspace, auth.Viewer) == nil &&
			(*s.owner == user.ID || cfg.Roles.Check(ctx, user, s.workspace, auth.Admin) == nil)
	}
	viewer, found := cache.role[s.workspace]
	if !found {
		viewer = cfg.Roles.Check(ctx, user, s.workspace, auth.Viewer) == nil
		cache.role[s.workspace] = viewer
	}
	if !viewer {
		return false
	}
	if s.kind == scopeWorkspace {
		return true
	}
	owner := s.owner
	if owner == nil {
		var found bool
		owner, found = cache.owner[s.session]
		if !found {
			resolved, e := cfg.Owners.SessionOwner(ctx, s.session)
			if e == nil && resolved != nil {
				copy := *resolved
				owner = &copy
			}
			cache.owner[s.session] = owner
		}
	}
	if owner == nil {
		return user.IsRoot
	}
	if user.IsRoot || *owner == user.ID {
		return true
	}
	admin, found := cache.admin[s.workspace]
	if !found {
		admin = cfg.Roles.Check(ctx, user, s.workspace, auth.Admin) == nil
		cache.admin[s.workspace] = admin
	}
	return admin
}

// frameScope copies only routing facts out of the borrowed shared event. It
// never retains a domain payload or the pointer-valued fields owned by Frame.
func frameScope(frame *events.Frame) (deliveryScope, bool) {
	var scope deliveryScope
	var known bool
	frame.Inspect(func(event events.Event) {
		scope, known = scopeOf(event)
		if scope.owner != nil {
			copy := *scope.owner
			scope.owner = &copy
		}
	})
	return scope, known
}
