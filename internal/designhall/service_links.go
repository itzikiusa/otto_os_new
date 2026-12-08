package designhall

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/rustdebug"
	"strings"
)

type CreateLinkInput struct {
	Rel, DstKind, DstID                       string
	DstNode, SrcNode, Policy, PinnedVersionID *string
	Meta                                      json.RawMessage
}

var linkRelations = []string{"embeds", "uses_component", "uses_tokens", "describes", "derived_from", "references", "implements", "variant_of", "resized_from", "published_as", "exported_to", "created_in"}
var destinationKinds = []string{"artifact", "story", "session", "swarm_project", "vault_note", "pr", "url", "attachment", "publish"}

func (s *Service) CreateLink(ctx context.Context, src DesignArtifact, in CreateLinkInput, actor Author) (DesignLink, error) {
	if !inStrings(in.Rel, linkRelations) {
		return DesignLink{}, invalidContent("unknown rel " + rustdebug.Quote(in.Rel))
	}
	if !inStrings(in.DstKind, destinationKinds) {
		return DesignLink{}, invalidContent("unknown dst_kind " + rustdebug.Quote(in.DstKind))
	}
	var g *PublicationGuard
	var e error
	if renderRelation(in.Rel) {
		g, e = s.lockPublication(ctx, "__render_graph__")
		if e != nil {
			return DesignLink{}, e
		}
		defer func() {
			if g != nil {
				g.Release()
			}
		}()
	}
	dst := strings.TrimSpace(in.DstID)
	if dst == "" || len(dst) > 2048 {
		return DesignLink{}, invalidContent("dst_id must be 1..=2048 chars")
	}
	srcNode, dstNode := "", ""
	if in.SrcNode != nil {
		srcNode = *in.SrcNode
	}
	if in.DstNode != nil {
		dstNode = *in.DstNode
	}
	if len(srcNode) > 128 || len(dstNode) > 128 {
		return DesignLink{}, invalidContent("node ids are capped at 128 chars")
	}
	policy := DefaultLinkPolicy(in.Rel)
	if in.Policy != nil {
		policy = *in.Policy
	}
	if !inStrings(policy, []string{"follow_approved", "follow_latest", "pinned"}) {
		return DesignLink{}, invalidContent("unknown policy " + rustdebug.Quote(policy))
	}
	pinned := in.PinnedVersionID
	switch in.DstKind {
	case "artifact":
		t, e := s.store.RequireArtifact(ctx, dst)
		if e != nil {
			return DesignLink{}, e
		}
		if pinned != nil {
			v, e := s.ResolveVersion(ctx, t, *pinned)
			if e != nil {
				return DesignLink{}, e
			}
			pinned = &v.ID
		} else if policy == "pinned" {
			pinned = t.ApprovedVersionID
			if pinned == nil {
				pinned = t.HeadVersionID
			}
		}
		if renderRelation(in.Rel) {
			adj, e := s.store.RenderAdjacency(ctx, []string{t.ID}, adjacencyCap)
			if e != nil {
				return DesignLink{}, e
			}
			if t.ID == src.ID || Reaches(adj, t.ID, src.ID, adjacencyCap) {
				return DesignLink{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("linking %s %s %s would create a render cycle", src.ID, in.Rel, t.ID)}
			}
		}
	case "story":
		ws, e := s.store.StoryWorkspace(ctx, dst)
		if e != nil {
			return DesignLink{}, e
		}
		if ws == nil {
			return DesignLink{}, core.Error{Kind: core.NotFound, Detail: "product story " + dst}
		}
	case "url":
		if !strings.HasPrefix(dst, "https://") && !strings.HasPrefix(dst, "http://") {
			return DesignLink{}, invalidContent("url links must be http(s)")
		}
	}
	meta, e := BoundJSON(in.Meta, MaxSignalPayloadBytes, "link meta")
	if e != nil {
		return DesignLink{}, e
	}
	link, e := s.store.InsertLink(ctx, NewLink{SrcArtifactID: src.ID, SrcNode: srcNode, DstKind: in.DstKind, DstID: dst, DstNode: dstNode, Rel: in.Rel, Policy: policy, PinnedVersionID: pinned, Origin: "explicit", Meta: meta, CreatedBy: actor.ID})
	if e != nil {
		return link, e
	}
	if g != nil {
		g.Release()
		g = nil
	}
	var target *string
	if link.DstKind == "artifact" {
		target = &link.DstID
	}
	s.emit(events.DesignLinkUpdated{WorkspaceID: src.WorkspaceID, ArtifactID: src.ID, LinkID: &link.ID, TargetArtifactID: target, TargetVersionID: link.PinnedVersionID, Reason: "created"})
	if link.DstKind == "story" {
		s.RefreshSearchMeta(ctx, src)
	}
	return link, nil
}
func (s *Service) DeleteLink(ctx context.Context, src DesignArtifact, id string) error {
	link, e := s.store.GetLink(ctx, id)
	if e != nil {
		return e
	}
	if link == nil || link.SrcArtifactID != src.ID {
		return core.Error{Kind: core.NotFound, Detail: "design link " + id}
	}
	if link.Origin == "extracted" {
		return core.Error{Kind: core.Conflict, Detail: "this link is extracted from the document — edit the document to remove the reference"}
	}
	if e = s.store.DeleteLink(ctx, link.ID); e != nil {
		return e
	}
	var target *string
	if link.DstKind == "artifact" {
		target = &link.DstID
	}
	s.emit(events.DesignLinkUpdated{WorkspaceID: src.WorkspaceID, ArtifactID: src.ID, LinkID: &link.ID, TargetArtifactID: target, Reason: "deleted"})
	if link.DstKind == "story" {
		s.RefreshSearchMeta(ctx, src)
	}
	return nil
}
