package product

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"otto/internal/rustdebug"
	"otto/internal/secrets"
	"strings"
	"sync"
)

// Service borrows the selected concrete repositories and secret store. Local
// story operations below perform no provider/agent work or background startup.
type Service struct {
	repo         *productrepo.Repository
	issues       *issues.Repository
	secrets      secrets.SecretStore
	contextMu    sync.Mutex
	contextCache map[contextKey]string
	publications *studioTasks
}

func NewService(repo *productrepo.Repository, accounts *issues.Repository, secretStore secrets.SecretStore) (*Service, error) {
	if repo == nil || accounts == nil || secretStore == nil {
		return nil, errors.New("product requires actual repository, issue accounts and secrets")
	}
	return &Service{repo: repo, issues: accounts, secrets: secretStore, contextCache: make(map[contextKey]string), publications: newStudioTasks()}, nil
}

type StoryCounts struct {
	Versions      int64 `json:"versions"`
	Analyses      int64 `json:"analyses"`
	OpenQuestions int64 `json:"open_questions"`
	Notes         int64 `json:"notes"`
	Testcases     int64 `json:"testcases"`
}
type ProductStoryDetail struct {
	Story     productrepo.ProductStory         `json:"story"`
	Source    *productrepo.ProductStoryVersion `json:"source"`
	Counts    StoryCounts                      `json:"counts"`
	SwarmLink *productrepo.SwarmStoryLink      `json:"swarm_link"`
}
type ReviewedContent struct {
	VersionID  *string `json:"version_id"`
	BodySHA256 string  `json:"body_sha256"`
	Title      string  `json:"title"`
	SourceKind string  `json:"source_kind"`
	URL        string  `json:"url"`
}
type ImportStoryReq struct {
	SourceKind   string  `json:"source_kind"`
	AccountID    string  `json:"account_id"`
	SourceKey    string  `json:"source_key"`
	CWD          *string `json:"cwd"`
	WatchEnabled *bool   `json:"watch_enabled"`
}
type FetchedSource struct {
	Title, URL, BodyMD string
	RawJSON, IssueType *string
}

func invalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }
func (s *Service) AuthorizeAccountID(ctx context.Context, id string, user identity.User) error {
	account, e := s.issues.GetAccount(ctx, id)
	if e != nil {
		return e
	}
	return auth.AuthorizeOwner(account, user)
}
func (s *Service) AuthorizeStoryAccount(ctx context.Context, id string, user identity.User) error {
	story, e := s.repo.GetStory(ctx, id)
	if e != nil {
		return e
	}
	if story.AccountID == "" {
		return nil
	}
	return s.AuthorizeAccountID(ctx, story.AccountID, user)
}
func (s *Service) StoryDetail(ctx context.Context, id string) (out ProductStoryDetail, err error) {
	out.Story, err = s.repo.GetStory(ctx, id)
	if err != nil {
		return
	}
	if out.Story.SourceKind == "draft" {
		out.Source, err = s.repo.LatestVersionOfKind(ctx, id, "draft")
	} else {
		out.Source, err = s.repo.LatestSourceVersion(ctx, id)
	}
	if err != nil {
		return
	}
	out.Counts.Versions, err = s.repo.CountVersions(ctx, id)
	if err != nil {
		return
	}
	analyses, e := s.repo.ListAnalyses(ctx, id)
	if e != nil {
		return out, e
	}
	questions, e := s.repo.ListQuestions(ctx, id)
	if e != nil {
		return out, e
	}
	notes, e := s.repo.ListNotes(ctx, id)
	if e != nil {
		return out, e
	}
	out.Counts.Analyses = int64(len(analyses))
	out.Counts.Notes = int64(len(notes))
	for _, q := range questions {
		if q.Status == "open" {
			out.Counts.OpenQuestions++
		}
	}
	out.Counts.Testcases, err = s.repo.CountTestcasesForStory(ctx, id)
	if err != nil {
		return
	}
	out.SwarmLink, err = s.repo.SwarmLinkForStory(ctx, id)
	return
}
func (s *Service) recordImport(ctx context.Context, workspace string, req ImportStoryReq, user string, src FetchedSource) (ProductStoryDetail, error) {
	story, e := s.repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: workspace, SourceKind: req.SourceKind, AccountID: req.AccountID, SourceKey: req.SourceKey, Title: src.Title, URL: src.URL, IssueType: src.IssueType, Stage: "imported", CWD: req.CWD, TreeKind: "story", CreatedBy: user})
	if e != nil {
		return ProductStoryDetail{}, e
	}
	if req.WatchEnabled != nil && *req.WatchEnabled {
		if _, e = s.repo.UpdateStory(ctx, story.ID, productrepo.StoryPatch{WatchEnabled: req.WatchEnabled}); e != nil {
			return ProductStoryDetail{}, e
		}
	}
	if _, e = s.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "source", Title: src.Title, BodyMD: src.BodyMD, RawJSON: src.RawJSON, CreatedBy: user}); e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "source", Kind: "imported", Summary: "Imported " + req.SourceKind + " " + req.SourceKey, ActorID: &user}); e != nil {
		return ProductStoryDetail{}, e
	}
	return s.StoryDetail(ctx, story.ID)
}
func (s *Service) BestContentVersion(ctx context.Context, id string) (*productrepo.ProductStoryVersion, error) {
	versions, e := s.repo.ListVersions(ctx, id)
	if e != nil {
		return nil, e
	}
	for _, kind := range []string{"suggested", "draft", "source"} {
		for _, v := range versions {
			if v.Kind == kind {
				full, e := s.repo.GetVersion(ctx, v.ID)
				if e != nil {
					return nil, e
				}
				return &full, nil
			}
		}
	}
	return nil, nil
}
func (s *Service) PublicationSnapshot(ctx context.Context, id string) (productrepo.ProductStory, string, ReviewedContent, error) {
	story, e := s.repo.GetStory(ctx, id)
	if e != nil {
		return story, "", ReviewedContent{}, e
	}
	v, e := s.BestContentVersion(ctx, id)
	if e != nil {
		return story, "", ReviewedContent{}, e
	}
	body := ""
	var versionID *string
	if v != nil {
		body = v.BodyMD
		versionID = &v.ID
	}
	digest := sha256.Sum256([]byte(body))
	reviewed := ReviewedContent{VersionID: versionID, BodySHA256: hex.EncodeToString(digest[:]), Title: story.Title, SourceKind: story.SourceKind, URL: story.URL}
	return story, body, reviewed, nil
}
func equalOptional(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func (s *Service) reviewedPublication(ctx context.Context, id string, reviewed *ReviewedContent) (productrepo.ProductStory, string, error) {
	stale := core.Error{Kind: core.Conflict, Detail: "The publication preview is missing or has changed. Reload the preview and review it before publishing."}
	if reviewed == nil {
		return productrepo.ProductStory{}, "", stale
	}
	story, body, actual, e := s.PublicationSnapshot(ctx, id)
	if e != nil {
		return story, "", e
	}
	if !equalOptional(reviewed.VersionID, actual.VersionID) || reviewed.BodySHA256 != actual.BodySHA256 || reviewed.Title != actual.Title || reviewed.SourceKind != actual.SourceKind || reviewed.URL != actual.URL {
		return story, "", stale
	}
	return story, body, nil
}
func ValidateTreeKind(kind string) (string, error) {
	switch k := strings.TrimSpace(kind); k {
	case "":
		return "story", nil
	case "story", "epic", "doc":
		return k, nil
	default:
		return "", invalid("unknown tree_kind " + rustdebug.Quote(k) + " (expected story | epic | doc)")
	}
}
func (s *Service) CreateDraft(ctx context.Context, workspace, user string, title *string) (ProductStoryDetail, error) {
	return s.CreateDraftInTree(ctx, workspace, user, title, "story", nil, "")
}
func (s *Service) CreateDraftInTree(ctx context.Context, workspace, user string, title *string, kind string, parent *string, folder string) (ProductStoryDetail, error) {
	draftTitle := "Untitled draft"
	if title != nil {
		draftTitle = *title
	}
	kind, e := ValidateTreeKind(kind)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	if parent != nil {
		if e = s.ValidateParent(ctx, *parent, nil); e != nil {
			return ProductStoryDetail{}, e
		}
	}
	story, e := s.repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: workspace, SourceKind: "draft", Title: draftTitle, Stage: "draft", ParentID: parent, TreeKind: kind, Folder: strings.TrimSpace(folder), CreatedBy: user})
	if e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "draft", Title: draftTitle, CreatedBy: user}); e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "source", Kind: "draft_created", Summary: "Draft created: " + draftTitle, ActorID: &user}); e != nil {
		return ProductStoryDetail{}, e
	}
	return s.StoryDetail(ctx, story.ID)
}
func (s *Service) CreateChild(ctx context.Context, parent, user string, title *string, kind, folder string) (ProductStoryDetail, error) {
	if kind == "epic" {
		return ProductStoryDetail{}, invalid("a child cannot be an epic (one level of nesting)")
	}
	p, e := s.repo.GetStory(ctx, parent)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	return s.CreateDraftInTree(ctx, p.WorkspaceID, user, title, kind, &parent, folder)
}
func (s *Service) ValidateParent(ctx context.Context, parent string, child *string) error {
	if child != nil && *child == parent {
		return invalid("a story cannot be its own parent")
	}
	p, e := s.repo.GetStory(ctx, parent)
	if e != nil {
		return invalid("parent story " + parent + " not found")
	}
	if p.ParentID != nil {
		return invalid("parent is itself a child — epics nest one level only")
	}
	if child != nil {
		kids, e := s.repo.GetChildren(ctx, *child)
		if e != nil {
			return e
		}
		if len(kids) > 0 {
			return invalid("this story has children and cannot be moved under an epic")
		}
	}
	return nil
}
func (s *Service) UpdateDraftBody(ctx context.Context, id, title, body, user string) (ProductStoryDetail, error) {
	versions, e := s.repo.ListVersions(ctx, id)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	var versionID string
	for _, v := range versions {
		if v.Kind == "draft" {
			versionID = v.ID
			break
		}
	}
	if versionID == "" {
		v, e := s.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: id, Kind: "draft", Title: title, BodyMD: body, CreatedBy: user})
		if e != nil {
			return ProductStoryDetail{}, e
		}
		versionID = v.ID
	}
	if _, e = s.repo.UpdateVersionBody(ctx, versionID, title, body); e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.repo.UpdateStory(ctx, id, productrepo.StoryPatch{Title: &title}); e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: id, Section: "source", Kind: "draft_edited", Summary: "Draft edited: " + title, ActorID: &user}); e != nil {
		return ProductStoryDetail{}, e
	}
	return s.StoryDetail(ctx, id)
}
