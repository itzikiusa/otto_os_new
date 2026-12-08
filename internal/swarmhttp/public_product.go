package swarmhttp

import (
	"context"
	"encoding/json"
	"errors"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"log/slog"
	"os"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/sessionmodel"
	"otto/internal/swarmrepo"
	"otto/internal/textutil"
	"otto/internal/transcript"
	"strings"
)

func (h *Handler) emitBoard(v swarmrepo.SwarmMessage) {
	raw, _ := json.Marshal(v)
	_, _ = h.bindings.Events.Publish(events.SwarmMessagePosted{WorkspaceID: v.WorkspaceID, SwarmID: v.SwarmID, Message: raw})
}
func (h *Handler) productChanged(ws, id, section, status string) {
	_, _ = h.bindings.Events.Publish(events.ProductChanged{WorkspaceID: ws, StoryID: id, Section: section, Status: status})
}
func epicTitle(name string, goal *string) string {
	raw := ""
	if goal != nil {
		for _, line := range strings.Split(*goal, "\n") {
			line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#"))
			if line != "" {
				raw = line
				break
			}
		}
	}
	if raw == "" {
		raw = strings.TrimSpace(name)
	}
	if raw == "" {
		raw = "Swarm project"
	}
	return textutil.ClipChars(raw, 120)
}
func normalizeTitle(s string) string {
	v := strings.Join(strings.Fields(s), " ")
	v = strings.TrimSpace(strings.TrimRight(v, ".:!…"))
	return cases.Lower(language.Und).String(v)
}
func (h *Handler) resolveEpic(ctx context.Context, id, by string) *string {
	repo, products := h.bindings.Repository, h.bindings.Products
	p, e := repo.GetProject(ctx, id)
	if e != nil {
		slog.Warn("swarm product ingest: project", "error", e)
		return nil
	}
	if p.StoryID != nil {
		if _, e = products.GetStory(ctx, *p.StoryID); e == nil {
			return p.StoryID
		}
	}
	title := epicTitle(p.Name, p.GoalMD)
	detail, e := h.options.Product.CreateDraftInTree(ctx, p.WorkspaceID, by, &title, "epic", nil, "")
	if e != nil {
		slog.Warn("swarm product ingest: mint epic", "error", e)
		return nil
	}
	linked := false
	if p.StoryID != nil {
		_, e = repo.UpdateProject(ctx, id, swarmrepo.ProjectPatch{StoryID: pointer(pointer(detail.Story.ID))})
		linked = e == nil
	} else {
		linked, e = repo.LinkStoryIfUnlinked(ctx, id, detail.Story.ID)
	}
	if e == nil && linked {
		h.productChanged(p.WorkspaceID, detail.Story.ID, "tree", "changed")
		return pointer(detail.Story.ID)
	}
	_ = products.DeleteStory(ctx, detail.Story.ID)
	var domain core.Error
	if e == nil || errors.As(e, &domain) && domain.Kind == core.Conflict {
		if current, e := repo.GetProject(ctx, id); e == nil {
			return current.StoryID
		}
	} else {
		slog.Warn("swarm product ingest: link epic", "error", e)
	}
	return nil
}
func (h *Handler) productIngest(ctx context.Context, s sessionmodel.Session, scope swarmScope, r ingestRequest) int {
	body := strings.TrimSpace(r.BodyMD)
	if body == "" {
		return 400
	}
	title := norm(r.Title)
	if title == "" {
		title = "Feature draft"
	}
	kind := "doc"
	if r.TreeKind != nil {
		var e error
		kind, e = product.ValidateTreeKind(*r.TreeKind)
		if e != nil || kind == "epic" {
			slog.Warn("swarm product ingest: invalid child tree kind", "kind", *r.TreeKind)
			return 400
		}
	}
	var epic *string
	if scope.project != nil {
		epic = h.resolveEpic(ctx, *scope.project, s.CreatedBy)
	}
	if epic == nil {
		detail, e := h.options.Product.CreateDraft(ctx, s.WorkspaceID, s.CreatedBy, &title)
		if e != nil {
			slog.Warn("swarm product ingest", "error", e)
			return 204
		}
		_, _ = h.options.Product.UpdateDraftBody(ctx, detail.Story.ID, title, body, s.CreatedBy)
		h.productChanged(s.WorkspaceID, detail.Story.ID, "source", "draft")
		return 204
	}
	folder := norm(r.Folder)
	if folder == "" && scope.agent != nil {
		if agent, e := h.bindings.Repository.GetAgent(ctx, *scope.agent); e == nil {
			folder = strings.TrimSpace(agent.Title)
		}
	}
	children, _ := h.bindings.Products.GetChildren(ctx, *epic)
	var story *string
	want := normalizeTitle(title)
	if want != "" {
		for _, child := range children {
			if normalizeTitle(child.Title) == want {
				story = pointer(child.ID)
				break
			}
		}
	}
	if story != nil {
		_, e := h.bindings.Products.AddVersion(ctx, productrepo.NewVersion{StoryID: *story, Kind: "suggested", Title: title, BodyMD: body, ChangeNotes: pointer("Updated by a swarm agent via otto-product"), CreatedBy: s.CreatedBy})
		if e != nil {
			slog.Warn("swarm product ingest: update child", "error", e)
			return 204
		}
	} else {
		ws := s.WorkspaceID
		if selected, e := h.bindings.Products.GetStory(ctx, *epic); e == nil {
			ws = selected.WorkspaceID
		}
		detail, e := h.options.Product.CreateDraftInTree(ctx, ws, s.CreatedBy, &title, kind, epic, folder)
		if e != nil {
			slog.Warn("swarm product ingest: create child", "error", e)
			return 204
		}
		_, _ = h.options.Product.UpdateDraftBody(ctx, detail.Story.ID, title, body, s.CreatedBy)
		story = pointer(detail.Story.ID)
	}
	h.productChanged(s.WorkspaceID, *story, "tree", "changed")
	return 204
}

