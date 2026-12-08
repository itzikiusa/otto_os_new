package designhall

import (
	"context"
	"encoding/json"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"strings"
)

func renderRelation(rel string) bool {
	return rel == "embeds" || rel == "uses_component" || rel == "uses_tokens"
}
func (s *Service) Reindex(ctx context.Context, a DesignArtifact, version DesignVersion, b []byte) (LinkReport, error) {
	ex := Extract(a.Format, b)
	g, e := s.lockPublication(ctx, "__render_graph__")
	if e != nil {
		return emptyLinkReport(), e
	}
	defer func() {
		if g != nil {
			g.Release()
		}
	}()
	report := emptyLinkReport()
	links := []NewLink{}
	candidates := []string{}
	for _, r := range ex.Refs {
		if renderRelation(r.Rel) {
			if r.Target.URI != nil {
				candidates = append(candidates, r.Target.URI.ArtifactID)
			} else if r.Target.LegacyID != nil {
				candidates = append(candidates, *r.Target.LegacyID)
			}
		}
	}
	adj := Adjacency{}
	if len(candidates) > 0 {
		adj, e = s.store.RenderAdjacency(ctx, candidates, adjacencyCap)
		if e != nil {
			return report, e
		}
	}
	cache := map[string]map[string]bool{}
	for _, r := range ex.Refs {
		srcNode := ""
		if r.SrcNode != nil {
			srcNode = *r.SrcNode
		}
		var target *DesignArtifact
		uriText, dstNode, policy, broken := "", "", "", ""
		var pinned *string
		switch {
		case r.Target.Malformed != nil:
			report.Broken = append(report.Broken, BrokenRef{URI: *r.Target.Malformed, SrcNode: r.SrcNode, Reason: "malformed"})
			continue
		case r.Target.LegacyID != nil:
			aid := *r.Target.LegacyID
			target, e = s.store.GetArtifact(ctx, aid)
			if e != nil {
				return report, e
			}
			if target == nil {
				target, e = s.store.FindBySource(ctx, "product_attachment", aid)
				if e != nil {
					return report, e
				}
			}
			if target == nil {
				links = append(links, NewLink{SrcArtifactID: a.ID, SrcVersionID: &version.ID, SrcNode: srcNode, DstKind: "attachment", DstID: aid, Rel: r.Rel, Policy: "follow_latest", Origin: "extracted", Meta: json.RawMessage(`{}`), CreatedBy: version.AuthorID})
				continue
			}
			uriText = "attachment:" + aid
			policy = DefaultLinkPolicy(r.Rel)
		case r.Target.URI != nil:
			u := r.Target.URI
			target, e = s.store.GetArtifact(ctx, u.ArtifactID)
			if e != nil {
				return report, e
			}
			if target == nil {
				broken = "missing_artifact"
			} else if u.Version.Kind == VersionSeq {
				v, e := s.store.GetVersionBySeq(ctx, target.ID, u.Version.Seq)
				if e != nil {
					return report, e
				}
				if v != nil {
					pinned = &v.ID
				} else {
					broken = "missing_version"
				}
			}
			uriText = u.String()
			if u.Node != nil {
				dstNode = *u.Node
			}
			policy = u.PolicyFor(r.Rel)
		default:
			continue
		}
		dstID := ""
		if target != nil {
			dstID = target.ID
		} else if r.Target.URI != nil {
			dstID = r.Target.URI.ArtifactID
		} else {
			continue
		}
		if target != nil {
			if broken == "" && dstNode != "" {
				vid := pinned
				if vid == nil {
					vid = target.ApprovedVersionID
				}
				if vid == nil {
					vid = target.HeadVersionID
				}
				if vid != nil {
					ids, cached := cache[*vid]
					if !cached {
						v, e := s.store.GetVersion(ctx, *vid)
						if e != nil {
							return report, e
						}
						if v != nil {
							if bytes, e := s.blobs.Get(ctx, v.BlobSHA256); e == nil {
								ids = NodeIDs(target.Format, bytes)
							}
						}
						cache[*vid] = ids
					}
					if ids != nil && !ids[dstNode] {
						broken = "missing_node"
					}
				}
			}
			if renderRelation(r.Rel) {
				if target.ID == a.ID || Reaches(adj, target.ID, a.ID, adjacencyCap) {
					report.Cycles = append(report.Cycles, uriText)
					continue
				}
				if 1+DepthBelow(adj, target.ID, MaxRenderDepth) > MaxRenderDepth {
					report.DepthExceeded = append(report.DepthExceeded, uriText)
				}
			}
			if policy == "pinned" && pinned == nil {
				pinned = target.ApprovedVersionID
				if pinned == nil {
					pinned = target.HeadVersionID
				}
			}
		}
		if broken != "" {
			report.Broken = append(report.Broken, BrokenRef{URI: uriText, SrcNode: r.SrcNode, Reason: broken})
		}
		meta := orderedjson.New()
		meta.Set("uri", uriText)
		raw, _ := orderedjson.Marshal(meta)
		links = append(links, NewLink{SrcArtifactID: a.ID, SrcVersionID: &version.ID, SrcNode: srcNode, DstKind: "artifact", DstID: dstID, DstNode: dstNode, Rel: r.Rel, Policy: policy, PinnedVersionID: pinned, Origin: "extracted", Broken: broken != "", Meta: raw, CreatedBy: version.AuthorID})
	}
	report.Extracted = len(links)
	changed, e := s.store.ReplaceExtracted(ctx, a.ID, links)
	if e != nil {
		return report, e
	}
	g.Release()
	g = nil
	if changed {
		s.emit(events.DesignLinkUpdated{WorkspaceID: a.WorkspaceID, ArtifactID: a.ID, TargetVersionID: &version.ID, Reason: "extracted"})
	}
	s.indexSearch(ctx, a, ex.Text)
	return report, nil
}
func (s *Service) indexSearch(ctx context.Context, a DesignArtifact, body string) {
	var story strings.Builder
	ids, e := s.store.StoryIDsFor(ctx, a.ID)
	if e == nil {
		for _, id := range ids {
			if label, e := s.store.StoryLabel(ctx, id); e == nil && label != nil {
				story.WriteString(*label)
				story.WriteByte(' ')
			}
		}
	}
	project := ""
	if a.ProjectID != nil {
		if p, e := s.store.GetProject(ctx, *a.ProjectID); e == nil && p != nil {
			project = p.Name
		}
	}
	s.store.FTSIndex(ctx, a.ID, a.Title, strings.Join(a.Tags, " "), body, strings.TrimSpace(story.String()), project)
}
func (s *Service) RefreshSearch(ctx context.Context, a DesignArtifact) {
	body := ""
	if _, b, e := s.HeadContent(ctx, a); e == nil {
		body = Extract(a.Format, b).Text
	}
	s.indexSearch(ctx, a, body)
}
func (s *Service) RefreshSearchMeta(ctx context.Context, a DesignArtifact) {
	if b := s.store.FTSBody(ctx, a.ID); b != nil {
		s.indexSearch(ctx, a, *b)
	} else {
		s.RefreshSearch(ctx, a)
	}
}
func (s *Service) notifyConsumers(ctx context.Context, target DesignArtifact, version *string, reason string, policy *string) {
	links, e := s.store.LinksIn(ctx, target.ID)
	if e != nil {
		return
	}
	cache := map[string]*string{}
	for _, l := range links {
		if policy != nil && l.Policy != *policy {
			continue
		}
		ws, ok := cache[l.SrcArtifactID]
		if !ok {
			if a, e := s.store.GetArtifact(ctx, l.SrcArtifactID); e == nil && a != nil {
				ws = &a.WorkspaceID
			}
			cache[l.SrcArtifactID] = ws
		}
		if ws == nil {
			continue
		}
		s.emit(events.DesignLinkUpdated{WorkspaceID: *ws, ArtifactID: l.SrcArtifactID, LinkID: &l.ID, TargetArtifactID: &target.ID, TargetVersionID: version, Reason: reason})
	}
}
