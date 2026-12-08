package designhallhttp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/design/brand"
	"otto/internal/designhall"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxBrandScanned = 300
const maxBrandScanBytes = 4 * 1024 * 1024

func brandOrImportRoute(path string) bool {
	return strings.Contains(path, "/brand/") || path == "/design/admin/import"
}
func (h *Handler) brand(w http.ResponseWriter, r *http.Request, a auth.Context, path, id string) {
	var content json.RawMessage
	var q query
	if strings.HasSuffix(path, "/impact") {
		fields, ok := decode(w, r, schema("BrandImpactReq", val("content")), httpjson.DefaultBodyLimit)
		if !ok {
			return
		}
		content = bytes.TrimSpace(raw(fields, "content"))
		if bytes.Equal(content, []byte("null")) {
			content = nil
		}
	} else {
		var ok bool
		q, ok = getQuery(w, r, "format version")
		if !ok {
			return
		}
	}
	svc := h.o.Service
	ctx := r.Context()
	kit, e := h.artifact(r, a.EffectiveUser, id, auth.Viewer)
	if e != nil {
		problem(w, e)
		return
	}
	if kit.Format != "otto-brand" {
		problem(w, invalid(fmt.Sprintf("design artifact %s is a %s document, not a brand kit (otto-brand)", kit.ID, kit.Format)))
		return
	}
	if strings.HasSuffix(path, "/export") {
		h.brandExport(w, r, kit, q)
		return
	}
	var baseVersion *designhall.DesignVersion
	vid := kit.ApprovedVersionID
	if vid == nil {
		vid = kit.HeadVersionID
	}
	if vid != nil {
		baseVersion, e = svc.Store().GetVersion(ctx, *vid)
		if e != nil {
			problem(w, e)
			return
		}
	}
	base := "none"
	baseModel := brand.FromBytes(nil)
	if baseVersion != nil {
		base = "head"
		if kit.ApprovedVersionID != nil {
			base = "approved"
		}
		b, e := svc.VersionBytes(ctx, *baseVersion)
		if e != nil {
			problem(w, e)
			return
		}
		baseModel = brand.FromBytes(b)
	}
	proposedValue := any(orderedjson.New())
	if content != nil {
		if len(content) > 0 && content[0] == '"' {
			var text string
			_ = json.Unmarshal(content, &text)
			proposedValue, e = orderedjson.Decode([]byte(text))
			if e != nil {
				problem(w, invalid("content is not valid JSON: "+e.Error()))
				return
			}
		} else {
			proposedValue, e = orderedjson.Decode(content)
			if e != nil {
				problem(w, e)
				return
			}
		}
		if e = designhall.ValidateBrand(proposedValue); e != nil {
			problem(w, e)
			return
		}
	} else if kit.HeadVersionID != nil {
		_, b, e := svc.HeadContent(ctx, kit)
		if e != nil {
			problem(w, e)
			return
		}
		if parsed, e := orderedjson.Decode(b); e == nil {
			proposedValue = parsed
		}
	}
	proposed := brand.FromValue(proposedValue)
	changes := brand.Diff(baseModel, proposed)
	changed := map[string]bool{}
	for _, change := range changes {
		changed[change.Token] = true
	}
	css := brand.CSSIndex(baseModel, proposed)
	links, e := svc.Store().LinksIn(ctx, kit.ID)
	if e != nil {
		problem(w, e)
		return
	}
	type edge struct {
		policy string
		pinned *string
	}
	edges := map[string]edge{}
	ids := []string{}
	for _, link := range links {
		if link.Rel != "uses_tokens" || link.SrcArtifactID == kit.ID {
			continue
		}
		if _, ok := edges[link.SrcArtifactID]; ok {
			continue
		}
		edges[link.SrcArtifactID] = edge{link.Policy, link.PinnedVersionID}
		ids = append(ids, link.SrcArtifactID)
	}
	artifacts, e := svc.Store().ArtifactsByIDs(ctx, ids)
	if e != nil {
		problem(w, e)
		return
	}
	canView := map[string]bool{}
	var hidden int64
	scanned := 0
	consumers := []brand.BrandConsumer{}
	for _, artifact := range artifacts {
		if artifact.Status == "archived" {
			continue
		}
		visible, known := canView[artifact.WorkspaceID]
		if !known {
			visible = h.o.Policy.workspace(ctx, a.EffectiveUser, artifact.WorkspaceID, auth.Viewer) == nil
			canView[artifact.WorkspaceID] = visible
		}
		if !visible {
			hidden++
			continue
		}
		link := edges[artifact.ID]
		var text *string
		if scanned < maxBrandScanned {
			scanned++
			spec := designhall.Spec(artifact.Format)
			if spec != nil && spec.Encoding != designhall.EncodingBinary {
				if _, b, e := svc.HeadContent(ctx, artifact); e == nil && len(b) <= maxBrandScanBytes && utf8.Valid(b) {
					value := string(b)
					text = &value
				}
			}
		}
		consumers = append(consumers, brand.Consumer(artifact, link.policy, link.pinned, text, css, changed))
	}
	contrast := brand.Report(proposed)
	result := brand.Summarize(kit.ID, base, baseVersion, changes, consumers, hidden, contrast, brand.Warnings(contrast))
	respondBrand(w, 200, result)
}
func (h *Handler) brandExport(w http.ResponseWriter, r *http.Request, kit designhall.DesignArtifact, q query) {
	svc, ctx := h.o.Service, r.Context()
	name := "css"
	if value := q.ptr("format"); value != nil {
		name = *value
	}
	format, ok := brand.ParseExportFormat(name)
	if !ok {
		problem(w, invalid("format must be css | tailwind | dtcg, not "+rustdebug.Quote(name)))
		return
	}
	var version designhall.DesignVersion
	var data []byte
	var e error
	selected := ""
	if value := q.ptr("version"); value != nil {
		selected = strings.TrimSpace(*value)
	}
	switch selected {
	case "approved":
		if kit.ApprovedVersionID == nil {
			problem(w, notFound("brand kit "+kit.ID+" has no approved version"))
			return
		}
		v, failure := svc.Store().GetVersion(ctx, *kit.ApprovedVersionID)
		if failure != nil {
			problem(w, failure)
			return
		}
		if v == nil {
			problem(w, notFound("design version "+*kit.ApprovedVersionID))
			return
		}
		version = *v
		data, e = svc.VersionBytes(ctx, version)
	case "":
		version, data, e = svc.HeadContent(ctx, kit)
	default:
		version, e = svc.ResolveVersion(ctx, kit, selected)
		if e == nil {
			data, e = svc.VersionBytes(ctx, version)
		}
	}
	if e != nil {
		problem(w, e)
		return
	}
	model := brand.FromBytes(data)
	body := brand.Export(model, format)
	kitName := model.Name
	if strings.TrimSpace(kitName) == "" {
		kitName = kit.Title
	}
	for _, c := range []byte(version.ID) {
		if c < 32 && c != '\t' || c == 127 {
			problem(w, core.Error{Kind: core.Internal, Detail: "build response: failed to parse header value"})
			return
		}
	}
	w.Header().Set("Content-Type", format.MIME())
	w.Header().Set("Content-Disposition", `attachment; filename="`+format.FileName(brand.Slug(kitName))+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Design-Version", version.ID)
	w.Header().Set("X-Design-Seq", strconv.FormatInt(version.Seq, 10))
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}
func respondBrand(w http.ResponseWriter, status int, v any) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		problem(w, e)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
