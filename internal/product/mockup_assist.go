package product

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/workspaces"
	"strings"
)

type MockupAssistOptions struct {
	Runtime   *Runtime
	Media     *MediaService
	Providers *providerresolve.Resolver
	Registry  *meta.Registry
}
type MockupAssist struct {
	options    MockupAssistOptions
	roles      *access.RoleChecker
	workspaces *workspaces.Repo
}
type MockupAssistRequest struct {
	Prompt   string  `json:"prompt"`
	Format   *string `json:"format"`
	MockupID *string `json:"mockup_id"`
	Provider *string `json:"provider"`
	Model    *string `json:"model"`
}

func NewMockupAssist(o MockupAssistOptions) (*MockupAssist, error) {
	if o.Runtime == nil || o.Runtime.options.Host == nil || o.Media == nil {
		return nil, errors.New("mockup assist requires actual Product runtime and media")
	}
	h := o.Runtime.options.Host.options
	if !o.Media.UsesRepository(h.Repository) || o.Media.options.Events != h.Events || !o.Providers.DependenciesMatch(h.Store, o.Registry) || !h.Manager.UsesProviders(o.Registry) {
		return nil, errors.New("mockup assist requires same actual store, media, events, manager and providers")
	}
	return &MockupAssist{o, access.NewRoleChecker(h.Store), workspaces.New(h.Store)}, nil
}
func (m *MockupAssist) UsesLauncher(l *Launcher) bool {
	return m != nil && l != nil && m.options.Runtime == l.options.Runtime && m.options.Runtime.options.Service == l.options.Service
}

// Reserve the actual Runtime owner across preparation and the synchronous job.
// Runtime.Close fences admission, cancels and joins before its borrowers close.
func (m *MockupAssist) admit(ctx context.Context) (context.Context, func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	tasks := m.options.Runtime.tasks
	tasks.mu.Lock()
	if tasks.closed || tasks.ctx.Err() != nil {
		tasks.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "product service is closing"}
	}
	tasks.active++
	tasks.mu.Unlock()
	owned, cancel := context.WithCancel(ctx)
	joined := make(chan struct{})
	stop := context.AfterFunc(tasks.ctx, func() { defer close(joined); cancel() })
	return owned, func() {
		if !stop() {
			<-joined
		}
		cancel()
		tasks.mu.Lock()
		tasks.active--
		tasks.notify()
		tasks.mu.Unlock()
	}, nil
}
func (m *MockupAssist) Assist(ctx context.Context, user identity.User, storyID string, req MockupAssistRequest) (productrepo.ProductAttachment, error) {
	var zero productrepo.ProductAttachment
	ctx, release, e := m.admit(ctx)
	if e != nil {
		return zero, e
	}
	defer release()
	story, e := m.options.Media.options.Repository.GetStory(ctx, storyID)
	if e != nil {
		return zero, e
	}
	if e = m.roles.Check(ctx, user, story.WorkspaceID, auth.Editor); e != nil {
		return zero, e
	}
	ws, e := m.workspaces.Get(ctx, story.WorkspaceID)
	if e != nil {
		return zero, e
	}
	var claim *agentrun.AssistClaim
	if req.MockupID != nil {
		claim, e = claimMockup(*req.MockupID)
		if e != nil {
			return zero, e
		}
		defer claim.Close()
	}
	provider, e := m.options.Providers.Resolve(ctx, &ws, req.Provider)
	if e != nil {
		return zero, e
	}
	a, created, format, current, sid, e := m.resolveTarget(ctx, story, user.ID, req)
	if e != nil {
		return zero, e
	}
	if claim == nil {
		claim, e = claimMockup(a.ID)
		if e != nil {
			return zero, e
		}
		defer claim.Close()
	}
	dir, ok := confineDeletionJoin(MockupAssistStorageRoot(m.options.Media.options.DataDir), a.ID)
	if !ok {
		return zero, core.Error{Kind: core.Invalid, Detail: "unsafe mockup id " + a.ID}
	}
	prepared, prepareErr := m.prepareMockupScratch(ctx, a, dir)
	if prepareErr == nil && !prepared {
		prepareErr = os.MkdirAll(dir, 0777)
	}
	if e = prepareErr; e != nil {
		if created {
			m.cleanup(ctx, a)
		}
		return zero, mediaIOError("mockup scratch dir", e)
	}
	managedCtx, revoke, err := m.mockupTurnContext(ctx, a, dir)
	if err != nil {
		if created {
			m.cleanup(context.WithoutCancel(ctx), a)
		}
		return zero, err
	}
	// RunAssistJob's concrete runner joins retained startup/cleanup. Source
	// artifact/scratch cleanup below finishes before this grant is revoked.
	defer revoke()
	target := &mockupTurn{owner: m, story: story, ws: ws, user: user, att: a, format: format, current: current, sessionID: sid, provider: provider, request: req, dir: dir, file: joinCapturedProductPath(dir, format.FileName())}
	out := agentrun.RunAssistJob(managedCtx, mockupOwnedRunner{m.options.Runtime.options.Host.options.Turns}, target, claim)
	return m.finishMockup(ctx, a, created, dir, out)
}

