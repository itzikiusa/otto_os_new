package product

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"log/slog"
	"os"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"otto/internal/runcancel"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"sync/atomic"
	"time"
)

const MaxAgentAttempts uint32 = 3
const (
	codexExtraSettle     = 1500 * time.Millisecond
	repasteIdleThreshold = 7 * time.Second
	repasteFastPoll      = 250 * time.Millisecond
	repasteMaxAttempts   = 3
	repastePhaseBudget   = 25 * time.Second
	waitingIdle          = 45 * time.Second
	stuckIdle            = 180 * time.Second
)

var retryBackoff = []time.Duration{2 * time.Second, 4 * time.Second}

type SessionAppearance struct{ Title, Source string }

func AnalysisAppearance(provider string) SessionAppearance {
	return SessionAppearance{Title: "Analysis: " + provider, Source: "product-analysis"}
}

type LensRequest struct {
	Provider             string
	Model                *string
	Work                 json.RawMessage
	CWD, Prompt, OutPath string
	Timeout              time.Duration
	AgentID              *string
	Appearance           SessionAppearance
	OnSession            func(string)
}
type LensRunResult struct {
	Raw, SessionID *string
	Errored        bool
	Reason         *string
}

func lensResult(out agentrun.RunOutcome) LensRunResult {
	result := LensRunResult{Raw: out.Raw, SessionID: out.SessionID, Errored: out.Errored()}
	if out.Reason != "" {
		reason := string(out.Reason)
		result.Reason = &reason
	}
	return result
}
func StoryRunCancelKey(story string) string {
	return "story:" + story + ":" + strings.ReplaceAll(uuid.NewString(), "-", "")
}
func SignalStoryCancels(reg *runcancel.Registry, story string) {
	reg.SignalPrefix("story:" + story + ":")
}

type AgentHostOptions struct {
	Store      *state.Store
	Repository *productrepo.Repository
	Manager    *sessionmanager.Manager
	Turns      *agentrun.Service
	Events     *events.Bus
}

// AgentHost borrows the actual selected manager/Turns/store authority. It starts
// no task or process at construction; callers own admission and must join every
// invocation before closing its borrowed dependencies. Runtime owns that fence.
type AgentHost struct {
	options AgentHostOptions
	cancels *runcancel.Registry
}

