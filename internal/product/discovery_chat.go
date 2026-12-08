package product

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/canvas"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/rustutf8"
	"otto/internal/workspaces"
)

type DiscoveryChatOptions struct {
	Runtime   *Runtime
	Providers *providerresolve.Resolver
	Registry  *meta.Registry
	Canvas    *canvas.Repo
	DataDir   string
}

// DiscoveryChat borrows the selected Product runtime and all its accepted-task
// ownership. Construction performs no disk IO, session creation or worker start.
type DiscoveryChat struct {
	options    DiscoveryChatOptions
	roles      *access.RoleChecker
	workspaces *workspaces.Repo
}
type CreateDiscoveryChatRequest struct{ Title *string }
type SendDiscoveryChatRequest struct {
	Body                    string
	TurnID, Provider, Model *string
}
type DiscoveryChatDetail struct {
	Chat     productrepo.DiscoveryChat          `json:"chat"`
	Messages []productrepo.DiscoveryChatMessage `json:"messages"`
}
type DiscoveryChatTurnResponse struct {
	UserMessage  productrepo.DiscoveryChatMessage `json:"user_message"`
	AgentMessage productrepo.DiscoveryChatMessage `json:"agent_message"`
}
type DiscoveryApplyResult struct {
	StoryUpdated       bool     `json:"story_updated"`
	CreatedQuestionIDs []string `json:"created_question_ids"`
	CreatedNoteIDs     []string `json:"created_note_ids"`
	CanvasID           *string  `json:"canvas_id"`
}

func NewDiscoveryChat(o DiscoveryChatOptions) (*DiscoveryChat, error) {
	if o.Runtime == nil || o.Runtime.options.Host == nil || o.Runtime.options.Service == nil {
		return nil, errors.New("discovery chat requires actual Product runtime")
	}
	host := o.Runtime.options.Host
	store := host.options.Store
	if o.Registry == nil || !host.options.Manager.UsesProviders(o.Registry) || !o.Providers.DependenciesMatch(store, o.Registry) || !o.Canvas.UsesStore(store) || !filepath.IsAbs(o.DataDir) {
		return nil, errors.New("discovery chat requires actual same providers, Canvas repository and captured absolute data directory")
	}
	return &DiscoveryChat{o, access.NewRoleChecker(store), workspaces.New(store)}, nil
}
func (d *DiscoveryChat) UsesLauncher(l *Launcher) bool {
	return d != nil && l != nil && d.options.Runtime == l.options.Runtime && d.options.Runtime.options.Service == l.options.Service
}
func (d *DiscoveryChat) UsesCanvas(c *canvas.Repo) bool {
	return d != nil && c != nil && d.options.Canvas == c
}
func (d *DiscoveryChat) repo() *productrepo.Repository { return d.options.Runtime.options.Service.repo }
func (d *DiscoveryChat) chat(ctx context.Context, user identity.User, id string, role auth.Role) (productrepo.DiscoveryChat, error) {
	row, e := d.repo().GetDiscoveryChat(ctx, id)
	if e != nil {
		return productrepo.DiscoveryChat{}, e
	}
	if row == nil {
		return productrepo.DiscoveryChat{}, core.Error{Kind: core.NotFound, Detail: "discovery chat " + id}
	}
	return *row, d.roles.Check(ctx, user, row.WorkspaceID, role)
}
func (d *DiscoveryChat) CreateChat(ctx context.Context, user identity.User, sid string, req CreateDiscoveryChatRequest) (productrepo.DiscoveryChat, error) {
	story, e := d.repo().GetStory(ctx, sid)
	if e != nil {
		return productrepo.DiscoveryChat{}, e
	}
	if e = d.roles.Check(ctx, user, story.WorkspaceID, auth.Editor); e != nil {
		return productrepo.DiscoveryChat{}, e
	}
	generated := true
	cwd := rustutf8.Lossy([]byte(joinCapturedProductPath(d.options.DataDir, "product/discovery-chat/"+core.NewID())))
	if story.CWD != nil && strings.TrimSpace(*story.CWD) != "" {
		cwd = *story.CWD
		generated = false
	}
	title := "Discovery"
	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		title = *req.Title
	}
	chat, e := d.repo().CreateDiscoveryChat(ctx, productrepo.NewDiscoveryChat{StoryID: story.ID, WorkspaceID: story.WorkspaceID, CWD: cwd, Title: title, CreatedBy: user.ID})
	if e != nil {
		return productrepo.DiscoveryChat{}, e
	}
	if generated {
		if e = d.recordDiscoveryRoot(ctx, chat); e != nil {
			return productrepo.DiscoveryChat{}, e
		}
	}
	return chat, nil
}
func (d *DiscoveryChat) ListChats(ctx context.Context, user identity.User, sid string) ([]productrepo.DiscoveryChat, error) {
	story, e := d.repo().GetStory(ctx, sid)
	if e != nil {
		return nil, e
	}
	if e = d.roles.Check(ctx, user, story.WorkspaceID, auth.Viewer); e != nil {
		return nil, e
	}
	return d.repo().ListDiscoveryChatsForStory(ctx, sid)
}
func (d *DiscoveryChat) GetChat(ctx context.Context, user identity.User, id string) (DiscoveryChatDetail, error) {
	chat, e := d.chat(ctx, user, id, auth.Viewer)
	if e != nil {
		return DiscoveryChatDetail{}, e
	}
	messages, e := d.repo().GetDiscoveryChatMessages(ctx, id)
	return DiscoveryChatDetail{chat, messages}, e
}
func (d *DiscoveryChat) ArchiveChat(ctx context.Context, user identity.User, id string) (productrepo.DiscoveryChat, error) {
	if _, e := d.chat(ctx, user, id, auth.Editor); e != nil {
		return productrepo.DiscoveryChat{}, e
	}
	return d.repo().SetDiscoveryChatStatus(ctx, id, "archived")
}
func (d *DiscoveryChat) StopTurn(ctx context.Context, user identity.User, id, turnID string) (bool, error) {
	chat, e := d.chat(ctx, user, id, auth.Editor)
	if e != nil {
		return false, e
	}
	return stopStudioTurn(ctx, "discovery", chat.WorkspaceID, id, turnID)
}
func (d *DiscoveryChat) SendMessage(ctx context.Context, user identity.User, id string, req SendDiscoveryChatRequest) (DiscoveryChatTurnResponse, error) {
	req.TurnID = copyPublicationString(req.TurnID)
	req.Provider = copyPublicationString(req.Provider)
	req.Model = copyPublicationString(req.Model)
	return completeStudio(ctx, d.options.Runtime.tasks, func(work context.Context) (DiscoveryChatTurnResponse, error) {
		return d.sendMessage(auth.CarryRequestCredential(ctx, work), user, id, req)
	})
}
