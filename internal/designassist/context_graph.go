package designassist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"otto/internal/rustutf8"
	"otto/internal/textutil"
	"path/filepath"
	"sort"
)

const MaxRefExcerpt = 6000

type viewCheck struct {
	roles *access.RoleChecker
	user  identity.User
	cache map[string]bool
}

func (v *viewCheck) can(ctx context.Context, ws string) bool {
	if ok, known := v.cache[ws]; known {
		return ok
	}
	ok := v.roles.Check(ctx, v.user, ws, auth.Viewer) == nil
	v.cache[ws] = ok
	return ok
}

type pickedReference struct {
	artifact designhall.DesignArtifact
	version  *designhall.DesignVersion
	source   string
}
type graphContext struct {
	artifact designhall.DesignArtifact
	prompt   string
	Assembled
	linksOut []designhall.DesignLink
	others   map[string]designhall.DesignArtifact
	view     *viewCheck
}

func offeredVersion(ctx context.Context, s *designhall.Service, a designhall.DesignArtifact, seq *int64, pinned *string) (*designhall.DesignVersion, error) {
	if seq != nil {
		return s.Store().GetVersionBySeq(ctx, a.ID, *seq)
	}
	if pinned != nil {
		v, e := s.Store().GetVersion(ctx, *pinned)
		if e != nil {
			return nil, e
		}
		if v != nil && v.ArtifactID == a.ID {
			return v, nil
		}
	}
	id := a.ApprovedVersionID
	if id == nil {
		id = a.HeadVersionID
	}
	if id == nil {
		return nil, nil
	}
	return s.Store().GetVersion(ctx, *id)
}
func referenceExcerpt(ctx context.Context, s *designhall.Service, a designhall.DesignArtifact, v designhall.DesignVersion) string {
	b, e := s.VersionBytes(ctx, v)
	if e != nil {
		return ""
	}
	spec := designhall.Spec(a.Format)
	if spec == nil || spec.Encoding == designhall.EncodingBinary {
		return ""
	}
	if len(b) <= MaxRefExcerpt {
		return rustutf8.Lossy(b)
	}
	return textutil.ClipChars(designhall.Extract(a.Format, b).Text, MaxRefExcerpt)
}
func thumbnailPath(s *designhall.Service, a designhall.DesignArtifact) *string {
	if a.ThumbBlob == nil || !designhall.IsSHA(*a.ThumbBlob) {
		return nil
	}
	path := filepath.Join(s.Blobs().Root(), *a.ThumbBlob)
	if !isPNGFile(path) {
		return nil
	}
	return &path
}