func NewAgentHost(o AgentHostOptions) (*AgentHost, error) {
	if o.Store == nil || o.Repository == nil || !o.Repository.UsesStore(o.Store) || o.Manager == nil || !o.Manager.DependenciesMatch(o.Store, o.Events) || o.Turns == nil || !o.Turns.UsesManager(o.Manager) {
		return nil, errors.New("product agent host requires actual shared store, repository, manager, turns and events")
	}
	return &AgentHost{options: o, cancels: runcancel.New()}, nil
}
func (h *AgentHost) AgentCancels() *runcancel.Registry { return h.cancels }
func buildLensSessionMeta(req LensRequest) (json.RawMessage, error) {
	obj := orderedjson.New()
	obj.Set("source", req.Appearance.Source)
	if req.Model != nil {
		if model := strings.TrimSpace(*req.Model); model != "" {
			obj.Set("model", model)
		}
	}
	if len(req.Work) > 0 {
		v, e := orderedjson.Decode(req.Work)
		if e != nil {
			return nil, e
		}
		obj.Set("work", v)
	}
	return orderedjson.Marshal(obj)
}
func (h *AgentHost) RunAgentWithRecovery(ctx context.Context, ws workspaces.Workspace, user string, req LensRequest) LensRunResult {
	var registration *runcancel.Guard
	if req.AgentID != nil {
		registration = h.cancels.Register(*req.AgentID)
	} else if len(req.Work) > 0 {
		if v, e := orderedjson.Decode(req.Work); e == nil {
			if obj, ok := v.(*orderedjson.Object); ok {
				if id, exists := obj.Get("story_id"); exists {
					if story, ok := id.(string); ok {
						registration = h.cancels.Register(StoryRunCancelKey(story))
					}
				}
			}
		}
	}
	if registration != nil {
		defer registration.Close()
	}
	var flag = registrationFlag(registration)
	out := h.options.Turns.RunWithRecoveryFlag(ctx, MaxAgentAttempts, retryBackoff, flag, nil, func(attemptCtx context.Context, _ uint32) agentrun.RunOutcome {
		return h.runLensSession(attemptCtx, ws, user, req)
	})
	if registration != nil && !registration.Release() {
		reason := "superseded"
		return LensRunResult{Errored: true, Reason: &reason}
	}
	return lensResult(out)
}
func (h *AgentHost) runLensSession(ctx context.Context, ws workspaces.Workspace, user string, req LensRequest) agentrun.RunOutcome {
	_ = os.Remove(req.OutPath)
	meta, e := buildLensSessionMeta(req)
	if e != nil {
		slog.Warn("product invalid session metadata", "error", e)
		return agentrun.RunOutcome{Reason: agentrun.CreateFailed}
	}
	row, e := h.options.Manager.Create(ctx, ws, user, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &req.Provider, Title: &req.Appearance.Title, CWD: &req.CWD, Meta: meta}, nil)
	if e != nil {
		slog.Warn("product create session", "provider", req.Provider, "error", e)
		return agentrun.RunOutcome{Reason: agentrun.CreateFailed}
	}
	sid := row.ID
	if req.AgentID != nil {
		if e := h.options.Repository.SetAgentSession(ctx, *req.AgentID, sid); e != nil {
			slog.Warn("product early session publication", "error", e)
		}
	}
	if req.OnSession != nil {
		req.OnSession(sid)
	}
	opts := sessionmanager.SubmitOptions{EchoWait: false}
	if req.Provider == "codex" {
		settle := codexExtraSettle
		opts.ExtraSettle = &settle
	}
	if pre, ok := h.options.Manager.SubmitPromptAt(ctx, sid, req.Prompt, opts); ok {
		deadline := time.Now().Add(repastePhaseBudget)
		attempts := 0
		baseline := pre
		for {
			if _, e := os.Stat(req.OutPath); e == nil {
				break
			}
			handle := h.options.Manager.LiveHandle(sid)
			if handle == nil || handle.HasExited() {
				break
			}
			if !time.Now().Before(deadline) {
				break
			}
			if baseline != nil && handle.LastOutputAt().After(*baseline) {
				break
			}
			idle := repasteIdleThreshold
			if baseline != nil {
				idle = time.Since(*baseline)
			}
			if idle >= repasteIdleThreshold {
				if attempts >= repasteMaxAttempts {
					break
				}
				attempts++
				h.options.Manager.ResubmitPrompt(ctx, sid, req.Prompt)
				if live := h.options.Manager.LiveHandle(sid); live != nil {
					last := live.LastOutputAt()
					baseline = &last
				} else {
					baseline = nil
				}
				continue
			}
			timer := time.NewTimer(repasteFastPoll)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return agentrun.RunOutcome{SessionID: &sid, Reason: agentrun.Stopped}
			}
		}
	}
	return h.options.Turns.WatchForResult(ctx, agentrun.WatchRequest{SessionID: sid, Provider: req.Provider, ProviderSessionID: row.ProviderSessionID, CWD: req.CWD, OutPath: req.OutPath, Timeout: req.Timeout, WaitingIdle: waitingIdle, StuckIdle: stuckIdle, TranscriptOK: func(text string) bool { _, ok := ExtractJSONBlock(text); return ok }, OnStatus: func(status agentrun.WatchStatus) {
		if req.AgentID != nil {
			value := "running"
			if status == agentrun.WatchWaiting {
				value = "waiting"
			}
			_ = h.options.Repository.SetAgentStatus(ctx, *req.AgentID, value, nil, nil, false)
		}
	}})
}

func registrationFlag(g *runcancel.Guard) *atomic.Bool {
	if g == nil {
		return nil
	}
	return g.Flag()
}
