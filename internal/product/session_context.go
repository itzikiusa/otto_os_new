package product

import (
	"context"
	"encoding/json"
	"log/slog"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/productrepo"
	"otto/internal/resourceaccess"
	"otto/internal/sessioninput"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"strings"
	"time"
)

// InjectSessionRequest mirrors the source's three optional strings; a present
// empty provider/CWD is passed unchanged to the real manager, not defaulted.
type InjectSessionRequest struct{ Provider, Model, CWD *string }

func injectSessionCreateRequest(story productrepo.ProductStory, fallbackProvider, temp string, req InjectSessionRequest) sessionmanager.CreateRequest {
	provider := fallbackProvider
	if req.Provider != nil {
		provider = *req.Provider
	}
	var cwd string
	if req.CWD != nil {
		cwd = *req.CWD
	} else if story.CWD != nil {
		cwd = *story.CWD
	} else {
		// Source std::temp_dir is a PathBuf: only its selected fallback is
		// converted with to_string_lossy; the captured OS path remains raw.
		cwd = transcript.LossyUTF8([]byte(temp))
	}
	title := "Implement " + story.SourceKey
	var meta json.RawMessage
	if req.Model != nil {
		if model := strings.TrimSpace(*req.Model); model != "" {
			meta, _ = json.Marshal(struct {
				Model string `json:"model"`
			}{model})
		}
	}
	return sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, CWD: &cwd, Meta: meta}
}

// Reserve the existing Runtime owner across synchronous setup too. Its Close
// cancels blocked SQL/manager admission and joins this callback before borrowers
// can be released. Request cancellation is retained until work is accepted.
func (l *Launcher) admitSessionContext(ctx context.Context) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	tasks := l.options.Runtime.tasks
	tasks.mu.Lock()
	if tasks.closed || tasks.ctx.Err() != nil {
		tasks.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "product service is closing"}
	}
	tasks.active++
	tasks.mu.Unlock()
	setup, cancel := context.WithCancel(ctx)
	canceled := make(chan struct{})
	stop := context.AfterFunc(tasks.ctx, func() { defer close(canceled); cancel() })
	done := func() {
		if !stop() {
			<-canceled
		}
		cancel()
		tasks.mu.Lock()
		tasks.active--
		tasks.notify()
		tasks.mu.Unlock()
	}
	return setup, done, nil
}
func (l *Launcher) delayProductInput(ctx context.Context, user, session, bearer, text string, delay time.Duration) error {
	_, err := startStudio(l.options.Runtime.tasks, func(owned context.Context) (struct{}, error) {
		err := sessioninput.DelayInput(auth.CarryRequestCredential(ctx, owned), l.options.Store, l.options.Runtime.options.Host.options.Manager, user, session, bearer, text, delay)
		if err != nil {
			slog.Warn("delayed session input denied or failed", "session", session, "error", err)
		}
		return struct{}{}, err
	})
	return err
}
func (l *Launcher) InjectSession(ctx context.Context, user identity.User, workspace, storyID string, req InjectSessionRequest, bearer string) (sessionmodel.Session, error) {
	var zero sessionmodel.Session
	setup, done, err := l.admitSessionContext(ctx)
	if err != nil {
		return zero, err
	}
	defer done()
	ctx = setup
	if err = l.roles.Check(ctx, user, workspace, auth.Editor); err != nil {
		return zero, err
	}
	story, err := l.options.Service.repo.GetStory(ctx, storyID)
	if err != nil {
		return zero, err
	}
	if story.WorkspaceID != workspace {
		return zero, core.Error{Kind: core.NotFound, Detail: "story not found in workspace"}
	}
	ws, err := l.workspaces.Get(ctx, workspace)
	if err != nil {
		return zero, err
	}
	provider := l.defaultProvider(ctx, ws)
	bundle, err := l.options.Service.BuildInjectBundle(ctx, storyID)
	if err != nil {
		return zero, err
	}
	temp := l.options.TempDir
	if l.options.SessionTempDir != nil {
		temp = *l.options.SessionTempDir
	}
	row, err := l.options.Runtime.options.Host.options.Manager.Create(ctx, ws, user.ID, injectSessionCreateRequest(story, provider, temp, req), nil)
	if err != nil {
		return zero, err
	}
	if err = l.delayProductInput(ctx, user.ID, row.ID, bearer, bundle.Markdown, 6*time.Second); err != nil {
		return zero, err
	}
	_, _ = l.options.Service.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: storyID, Section: "inject", Kind: "inject_session", Summary: "Injected bundle into session " + row.ID, ActorID: &user.ID})
	return row, nil
}
func (l *Launcher) AttachProduct(ctx context.Context, user identity.User, sessionID, storyID, bearer string) (sessionmodel.Session, error) {
	var zero sessionmodel.Session
	setup, done, err := l.admitSessionContext(ctx)
	if err != nil {
		return zero, err
	}
	defer done()
	ctx = setup
	manager := l.options.Runtime.options.Host.options.Manager
	row, err := manager.Get(ctx, sessionID)
	if err != nil {
		return zero, err
	}
	if err = l.roles.Check(ctx, user, row.WorkspaceID, auth.Editor); err != nil {
		return zero, err
	}
	if err = resourceaccess.New(l.options.Store).Check(ctx, user, row); err != nil {
		return zero, err
	}
	if !access.SessionOwnerOrAdmin(ctx, l.roles, user, row.WorkspaceID, row.CreatedBy) {
		return zero, core.Error{Kind: core.Forbidden, Detail: "not the session owner or a workspace admin"}
	}
	story, err := l.options.Service.repo.GetStory(ctx, storyID)
	if err != nil {
		return zero, err
	}
	if story.WorkspaceID != row.WorkspaceID {
		return zero, core.Error{Kind: core.NotFound, Detail: "story not found in workspace"}
	}
	bundle, err := l.options.Service.BuildInjectBundle(ctx, storyID)
	if err != nil {
		return zero, err
	}
	// The source schedules the write before updating metadata. A failed metadata
	// update therefore still leaves an admitted, owned delayed input to join.
	if err = l.delayProductInput(ctx, user.ID, row.ID, bearer, bundle.Markdown, 2*time.Second); err != nil {
		return zero, err
	}
	patch, _ := json.Marshal(struct {
		Story struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"product_story"`
	}{Story: struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}{story.ID, story.Title}})
	return manager.UpdateMeta(ctx, sessionID, patch)
}