// The source confine_join is lexical: reject absolute, parent and NUL
// components, preserve the root's existing OS path resolution, and do not add a
// symlink/canonicalization policy to this write boundary.
func confineJoin(root, relative string) (string, bool) {
	if strings.HasPrefix(relative, "/") {
		return "", false
	}
	parts := []string{}
	for _, part := range strings.Split(relative, "/") {
		if part == ".." || strings.ContainsRune(part, 0) {
			return "", false
		}
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	return transcript.JoinPath(root, parts...), true
}
func (h *Handler) mockupIngest(ctx context.Context, s sessionmodel.Session, scope swarmScope, r ingestRequest) int {
	if scope.project == nil {
		return 204
	}
	title := norm(r.Title)
	if title == "" || r.Content == "" {
		return 400
	}
	format, e := product.ParseDesignOrDefault(r.Format, product.DesignHTML)
	if e != nil {
		slog.Warn("swarm mockup ingest", "error", e)
		return 400
	}
	if format == product.DesignScene3D {
		if _, e = designhall.ParseScene3D([]byte(r.Content)); e != nil {
			slog.Warn("swarm mockup ingest", "error", e)
			return 400
		}
	}
	var storyID *string
	if run, e := h.bindings.Products.GetDiscoveryRunByProject(ctx, *scope.project); e == nil && run != nil {
		storyID = &run.StoryID
	} else {
		storyID = h.resolveEpic(ctx, *scope.project, s.CreatedBy)
	}
	if storyID == nil {
		slog.Warn("swarm mockup ingest: no story resolves")
		return 204
	}
	story, e := h.bindings.Products.GetStory(ctx, *storyID)
	if e != nil {
		slog.Warn("swarm mockup ingest: story", "error", e)
		return 204
	}
	id := core.NewID()
	relative := "product/attachments/" + story.ID + "/" + id + format.Extension()
	root := transcript.JoinPath(h.bindings.DataDir, "product/attachments")
	dir, ok := confineJoin(root, story.ID)
	if !ok {
		slog.Warn("swarm mockup ingest: unsafe story id")
		return 204
	}
	if e = os.MkdirAll(dir, 0777); e != nil {
		slog.Warn("swarm mockup ingest: create dir", "error", e)
		return 204
	}
	full, ok := confineJoin(h.bindings.DataDir, relative)
	if !ok {
		return 204
	}
	if e = os.WriteFile(full, []byte(r.Content), 0666); e != nil {
		slog.Warn("swarm mockup ingest: write", "error", e)
		return 204
	}
	group := norm(r.Folder)
	if group == "" {
		group = format.DefaultGroup()
	}
	raw, _ := json.Marshal(struct {
		Format string `json:"format"`
		Group  string `json:"group"`
	}{format.String(), group})
	meta := string(raw)
	attachment, e := h.bindings.Products.CreateAttachment(ctx, productrepo.NewAttachment{StoryID: story.ID, WorkspaceID: story.WorkspaceID, Filename: product.AttachmentFilename(title + format.Extension()), Mime: format.MIME(), SizeBytes: int64(len(r.Content)), StoragePath: relative, Kind: format.AttachmentKind(), Source: "agent", MetaJSON: &meta, CreatedBy: s.CreatedBy})
	if e != nil {
		slog.Warn("swarm mockup ingest", "error", e)
		return 204
	}
	_, _ = h.bindings.Events.Publish(events.MockupUpdated{WorkspaceID: story.WorkspaceID, StoryID: story.ID, AttachmentID: attachment.ID, Format: format.String(), Content: &r.Content})
	return 204
}
