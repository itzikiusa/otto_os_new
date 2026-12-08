package designhall

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
)

const MaxThumbBytes = 2 * 1024 * 1024

// Pointer fields preserve source Option distinctions. These are service inputs;
// HTTP extractors and host authorization are deliberately separate boundaries.
type UpdateArtifactInput struct {
	Title, ProjectID, Studio, Status *string
	Tags                             *[]string
	Meta                             *json.RawMessage
	ThumbB64                         *string
}

func (s *Service) Approve(ctx context.Context, id string, selector *string, actor Author) (DesignArtifact, error) {
	g, e := s.lockPublication(ctx, id)
	if e != nil {
		return DesignArtifact{}, e
	}
	defer g.Release()
	a, e := s.store.RequireArtifact(ctx, id)
	if e != nil {
		return a, e
	}
	vid := selector
	if vid == nil {
		vid = a.HeadVersionID
		if vid == nil {
			return a, invalidContent("the artifact has no version to approve")
		}
	}
	v, e := s.ResolveVersion(ctx, a, *vid)
	if e != nil {
		return a, e
	}
	if e = s.store.SetApproved(ctx, a.ID, v.ID, "approved"); e != nil {
		return a, e
	}
	updated, e := s.store.RequireArtifact(ctx, a.ID)
	if e != nil {
		return updated, e
	}
	payload := orderedjson.New()
	payload.Set("from", a.Status)
	payload.Set("to", "approved")
	payload.Set("seq", v.Seq)
	raw, _ := orderedjson.Marshal(payload)
	_, _ = s.recordSignalRow(ctx, NewSignal{WorkspaceID: a.WorkspaceID, ArtifactID: a.ID, VersionID: &v.ID, Kind: "status_change", ActorKind: actor.Kind, ActorID: actor.ID, SessionID: actor.SessionID, Payload: raw})
	s.emit(events.DesignArtifactUpdated{WorkspaceID: updated.WorkspaceID, ArtifactID: updated.ID, Format: updated.Format, Change: "approved", VersionID: &v.ID})
	s.notifyConsumers(ctx, updated, &v.ID, "target_approved", ptr("follow_approved"))
	return updated, nil
}
func (s *Service) UpdateMeta(ctx context.Context, id string, in UpdateArtifactInput, actor Author) (DesignArtifact, error) {
	g, e := s.lockPublication(ctx, id)
	if e != nil {
		return DesignArtifact{}, e
	}
	defer g.Release()
	a, e := s.store.RequireArtifact(ctx, id)
	if e != nil {
		return a, e
	}
	previousStatus := a.Status
	if in.Title != nil {
		a.Title, e = CleanTitle(*in.Title)
		if e != nil {
			return a, e
		}
	}
	if in.ProjectID != nil {
		if *in.ProjectID == "" {
			a.ProjectID = nil
		} else {
			p, e := s.store.GetProject(ctx, *in.ProjectID)
			if e != nil {
				return a, e
			}
			if p == nil {
				return a, core.Error{Kind: core.NotFound, Detail: "design project " + *in.ProjectID}
			}
			if p.WorkspaceID != a.WorkspaceID {
				return a, invalidContent("the project belongs to another workspace")
			}
			a.ProjectID = in.ProjectID
		}
	}
	if in.Studio != nil {
		if !ValidStudio(*in.Studio) {
			return a, invalidContent("unknown studio " + rustdebug.Quote(*in.Studio))
		}
		a.Studio = *in.Studio
	}
	if in.Status != nil {
		if !inStrings(*in.Status, []string{"draft", "review", "approved", "shipped", "archived"}) {
			return a, invalidContent("unknown status " + rustdebug.Quote(*in.Status))
		}
		if *in.Status == "approved" && a.ApprovedVersionID == nil {
			return a, invalidContent("approve a version first (POST …/approve)")
		}
		a.Status = *in.Status
	}
	if in.Tags != nil {
		a.Tags = CleanTags(*in.Tags)
	}
	if in.Meta != nil {
		a.Meta, e = MergeMeta(a.Meta, *in.Meta)
		if e != nil {
			return a, e
		}
		a.Meta, e = BoundJSON(a.Meta, MaxMetaBytes, "meta")
		if e != nil {
			return a, e
		}
	}
	previousThumb := a.ThumbBlob
	var reference *BlobGuard
	defer func() {
		if reference != nil {
			reference.Release()
		}
	}()
	if in.ThumbB64 != nil {
		b, e := DecodeContent(nil, in.ThumbB64)
		if e != nil {
			return a, e
		}
		if len(b) > MaxThumbBytes {
			return a, core.Error{Kind: core.PayloadTooLarge, Detail: "thumbnail exceeds 2 MB"}
		}
		if e = ValidateContent(*Spec("png"), b); e != nil {
			return a, e
		}
		reference, e = s.blobs.ReferenceGuard(ctx)
		if e != nil {
			return a, e
		}
		sha, e := s.blobs.Put(ctx, b)
		if e != nil {
			return a, e
		}
		a.ThumbBlob = &sha
	}
	updated, e := s.store.WriteArtifactMeta(ctx, a)
	if e != nil {
		return updated, e
	}
	if reference != nil {
		reference.Release()
		reference = nil
	}
	if previousThumb != nil && (updated.ThumbBlob == nil || *updated.ThumbBlob != *previousThumb) {
		_, _ = s.gcBlobs(ctx, []string{*previousThumb})
	}
	if updated.Status != previousStatus {
		kind := "status_change"
		payload := orderedjson.New()
		payload.Set("from", previousStatus)
		version := updated.ApprovedVersionID
		if version == nil {
			version = updated.HeadVersionID
		}
		if updated.Status == "shipped" {
			kind = "shipped"
			payload.Set("version_id", version)
		} else {
			payload.Set("to", updated.Status)
		}
		raw, _ := orderedjson.Marshal(payload)
		_, _ = s.recordSignalRow(ctx, NewSignal{WorkspaceID: updated.WorkspaceID, ArtifactID: updated.ID, VersionID: version, Kind: kind, ActorKind: actor.Kind, ActorID: actor.ID, SessionID: actor.SessionID, Payload: raw})
	}
	s.RefreshSearchMeta(ctx, updated)
	change := "meta"
	if updated.Status == "archived" && previousStatus != "archived" {
		change = "archived"
	}
	s.emit(events.DesignArtifactUpdated{WorkspaceID: updated.WorkspaceID, ArtifactID: updated.ID, Format: updated.Format, Change: change})
	return updated, nil
}
func ThumbMIME(b []byte) *string {
	if len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n" {
		return ptr("image/png")
	}
	if len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		return ptr("image/webp")
	}
	return nil
}
func (s *Service) SetThumbnail(ctx context.Context, a DesignArtifact, b []byte) (DesignArtifact, error) {
	if len(b) == 0 {
		return DesignArtifact{}, invalidContent("the thumbnail is empty")
	}
	if len(b) > MaxThumbBytes {
		return DesignArtifact{}, core.Error{Kind: core.PayloadTooLarge, Detail: fmt.Sprintf("thumbnail is %d bytes (cap %d)", len(b), MaxThumbBytes)}
	}
	if ThumbMIME(b) == nil {
		return DesignArtifact{}, core.Error{Kind: core.UnsupportedMedia, Detail: "a thumbnail must be a PNG or WebP image"}
	}
	g, e := s.lockPublication(ctx, a.ID)
	if e != nil {
		return a, e
	}
	defer g.Release()
	a, e = s.store.RequireArtifact(ctx, a.ID)
	if e != nil {
		return a, e
	}
	reference, e := s.blobs.ReferenceGuard(ctx)
	if e != nil {
		return a, e
	}
	defer reference.Release()
	sha, e := s.blobs.Put(ctx, b)
	if e != nil {
		return a, e
	}
	if a.ThumbBlob != nil && *a.ThumbBlob == sha {
		return a, nil
	}
	if e = s.store.SetThumbBlob(ctx, a.ID, sha); e != nil {
		return a, e
	}
	reference.Release()
	if a.ThumbBlob != nil && IsSHA(*a.ThumbBlob) {
		gc, e := s.blobs.GCGuard(ctx)
		if e != nil {
			return a, e
		}
		used, e := s.store.BlobInUse(ctx, *a.ThumbBlob)
		if e == nil && !used {
			_, _ = s.blobs.Remove(ctx, *a.ThumbBlob)
		}
		gc.Release()
	}
	updated, e := s.store.RequireArtifact(ctx, a.ID)
	if e != nil {
		return updated, e
	}
	s.emit(events.DesignArtifactUpdated{WorkspaceID: updated.WorkspaceID, ArtifactID: updated.ID, Format: updated.Format, Change: "thumbnail"})
	return updated, nil
}
