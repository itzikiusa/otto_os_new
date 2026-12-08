package product

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/swarmrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"time"
)

const RefinementNoProgress = 150 * time.Second

// Refinement borrows the actual Runtime and its manager/Turns/repository owner.
// It creates no worker at construction; Send uses that Runtime's existing fence.
type RefinementOptions struct {
	Runtime   *Runtime
	Providers *providerresolve.Resolver
	Registry  *meta.Registry
	Swarm     *swarmrepo.Repository
	DataDir   string
}
type Refinement struct {
	options    RefinementOptions
	roles      *access.RoleChecker
	workspaces *workspaces.Repo
}
type CreateRefinementRequest struct{ DiscoveryRunID, Title *string }
type SendRefinementRequest struct {
	Body                    string
	TurnID, Provider, Model *string
}
type RefinementDetail struct {
	Thread   productrepo.RefinementThread    `json:"thread"`
	Messages []productrepo.RefinementMessage `json:"messages"`
}
type RefinementTurnResponse struct {
	UserMessage  productrepo.RefinementMessage `json:"user_message"`
	AgentMessage productrepo.RefinementMessage `json:"agent_message"`
	StoryUpdated bool                          `json:"story_updated"`
	VersionNo    *int64                        `json:"version_no"`
}

func NewRefinement(o RefinementOptions) (*Refinement, error) {
	if o.Runtime == nil || o.Runtime.options.Host == nil || o.Runtime.options.Service == nil {
		return nil, errors.New("refinement requires actual Product runtime")
	}
	host := o.Runtime.options.Host
	store := host.options.Store
	if o.Registry == nil || !host.options.Manager.UsesProviders(o.Registry) || !o.Providers.DependenciesMatch(store, o.Registry) || !o.Swarm.UsesStore(store) || !filepath.IsAbs(o.DataDir) {
		return nil, errors.New("refinement requires same actual providers, Swarm repository and captured absolute data directory")
	}
	return &Refinement{o, access.NewRoleChecker(store), workspaces.New(store)}, nil
}
func (f *Refinement) UsesLauncher(l *Launcher) bool {
	return f != nil && l != nil && f.options.Runtime == l.options.Runtime && f.options.Runtime.options.Service == l.options.Service
}
func (f *Refinement) repo() *productrepo.Repository { return f.options.Runtime.options.Service.repo }
func (f *Refinement) thread(ctx context.Context, user identity.User, id string, role auth.Role) (productrepo.RefinementThread, error) {
	row, e := f.repo().GetRefinementThread(ctx, id)
	if e != nil {
		return productrepo.RefinementThread{}, e
	}
	if row == nil {
		return productrepo.RefinementThread{}, core.Error{Kind: core.NotFound, Detail: "refinement thread " + id}
	}
	story, e := f.repo().GetStory(ctx, row.StoryID)
	if e != nil {
		return *row, e
	}
	return *row, f.roles.Check(ctx, user, story.WorkspaceID, role)
}
func (f *Refinement) CreateThread(ctx context.Context, user identity.User, id string, req CreateRefinementRequest) (productrepo.RefinementThread, error) {
	var zero productrepo.RefinementThread
	story, e := f.repo().GetStory(ctx, id)
	if e != nil {
		return zero, e
	}
	if e = f.roles.Check(ctx, user, story.WorkspaceID, auth.Editor); e != nil {
		return zero, e
	}
	discovery := copyPublicationString(req.DiscoveryRunID)
	if discovery != nil && strings.TrimSpace(*discovery) == "" {
		discovery = nil
	}
	cwd := ""
	if discovery != nil {
		if run, e := f.repo().GetDiscoveryRun(ctx, *discovery); e == nil && run != nil && story.CWD != nil && strings.TrimSpace(*story.CWD) != "" {
			cwd = *story.CWD
		}
	}
	generated := cwd == ""
	if generated {
		cwd = joinCapturedProductPath(f.options.DataDir, "product/refine/"+core.NewID())
	}
	title := "Refinement"
	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		title = *req.Title
	}
	thread, e := f.repo().CreateRefinementThread(ctx, productrepo.NewRefinementThread{StoryID: story.ID, WorkspaceID: story.WorkspaceID, DiscoveryRunID: discovery, CWD: cwd, Title: title, CreatedBy: user.ID})
	if e != nil {
		return zero, e
	}
	if generated {
		if e = f.recordRefinementRoot(ctx, thread); e != nil {
			return zero, e
		}
	}
	return thread, nil
}
func (f *Refinement) ListThreads(ctx context.Context, user identity.User, id string) ([]productrepo.RefinementThread, error) {
	story, e := f.repo().GetStory(ctx, id)
	if e != nil {
		return nil, e
	}
	if e = f.roles.Check(ctx, user, story.WorkspaceID, auth.Viewer); e != nil {
		return nil, e
	}
	return f.repo().ListRefinementThreadsForStory(ctx, id)
}
func (f *Refinement) GetThread(ctx context.Context, user identity.User, id string) (RefinementDetail, error) {
	thread, e := f.thread(ctx, user, id, auth.Viewer)
	if e != nil {
		return RefinementDetail{}, e
	}
	rows, e := f.repo().ListRefinementMessages(ctx, id)
	return RefinementDetail{thread, rows}, e
}
func (f *Refinement) ArchiveThread(ctx context.Context, user identity.User, id string) (productrepo.RefinementThread, error) {
	if _, e := f.thread(ctx, user, id, auth.Editor); e != nil {
		return productrepo.RefinementThread{}, e
	}
	if e := f.repo().ArchiveRefinementThread(ctx, id); e != nil {
		return productrepo.RefinementThread{}, e
	}
	row, e := f.repo().GetRefinementThread(ctx, id)
	if e != nil {
		return productrepo.RefinementThread{}, e
	}
	if row == nil {
		return productrepo.RefinementThread{}, core.Error{Kind: core.NotFound, Detail: "refinement thread " + id}
	}
	return *row, nil
}
func (f *Refinement) StopTurn(ctx context.Context, user identity.User, id, turnID string) (bool, error) {
	thread, e := f.thread(ctx, user, id, auth.Editor)
	if e != nil {
		return false, e
	}
	return stopStudioTurn(ctx, "refinement", thread.WorkspaceID, id, turnID)
}
func (f *Refinement) SendMessage(ctx context.Context, user identity.User, id string, req SendRefinementRequest) (RefinementTurnResponse, error) {
	req.TurnID = copyPublicationString(req.TurnID)
	req.Provider = copyPublicationString(req.Provider)
	req.Model = copyPublicationString(req.Model)
	return completeStudio(ctx, f.options.Runtime.tasks, func(work context.Context) (RefinementTurnResponse, error) {
		return f.sendMessage(auth.CarryRequestCredential(ctx, work), user, id, req)
	})
}
func (f *Refinement) sendMessage(ctx context.Context, user identity.User, id string, req SendRefinementRequest) (RefinementTurnResponse, error) {
	var zero RefinementTurnResponse
	thread, e := f.thread(ctx, user, id, auth.Editor)
	if e != nil {
		return zero, e
	}
	storyTurn, e := ClaimStoryTurn(ctx, thread.StoryID)
	if e != nil {
		return zero, e
	}
	defer storyTurn.Close()
	turn, e := claimStudioTurn("refinement", thread.WorkspaceID, id, req.TurnID)
	if e != nil {
		return zero, e
	}
	defer turn.Close()
	thread, e = f.thread(ctx, user, id, auth.Editor)
	if e != nil {
		return zero, e
	}
	story, e := f.repo().GetStory(ctx, thread.StoryID)
	if e != nil {
		return zero, e
	}
	userMessage, e := f.repo().CreateRefinementMessage(ctx, productrepo.NewRefinementMessage{ThreadID: id, Role: "user", Body: req.Body})
	if e != nil {
		return zero, e
	}
	body := story.Title
	version, e := f.options.Runtime.options.Service.BestContentVersion(ctx, story.ID)
	if e != nil {
		return zero, e
	}
	if version != nil && strings.TrimSpace(version.BodyMD) != "" {
		body = version.BodyMD
	}
	var attachments []string
	if rows, e := f.repo().ListAttachmentsForStory(ctx, story.ID); e == nil {
		for _, a := range rows {
			path := a.StoragePath
			if !filepath.IsAbs(path) {
				path = joinCapturedProductPath(f.options.DataDir, path)
			}
			attachments = append(attachments, fmt.Sprintf("- %s (%s) at %s", a.Filename, a.Mime, path))
		}
	}
	var report *string
	var taskTitles []string
	if thread.DiscoveryRunID != nil {
		if run, e := f.repo().GetDiscoveryRun(ctx, *thread.DiscoveryRunID); e == nil && run != nil {
			if run.ReportMD != nil && strings.TrimSpace(*run.ReportMD) != "" {
				report = run.ReportMD
			}
			if tasks, e := f.options.Swarm.ListTasks(ctx, run.ProjectID); e == nil {
				for _, task := range tasks {
					if strings.TrimSpace(task.Title) != "" {
						taskTitles = append(taskTitles, task.Title)
					}
				}
			}
		}
	}
	history, _ := f.repo().ListRefinementMessages(ctx, id)
	if len(history) > RefinementHistoryCap {
		history = history[len(history)-RefinementHistoryCap:]
	}
	prompt := BuildRefinementPrompt(story.Title, body, report, taskTitles, attachments, history, req.Body)
	if owned, prepareError := f.prepareRefinementRoot(ctx, thread); prepareError != nil {
		return zero, prepareError
	} else if !owned {
		if e = os.MkdirAll(thread.CWD, 0777); e != nil {
			slog.Warn("product_refine: create_dir_all failed", "error", e)
		}
	}
	ws, e := f.workspaces.Get(ctx, story.WorkspaceID)
	if e != nil {
		return zero, e
	}
	provider, e := f.options.Providers.Resolve(ctx, &ws, req.Provider)
	if e != nil {
		return zero, e
	}
	metadata := orderedjson.New()
	metadata.Set("source", "product_refine")
	metadata.Set("story_id", thread.StoryID)
	metadata.Set("thread_id", id)
	model := req.Model
	if model == nil {
		model = thread.Model
	}
	if model != nil && strings.TrimSpace(*model) != "" {
		metadata.Set("model", strings.TrimSpace(*model))
	}
	rawMeta, e := orderedjson.Marshal(metadata)
	if e != nil {
		return zero, e
	}
	if e = turn.CheckRunning(); e != nil {
		return zero, e
	}
	// One joined watcher combines the actual per-turn Stop and story-deletion
	// signals with the Runtime lifetime; it never observes caller disconnection.
	runCtx, cancel := context.WithCancel(ctx)
	joined := make(chan struct{})
	deleting := StoryCancellation(story.ID)
	// Source biased select observes already-ready cancellation before polling the
	// managed future, so no startup races ahead of a pre-existing deletion.
	select {
	case <-deleting:
		turn.running.cancelOnce.Do(func() { close(turn.running.cancel) })
		cancel()
	default:
	}
	select {
	case <-turn.Cancelled():
		cancel()
	default:
	}
	go func() {
		defer close(joined)
		select {
		case <-turn.Cancelled():
			cancel()
		case <-deleting:
			turn.running.cancelOnce.Do(func() { close(turn.running.cancel) })
			cancel()
		case <-runCtx.Done():
		}
	}()
	managedCtx, releaseRoot, e := f.refinementTurnContext(runCtx, thread)
	if e != nil {
		cancel()
		<-joined
		return zero, e
	}
	defer releaseRoot()
	result, e := f.options.Runtime.options.Host.options.Turns.RunOwnedAgentTurn(managedCtx, agentrun.AgentTurn{Workspace: ws, User: user, Request: agentrun.TurnRequest{Title: "Refine: " + story.Title, CWD: thread.CWD, Provider: provider, Meta: rawMeta, Prompt: prompt, StuckAfter: RefinementNoProgress}})
	releaseRoot()
	cancel()
	<-joined
	// Match the source biased deletion select even if completion and deletion
	// became ready together before the watcher was scheduled.
	select {
	case <-deleting:
		turn.running.cancelOnce.Do(func() { close(turn.running.cancel) })
	default:
	}
	if e != nil {
		return zero, e
	}
	if e = turn.CheckRunning(); e != nil {
		return zero, e
	}
	return f.options.Runtime.persistRefinementReply(ctx, user, story, thread, userMessage, result.Reply)
}
func (r *Runtime) persistRefinementReply(ctx context.Context, user identity.User, story productrepo.ProductStory, thread productrepo.RefinementThread, userMessage productrepo.RefinementMessage, raw string) (RefinementTurnResponse, error) {
	reply, updated, summary := ParseRefinementTurn(raw)
	out := RefinementTurnResponse{UserMessage: userMessage}
	if updated != nil {
		v, e := r.options.Service.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: thread.StoryID, Kind: "suggested", Title: story.Title, BodyMD: *updated, ChangeNotes: summary, CreatedBy: user.ID})
		if e != nil {
			return out, e
		}
		out.VersionNo = &v.VersionNo
		out.StoryUpdated = true
		_, _ = r.options.Host.options.Events.Publish(events.ProductChanged{WorkspaceID: story.WorkspaceID, StoryID: thread.StoryID, Section: "refine", Status: "suggested"})
	}
	metadata := orderedjson.New()
	metadata.Set("story_updated", out.StoryUpdated)
	metadata.Set("version_no", out.VersionNo)
	wire, e := orderedjson.Marshal(metadata)
	if e != nil {
		return out, e
	}
	text := string(wire)
	out.AgentMessage, e = r.options.Service.repo.CreateRefinementMessage(ctx, productrepo.NewRefinementMessage{ThreadID: thread.ID, Role: "agent", Body: reply, MetaJSON: &text})
	if e != nil {
		return out, e
	}
	eventMeta := orderedjson.New()
	eventMeta.Set("thread_id", thread.ID)
	eventMeta.Set("version_no", out.VersionNo)
	rawMeta, e := orderedjson.Marshal(eventMeta)
	if e != nil {
		return out, e
	}
	meta := string(rawMeta)
	eventSummary := "Refinement turn"
	if summary != nil {
		eventSummary = *summary
	}
	_, _ = r.options.Service.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: thread.StoryID, Section: "refine", Kind: "refined", Summary: eventSummary, ActorID: &user.ID, MetaJSON: &meta})
	return out, nil
}
