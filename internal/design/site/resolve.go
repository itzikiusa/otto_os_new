package site

import (
	"context"
	"encoding/base64"
	"fmt"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/designhallhttp"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"strconv"
)

const MaxAssetBytes uint64 = 25 * 1024 * 1024
const MaxExportBytes uint64 = 150 * 1024 * 1024
const MaxPreviewInline uint64 = 12 * 1024 * 1024
const MaxRefs = 60
const PreviewCSP = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data: https:; media-src https:; font-src https: data:; base-uri 'none'; form-action 'none'"

type assetMode struct {
	kind      uint8
	remaining uint64
}

const (
	modePins uint8 = iota
	modeFiles
	modeInline
)

type exportBudget struct {
	cap, used uint64
	names     map[string]bool
}

func newExportBudget(cap uint64) *exportBudget {
	return &exportBudget{cap: cap, names: map[string]bool{}}
}
func (b *exportBudget) reserve(key string, size uint64) error {
	if b.names[key] {
		return nil
	}
	if size > b.cap-b.used {
		return core.Error{Kind: core.PayloadTooLarge, Detail: "site assets exceed the export byte budget"}
	}
	b.used += size
	b.names[key] = true
	return nil
}
func readAsset(ctx context.Context, svc *designhall.Service, sha, key string, mode assetMode, budget *exportBudget) ([]byte, error) {
	size, e := svc.Blobs().Size(ctx, sha)
	if e != nil {
		return nil, e
	}
	if size > MaxAssetBytes {
		return nil, core.Error{Kind: core.PayloadTooLarge, Detail: "site asset exceeds the per-file limit"}
	}
	if mode.kind == modeFiles {
		if e = budget.reserve(key, size); e != nil {
			return nil, e
		}
	}
	return svc.Blobs().GetLimited(ctx, sha, size)
}
func sniffImage(b []byte) (ext, mime string) {
	switch {
	case len(b) >= 4 && string(b[:4]) == "\x89PNG":
		return "png", "image/png"
	case len(b) >= 3 && string(b[:3]) == "\xff\xd8\xff":
		return "jpg", "image/jpeg"
	case len(b) >= 4 && string(b[:4]) == "GIF8":
		return "gif", "image/gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "webp", "image/webp"
	}
	return "", ""
}
func place(mode *assetMode, files *[]File, name, mime string, b []byte, warnings *[]string) *string {
	switch mode.kind {
	case modePins:
		return nil
	case modeFiles:
		if uint64(len(b)) > MaxAssetBytes {
			*warnings = append(*warnings, name+" is too large to export")
			return nil
		}
		found := false
		for _, f := range *files {
			if f.Name == name {
				found = true
				break
			}
		}
		if !found {
			*files = append(*files, File{name, b})
		}
		return &name
	default:
		if uint64(len(b)) > mode.remaining {
			*warnings = append(*warnings, name+" is too large to inline in the preview")
			return nil
		}
		mode.remaining -= uint64(len(b))
		v := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b)
		return &v
	}
}
func viewable(ctx context.Context, svc *designhall.Service, p *designhallhttp.Policy, u identity.User, id string) *designhall.DesignArtifact {
	a, e := svc.Store().GetArtifact(ctx, id)
	if e != nil || a == nil || p.Workspace(ctx, u, a.WorkspaceID, auth.Viewer) != nil {
		return nil
	}
	return a
}
func versionFor(ctx context.Context, svc *designhall.Service, a designhall.DesignArtifact, sel designhall.VersionSelector, pinned *string) *designhall.DesignVersion {
	if pinned != nil {
		v, e := svc.Store().GetVersion(ctx, *pinned)
		if e != nil || v == nil || v.ArtifactID != a.ID {
			return nil
		}
		return v
	}
	var id *string
	switch sel.Kind {
	case designhall.VersionSeq:
		v, e := svc.Store().GetVersionBySeq(ctx, a.ID, sel.Seq)
		if e != nil {
			return nil
		}
		return v
	case designhall.VersionLatest:
		id = a.HeadVersionID
	default:
		id = a.ApprovedVersionID
		if id == nil {
			id = a.HeadVersionID
		}
	}
	if id == nil {
		return nil
	}
	v, e := svc.Store().GetVersion(ctx, *id)
	if e != nil {
		return nil
	}
	return v
}
func resolveBrand(ctx context.Context, svc *designhall.Service, p *designhallhttp.Policy, user identity.User, site designhall.DesignArtifact, doc SiteDoc, pinned *[]PinnedRef, warnings *[]string) (any, *PinnedRef, error) {
	var uri, pinnedVID *string
	if pinned != nil {
		if r := PinnedRole(*pinned, "brand"); r != nil {
			v := r.URI
			uri = &v
			pinnedVID = r.VersionID
		}
	} else {
		if site.ProjectID != nil {
			project, e := svc.Store().GetProject(ctx, *site.ProjectID)
			if e != nil {
				return nil, nil, e
			}
			if project != nil && project.BrandKitID != nil {
				v := designhall.DesignURIPrefix + *project.BrandKitID
				uri = &v
			}
		}
		if uri == nil && doc.Brand != nil && trim(*doc.Brand) != "" {
			uri = doc.Brand
		}
		if uri == nil {
			links, e := svc.Store().LinksOut(ctx, site.ID)
			if e != nil {
				return nil, nil, e
			}
			for _, l := range links {
				if l.Rel == "uses_tokens" && l.DstKind == "artifact" && !l.Broken {
					v := designhall.DesignURIPrefix + l.DstID
					uri = &v
					break
				}
			}
		}
	}
	if uri == nil {
		return nil, nil, nil
	}
	u := designhall.ParseDesignURI(*uri)
	if u == nil {
		*warnings = append(*warnings, "the brand reference "+*uri+" is malformed — using the default palette")
		return nil, nil, nil
	}
	a := viewable(ctx, svc, p, user, u.ArtifactID)
	if a != nil && a.Format != "otto-brand" {
		a = nil
	}
	var v *designhall.DesignVersion
	if a != nil && !(pinned != nil && pinnedVID == nil) {
		v = versionFor(ctx, svc, *a, u.Version, pinnedVID)
	}
	var value any
	readable := false
	if v != nil {
		if b, e := svc.VersionBytes(ctx, *v); e == nil {
			var parseError error
			value, parseError = orderedjson.Decode(b)
			readable = parseError == nil
		}
	}
	missing := !readable
	if missing {
		*warnings = append(*warnings, "the brand kit "+u.ArtifactID+" couldn't be read — using the default palette")
	}
	r := &PinnedRef{Role: "brand", URI: *uri, ArtifactID: u.ArtifactID, Policy: u.PolicyFor("uses_tokens"), Missing: missing}
	if v != nil {
		r.VersionID = &v.ID
		r.Seq = &v.Seq
	}
	if a != nil {
		r.Title = a.Title
	}
	return value, r, nil
}
func resolve(ctx context.Context, svc *designhall.Service, p *designhallhttp.Policy, user identity.User, site designhall.DesignArtifact, v designhall.DesignVersion, doc SiteDoc, pinned *[]PinnedRef, mode assetMode) (Resolved, error) {
	r := Resolved{Embeds: map[string]EmbedInfo{}, Assets: map[string]string{}, Files: []File{}, Pinned: []PinnedRef{}, Warnings: []string{}}
	kit, br, e := resolveBrand(ctx, svc, p, user, site, doc, pinned, &r.Warnings)
	if e != nil {
		return r, e
	}
	r.Theme = ThemeFromKit(kit)
	r.Pinned = append(r.Pinned, PinnedRef{Role: "site", URI: designhall.DesignURIPrefix + site.ID + "@v" + strconv.FormatInt(v.Seq, 10), ArtifactID: site.ID, VersionID: &v.ID, Seq: &v.Seq, Title: site.Title, Policy: "pinned"})
	if br != nil {
		r.Pinned = append(r.Pinned, *br)
	}
	all := doc.RenderedRefs()
	if len(all) > MaxRefs {
		r.Warnings = append(r.Warnings, fmt.Sprintf("only the first %d of %d linked artifacts are resolved", MaxRefs, len(all)))
		all = all[:MaxRefs]
	}
	budget := newExportBudget(MaxExportBytes)
	for _, ref := range all {
		u := designhall.ParseDesignURI(ref.URI)
		if u == nil {
			r.Warnings = append(r.Warnings, ref.URI+" is not a valid design reference")
			continue
		}
		var old *PinnedRef
		if pinned != nil {
			for i := range *pinned {
				pin := &(*pinned)[i]
				if pin.URI == ref.URI && pin.Role == ref.Role {
					old = pin
					break
				}
			}
		}
		var pinnedVID *string
		if old != nil {
			pinnedVID = old.VersionID
		}
		a := viewable(ctx, svc, p, user, u.ArtifactID)
		var version *designhall.DesignVersion
		if a != nil && !(pinned != nil && (old == nil || old.VersionID == nil || old.Missing)) {
			version = versionFor(ctx, svc, *a, u.Version, pinnedVID)
		}
		title := ""
		if old != nil {
			title = old.Title
		} else if a != nil {
			title = a.Title
		}
		var seq *int64
		if version != nil {
			seq = &version.Seq
		}
		policy := u.PolicyFor("embeds")
		missing := a == nil || version == nil
		var posterBlob *string
		if ref.Role == "embed" && !missing {
			switch {
			case old != nil && old.PosterPinned:
				posterBlob = old.PosterBlob
			case old != nil:
				r.Warnings = append(r.Warnings, "the original poster for "+ref.URI+" was not captured; a stand-in is shown")
			case pinned == nil:
				posterBlob = a.ThumbBlob
			}
		}
		if ref.Role == "embed" {
			var poster *string
			if posterBlob != nil {
				debugSeq := "None"
				if seq != nil {
					debugSeq = "Some(" + strconv.FormatInt(*seq, 10) + ")"
				}
				b, e := readAsset(ctx, svc, *posterBlob, u.ArtifactID+":"+debugSeq+":poster", mode, budget)
				if isTooLarge(e) {
					return r, e
				}
				if e == nil {
					if ext, mime := sniffImage(b); ext != "" {
						n := int64(0)
						if seq != nil {
							n = *seq
						}
						poster = place(&mode, &r.Files, fmt.Sprintf("assets/%s-v%d-poster.%s", u.ArtifactID, n, ext), mime, b, &r.Warnings)
					}
				}
			}
			if missing {
				r.Warnings = append(r.Warnings, "the 3D embed "+ref.URI+" is missing — a stand-in card is shown")
			}
			r.Embeds[ref.URI] = EmbedInfo{Title: title, Seq: seq, Policy: policy, Poster: poster, Broken: missing}
		} else {
			if version != nil {
				b, e := readAsset(ctx, svc, version.BlobSHA256, u.ArtifactID+":"+version.ID, mode, budget)
				if isTooLarge(e) {
					return r, e
				}
				if e != nil {
					missing = true
				} else if ext, mime := sniffImage(b); ext != "" {
					if url := place(&mode, &r.Files, fmt.Sprintf("assets/%s-v%d.%s", u.ArtifactID, version.Seq, ext), mime, b, &r.Warnings); url != nil {
						r.Assets[ref.URI] = *url
					}
				} else {
					missing = true
					r.Warnings = append(r.Warnings, ref.URI+" is not a PNG, JPEG, GIF or WebP image")
				}
			}
			if missing && mode.kind != modePins {
				r.Warnings = append(r.Warnings, "the image "+ref.URI+" is missing — a placeholder is shown")
			}
		}
		pin := PinnedRef{Role: ref.Role, URI: ref.URI, ArtifactID: u.ArtifactID, Seq: seq, Title: title, Policy: policy, Missing: missing, PosterPinned: ref.Role == "embed", PosterBlob: posterBlob}
		if version != nil {
			pin.VersionID = &version.ID
		}
		r.Pinned = append(r.Pinned, pin)
	}
	return r, nil
}
