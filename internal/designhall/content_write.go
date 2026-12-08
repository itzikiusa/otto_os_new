package designhall

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"path/filepath"
	"strings"
)

var versionKinds = []string{"autosave", "named", "agent", "import", "sync", "restore"}
var authorKinds = []string{"user", "agent", "system"}

func (s *Service) CommitBytes(ctx context.Context, a DesignArtifact, b []byte, o SaveOptions) (SaveResult, error) {
	g, e := s.lockPublication(ctx, a.ID)
	if e != nil {
		return SaveResult{}, e
	}
	defer g.Release()
	return s.commitBytesLocked(ctx, a, b, o)
}
func (s *Service) commitBytesLocked(ctx context.Context, a DesignArtifact, b []byte, o SaveOptions) (SaveResult, error) {
	a, e := s.store.RequireArtifact(ctx, a.ID)
	if e != nil {
		return SaveResult{}, e
	}
	head := ""
	if a.HeadVersionID != nil {
		head = *a.HeadVersionID
	}
	if o.Base != nil && head != *o.Base {
		return SaveResult{}, core.Error{Kind: core.Conflict, Detail: "design artifact " + a.ID + " changed; reload before saving"}
	}
	spec := Spec(a.Format)
	if spec == nil {
		return SaveResult{}, formatError(a.Format)
	}
	if o.Validate {
		if e = ValidateContent(*spec, b); e != nil {
			return SaveResult{}, e
		}
	}
	sha := SHA256Hex(b)
	if !inStrings(o.Kind, versionKinds) {
		return SaveResult{}, invalidContent("unknown version kind " + rustdebug.Quote(o.Kind))
	}
	if !inStrings(o.Author.Kind, authorKinds) {
		return SaveResult{}, invalidContent("unknown author kind " + rustdebug.Quote(o.Author.Kind))
	}
	provenance, e := BoundJSON(o.Provenance, MaxProvenanceBytes, "provenance")
	if e != nil {
		return SaveResult{}, e
	}
	message := takeChars(strings.TrimSpace(o.Message), 2000)
	var prev *DesignVersion
	if a.HeadVersionID != nil {
		prev, e = s.store.GetVersion(ctx, *a.HeadVersionID)
		if e != nil {
			return SaveResult{}, e
		}
	}
	if !o.Force && prev != nil && prev.BlobSHA256 == sha {
		if o.Base != nil && *o.Base != prev.ID {
			return SaveResult{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("design artifact %s changed: head is %s; reload before saving", a.ID, prev.ID)}
		}
		return SaveResult{Artifact: a, Version: *prev, Links: emptyLinkReport()}, nil
	}
	guard, e := s.blobs.ReferenceGuard(ctx)
	if e != nil {
		return SaveResult{}, e
	}
	stored, e := s.blobs.putHashed(ctx, b, sha)
	if e != nil {
		guard.Release()
		return SaveResult{}, e
	}
	version, e := s.store.CommitVersion(ctx, NewVersion{ArtifactID: a.ID, BlobSHA256: stored, SizeBytes: int64(len(b)), Kind: o.Kind, Branch: "main", AuthorKind: o.Author.Kind, AuthorID: o.Author.ID, SessionID: o.Author.SessionID, Message: message, Provenance: provenance}, o.Base)
	guard.Release()
	if e != nil {
		return SaveResult{}, e
	}
	if path := s.WorkFile(a); path != nil {
		_ = os.MkdirAll(filepath.Dir(*path), 0777)
		temp := filepath.Join(filepath.Dir(*path), ".otto-save-"+core.NewID())
		err := os.WriteFile(temp, b, 0666)
		if err == nil {
			err = os.Rename(temp, *path)
		}
		if err != nil {
			_ = os.Remove(temp)
			slog.Warn("design working copy not written", "artifact", a.ID, "error", err)
		}
	}
	a, e = s.store.RequireArtifact(ctx, a.ID)
	if e != nil {
		return SaveResult{}, e
	}
	links, e := s.Reindex(ctx, a, version, b)
	if e != nil {
		slog.Warn("design link/search reindex failed", "artifact", a.ID, "error", e)
		links = emptyLinkReport()
	}
	if prev != nil && prev.AuthorKind == "agent" && o.Author.Kind == "user" && chronotime.Now().Sub(prev.CreatedAt).NumSeconds() <= 7200 {
		old, err := s.blobs.Get(ctx, prev.BlobSHA256)
		if err != nil {
			old = nil
		}
		summary := SummarizeDiff(spec.Encoding, old, b)
		p := orderedjson.New()
		p.Set("agent_version_id", prev.ID)
		p.Set("agent_session_id", prev.SessionID)
		p.Set("user_version_id", version.ID)
		p.Set("format", a.Format)
		sv, _ := orderedjson.Decode(summary)
		p.Set("summary", sv)
		payload, _ := orderedjson.Marshal(p)
		_, _ = s.recordSignalRow(ctx, NewSignal{WorkspaceID: a.WorkspaceID, ArtifactID: a.ID, VersionID: &version.ID, Kind: "edit_after_draft", ActorKind: "user", ActorID: o.Author.ID, Payload: payload})
	}
	s.emit(events.DesignArtifactUpdated{WorkspaceID: a.WorkspaceID, ArtifactID: a.ID, Format: a.Format, Change: o.Change, VersionID: &version.ID, Content: EventContent(*spec, b)})
	s.notifyConsumers(ctx, a, &version.ID, "target_updated", ptr("follow_latest"))
	return SaveResult{Artifact: a, Version: version, Created: true, Links: links}, nil
}
func (s *Service) CommitNamed(ctx context.Context, a DesignArtifact, content []byte, base *string, author Author, message string, provenance json.RawMessage) (SaveResult, error) {
	if strings.TrimSpace(message) == "" {
		return SaveResult{}, invalidContent("a named version needs a message")
	}
	g, e := s.lockPublication(ctx, a.ID)
	if e != nil {
		return SaveResult{}, e
	}
	defer g.Release()
	a, e = s.store.RequireArtifact(ctx, a.ID)
	if e != nil {
		return SaveResult{}, e
	}
	b := content
	if b == nil {
		b, e = s.WorkingBytes(ctx, a)
		if e != nil {
			return SaveResult{}, e
		}
	}
	kind := "named"
	if author.Kind == "agent" {
		kind = "agent"
	}
	return s.commitBytesLocked(ctx, a, b, SaveOptions{Base: base, Kind: kind, Author: author, Message: message, Provenance: provenance, Force: true, Validate: true, Change: "content"})
}
func ptr(s string) *string { return &s }
func (s *Service) CreateArtifact(ctx context.Context, in CreateInput) (SaveResult, error) {
	spec := Spec(in.Format)
	if spec == nil {
		return SaveResult{}, formatError(in.Format)
	}
	studio := spec.Studio
	if in.Studio != nil {
		studio = *in.Studio
	}
	if !ValidStudio(studio) {
		return SaveResult{}, invalidContent("unknown studio " + rustdebug.Quote(studio))
	}
	title, e := CleanTitle(in.Title)
	if e != nil {
		return SaveResult{}, e
	}
	tags := CleanTags(in.Tags)
	meta, e := BoundJSON(in.Meta, MaxMetaBytes, "meta")
	if e != nil {
		return SaveResult{}, e
	}
	if in.ProjectID != nil {
		p, e := s.store.GetProject(ctx, *in.ProjectID)
		if e != nil {
			return SaveResult{}, e
		}
		if p == nil {
			return SaveResult{}, core.Error{Kind: core.NotFound, Detail: "design project " + *in.ProjectID}
		}
		if p.WorkspaceID != in.WorkspaceID {
			return SaveResult{}, invalidContent("the project belongs to another workspace")
		}
	}
	var sourceArtifact *DesignArtifact
	var sourceVersion *DesignVersion
	if in.DerivedFrom != nil {
		src, e := s.store.RequireArtifact(ctx, in.DerivedFrom.ArtifactID)
		if e != nil {
			return SaveResult{}, e
		}
		vid := in.DerivedFrom.VersionID
		if vid == nil {
			vid = src.ApprovedVersionID
		}
		if vid == nil {
			vid = src.HeadVersionID
		}
		if vid == nil {
			return SaveResult{}, invalidContent("the fork source has no version yet")
		}
		v, e := s.store.GetVersion(ctx, *vid)
		if e != nil {
			return SaveResult{}, e
		}
		if v == nil || v.ArtifactID != src.ID {
			return SaveResult{}, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("version %s of %s", *vid, src.ID)}
		}
		if in.Content == nil && src.Format != spec.Name {
			return SaveResult{}, invalidContent(fmt.Sprintf("a fork keeps its source's format (%s), not %s", src.Format, spec.Name))
		}
		sourceArtifact = &src
		sourceVersion = v
	}
	b := in.Content
	if b == nil {
		if sourceVersion != nil {
			b, e = s.blobs.Get(ctx, sourceVersion.BlobSHA256)
			if e != nil {
				return SaveResult{}, e
			}
		} else {
			b = DefaultContent(*spec)
			if b == nil {
				return SaveResult{}, invalidContent(spec.Name + " artifacts need content")
			}
		}
	}
	if in.Validate {
		if e = ValidateContent(*spec, b); e != nil {
			return SaveResult{}, e
		}
	}
	id := core.NewID()
	var sourceKind, sourceID *string
	if in.Source != nil {
		sourceKind = &in.Source.Kind
		sourceID = &in.Source.ID
	}
	e = s.store.InsertArtifact(ctx, NewArtifactRow{ID: id, ProjectID: in.ProjectID, WorkspaceID: in.WorkspaceID, Studio: studio, Format: spec.Name, Mime: spec.MIME, Title: title, Status: "draft", Tags: tags, Meta: meta, SourceKind: sourceKind, SourceID: sourceID, CreatedBy: in.CreatedBy, CreatedByKind: in.Author.Kind, CreatedSessionID: in.Author.SessionID, CreatedAt: in.CreatedAt})
	if e != nil {
		return SaveResult{}, e
	}
	artifact, e := s.store.RequireArtifact(ctx, id)
	if e != nil {
		return SaveResult{}, e
	}
	provenance := json.RawMessage(`{}`)
	if sourceVersion != nil {
		o := orderedjson.New()
		f := orderedjson.New()
		f.Set("artifact_id", sourceArtifact.ID)
		f.Set("version_id", sourceVersion.ID)
		f.Set("seq", sourceVersion.Seq)
		o.Set("fork", f)
		provenance, _ = orderedjson.Marshal(o)
	}
	kind := "named"
	if in.VersionKind != nil {
		kind = *in.VersionKind
	}
	message := "Created"
	if sourceVersion != nil {
		message = fmt.Sprintf("Forked from %s v%d", sourceArtifact.Title, sourceVersion.Seq)
	}
	if in.Message != nil {
		message = *in.Message
	}
	saved, e := s.CommitBytes(ctx, artifact, b, SaveOptions{Base: ptr(""), Kind: kind, Author: in.Author, Message: message, Provenance: provenance, Force: true, Change: "created"})
	if e != nil {
		_, _ = s.store.DeleteArtifact(ctx, id)
		return SaveResult{}, e
	}
	touched := false
	if in.StoryID != nil {
		ws, e := s.store.StoryWorkspace(ctx, *in.StoryID)
		if e != nil {
			return SaveResult{}, e
		}
		if ws != nil {
			_, _ = s.store.InsertLink(ctx, explicitLink(id, "story", *in.StoryID, "implements", "follow_latest", nil, in.CreatedBy))
			touched = true
		}
	}
	if sourceVersion != nil {
		_, _ = s.store.InsertLink(ctx, explicitLink(id, "artifact", sourceArtifact.ID, "derived_from", "pinned", &sourceVersion.ID, in.CreatedBy))
		touched = true
	}
	if touched {
		saved.Artifact, e = s.store.RequireArtifact(ctx, id)
		if e != nil {
			return SaveResult{}, e
		}
		s.RefreshSearch(ctx, saved.Artifact)
	}
	return saved, nil
}
func explicitLink(src, kind, dst, rel, policy string, pinned *string, user string) NewLink {
	return NewLink{SrcArtifactID: src, DstKind: kind, DstID: dst, Rel: rel, Policy: policy, PinnedVersionID: pinned, Origin: "explicit", Meta: json.RawMessage(`{}`), CreatedBy: user}
}
func (s *Service) recordSignalRow(ctx context.Context, n NewSignal) (DesignSignal, error) {
	sig, e := s.store.InsertSignal(ctx, n)
	if e != nil {
		return sig, e
	}
	s.emit(events.DesignLearningUpdate{WorkspaceID: sig.WorkspaceID, Kind: sig.Kind, SignalID: &sig.ID, ArtifactID: &sig.ArtifactID})
	return sig, nil
}