func (m *MockupAssist) finishMockup(ctx context.Context, a productrepo.ProductAttachment, created bool, dir string, out agentrun.AssistOutcome[productrepo.ProductAttachment]) (productrepo.ProductAttachment, error) {
	var zero productrepo.ProductAttachment
	if out.Kind == agentrun.AssistApplied {
		return *out.Applied, nil
	}
	cleanCtx := context.WithoutCancel(ctx)
	if out.Kind == agentrun.AssistStopped {
		m.discard(cleanCtx, a, created, dir)
		return zero, core.Error{Kind: core.Conflict, Detail: "the mockup turn was stopped"}
	}
	switch out.Stage {
	case agentrun.AssistLoad:
		m.discard(cleanCtx, a, created, "")
	case agentrun.AssistTurn, agentrun.AssistDeadline:
		m.discard(cleanCtx, a, created, dir)
	}
	return zero, out.Err
}
func (m *MockupAssist) cleanup(ctx context.Context, a productrepo.ProductAttachment) {
	if full, ok := confineDeletionJoin(m.options.Media.options.DataDir, a.StoragePath); ok {
		_ = os.Remove(full)
	}
	_ = m.options.Media.options.Repository.DeleteAttachment(ctx, a.ID)
}
func (m *MockupAssist) discard(ctx context.Context, a productrepo.ProductAttachment, created bool, dir string) {
	if created {
		m.cleanup(ctx, a)
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}
func (m *MockupAssist) resolveTarget(ctx context.Context, story productrepo.ProductStory, by string, req MockupAssistRequest) (a productrepo.ProductAttachment, created bool, f DesignFormat, current string, sid *string, e error) {
	repo := m.options.Media.options.Repository
	data := m.options.Media.options.DataDir
	if req.MockupID != nil {
		var row *productrepo.ProductAttachment
		row, e = repo.GetAttachment(ctx, *req.MockupID)
		if e != nil {
			return
		}
		if row == nil || row.StoryID != story.ID || (row.Kind != "mockup" && row.Kind != "design") {
			e = core.Error{Kind: core.NotFound, Detail: "mockup " + *req.MockupID}
			return
		}
		a = *row
		var ok bool
		f, ok = DesignFormatFromMIME(a.Mime)
		if !ok {
			e = core.Error{Kind: core.Invalid, Detail: "mockup " + a.ID + " is not agent-editable (" + a.Mime + ")"}
			return
		}
		// Source parses the complete Value before observing the session field.
		// A rejected number/string anywhere makes the entire metadata null.
		if a.MetaJSON != nil {
			if value, err := orderedjson.Decode([]byte(*a.MetaJSON)); err == nil {
				if object, ok := value.(*orderedjson.Object); ok {
					if value, ok := object.Get("assist_session_id"); ok {
						if id, ok := value.(string); ok && id != "" {
							sid = &id
						}
					}
				}
			}
		}
		var full string
		full, ok = confineDeletionJoin(data, a.StoragePath)
		if !ok {
			e = core.Error{Kind: core.Invalid, Detail: "attachment " + a.ID + " storage path escapes the data dir"}
			return
		}
		current, _ = readMockupText(full)
		if strings.TrimSpace(current) == "" {
			current = f.BaseStub(story.Title)
		}
		return
	}
	f, e = ParseDesignOrDefault(req.Format, DesignHTML)
	if e != nil {
		return
	}
	current = f.BaseStub(story.Title)
	relative := AttachmentRoot + "/" + story.ID + "/" + core.NewID() + f.Extension()
	full, ok := confineDeletionJoin(data, relative)
	if !ok {
		e = core.Error{Kind: core.Invalid, Detail: "unsafe story id " + story.ID}
		return
	}
	if e = os.MkdirAll(capturedProductParent(full), 0777); e != nil {
		e = mediaIOError("attachment dir", e)
		return
	}
	if e = writeMockupSource(full, []byte(current)); e != nil {
		return
	}
	raw, _ := json.Marshal(map[string]any{"format": f.String(), "group": f.DefaultGroup()})
	meta := string(raw)
	a, e = repo.CreateAttachment(ctx, productrepo.NewAttachment{StoryID: story.ID, WorkspaceID: story.WorkspaceID, Filename: f.Title(), Mime: f.MIME(), SizeBytes: int64(len(current)), StoragePath: relative, Kind: f.AttachmentKind(), Source: "agent", MetaJSON: &meta, CreatedBy: by})
	created = e == nil
	return
}