// assembleGraph uses actual selected-state roles and Design reads. Optional
// links/search read failures degrade as source; explicit reference failures do
// not. Story/rules/memory enrichment follows separately in source order.
func assembleGraph(ctx context.Context, s *designhall.Service, roles *access.RoleChecker, user identity.User, a designhall.DesignArtifact, explicit []string, prompt string, selection json.RawMessage, mode Mode) (graphContext, error) {
	fail := func(e error) (graphContext, error) { return graphContext{}, e }
	if len(explicit) > MaxReferences {
		return fail(invalid(fmt.Sprintf("at most %d references", MaxReferences)))
	}
	view := &viewCheck{roles: roles, user: user, cache: map[string]bool{}}
	picked := []pickedReference{}
	seen := map[string]bool{a.ID: true}
	for _, ref := range explicit {
		id, seq, ok := ParseRefSpec(ref)
		if !ok {
			return fail(invalid("reference " + rustdebug.Quote(ref) + " is not an artifact id"))
		}
		t, e := s.Store().RequireArtifact(ctx, id)
		if e != nil {
			return fail(e)
		}
		if !view.can(ctx, t.WorkspaceID) {
			return fail(core.Error{Kind: core.Forbidden, Detail: "no access to reference " + id})
		}
		v, e := offeredVersion(ctx, s, t, seq, nil)
		if e != nil {
			return fail(e)
		}
		if seq != nil && v == nil {
			return fail(core.Error{Kind: core.NotFound, Detail: "version " + ref})
		}
		if !seen[t.ID] {
			seen[t.ID] = true
			picked = append(picked, pickedReference{t, v, "explicit"})
		}
	}
	linksOut, _ := s.Store().LinksOut(ctx, a.ID)
	linksIn, _ := s.Store().LinksIn(ctx, a.ID)
	ids := []string{}
	for _, l := range linksOut {
		if l.DstKind == "artifact" {
			ids = append(ids, l.DstID)
		}
	}
	for _, l := range linksIn {
		ids = append(ids, l.SrcArtifactID)
	}
	sort.Strings(ids)
	unique := ids[:0]
	for _, id := range ids {
		if len(unique) == 0 || unique[len(unique)-1] != id {
			unique = append(unique, id)
		}
	}
	artifacts, _ := s.Store().ArtifactsByIDs(ctx, unique)
	others := map[string]designhall.DesignArtifact{}
	for _, t := range artifacts {
		others[t.ID] = t
	}
	uses, usedIn := []string{}, []string{}
	for _, l := range linksOut {
		t, exists := others[l.DstID]
		isArtifact := l.DstKind == "artifact"
		visible := isArtifact && exists && view.can(ctx, t.WorkspaceID)
		line := ""
		if visible {
			broken := ""
			if l.Broken {
				broken = " [broken]"
			}
			line = fmt.Sprintf("%s → \"%s\" (%s, %s) otto://design/%s%s", l.Rel, textutil.ClipChars(t.Title, 120), t.Studio, t.Format, t.ID, broken)
		} else if isArtifact {
			continue
		} else {
			line = fmt.Sprintf("%s → %s %s", l.Rel, l.DstKind, textutil.ClipChars(l.DstID, 120))
		}
		uses = append(uses, line)
		if (l.Rel == "references" || l.Rel == "derived_from") && !l.Broken && len(picked) < MaxReferences && isArtifact && exists && !seen[t.ID] {
			v, e := offeredVersion(ctx, s, t, nil, l.PinnedVersionID)
			if e != nil {
				return fail(e)
			}
			seen[t.ID] = true
			picked = append(picked, pickedReference{t, v, "link"})
		}
	}
	for _, l := range linksIn {
		if t, ok := others[l.SrcArtifactID]; ok && view.can(ctx, t.WorkspaceID) {
			usedIn = append(usedIn, fmt.Sprintf("\"%s\" (%s) %s this", textutil.ClipChars(t.Title, 120), t.Studio, l.Rel))
		}
	}
	if len(picked) < MaxReferences {
		ws := []string{a.WorkspaceID}
		f := designhall.ArtifactFilter{Workspaces: &ws, Limit: 6}
		queries := append([]string{a.Title}, PromptTerms(prompt, 3)...)
	search:
		for _, q := range queries {
			hits, _ := s.Store().Search(ctx, q, f)
			for _, hit := range hits {
				if len(picked) >= MaxReferences {
					break search
				}
				t := hit.Artifact
				if t.HeadVersionID == nil || seen[t.ID] {
					continue
				}
				v, e := offeredVersion(ctx, s, t, nil, nil)
				if e != nil {
					return fail(e)
				}
				seen[t.ID] = true
				picked = append(picked, pickedReference{t, v, "search"})
			}
		}
	}
	offered := []designhall.OfferedRef{}
	files := []ReferenceFile{}
	briefRefs := []BriefReference{}
	for i, p := range picked {
		t := p.artifact
		label := fmt.Sprintf("R%d", i+1)
		o := designhall.OfferedRef{Label: label, ArtifactID: t.ID, Title: t.Title, Studio: t.Studio, Format: t.Format, Status: t.Status, Source: p.source}
		excerpt := ""
		uri := designhall.DesignURIPrefix + t.ID
		if p.version != nil {
			o.VersionID = &p.version.ID
			o.Seq = &p.version.Seq
			excerpt = referenceExcerpt(ctx, s, t, *p.version)
			uri += fmt.Sprintf("@v%d", p.version.Seq)
		}
		raw, _ := orderedjson.Marshal(fields("label", label, "uri", uri, "title", t.Title, "studio", t.Studio, "format", t.Format, "status", t.Status, "tags", t.Tags, "excerpt", excerpt))
		var pretty bytes.Buffer
		_ = json.Indent(&pretty, raw, "", "  ")
		thumb := thumbnailPath(s, t)
		briefRefs = append(briefRefs, BriefReference{o, thumb != nil})
		files = append(files, ReferenceFile{Label: label, Body: pretty.Bytes(), Thumbnail: thumb})
		offered = append(offered, o)
	}
	render := thumbnailPath(s, a)
	brief := BriefInput{ArtifactID: a.ID, Title: a.Title, Studio: a.Studio, Format: a.Format, Status: a.Status, HeadSeq: a.HeadSeq, Mode: mode, Uses: uses, UsedIn: usedIn, References: briefRefs, Selection: append(json.RawMessage(nil), selection...), HasRender: render != nil}
	return graphContext{artifact: a, prompt: prompt, Assembled: Assembled{Brief: brief, Offered: offered, RefFiles: files, RenderSource: render}, linksOut: linksOut, others: others, view: view}, nil
}
