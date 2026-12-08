package producthttp

import (
	"encoding/json"
	"golang.org/x/net/http/httpguts"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

const mediaBodyLimit = 40 * 1024 * 1024

var mediaRoutes = []route{
	{"/api/v1/product/stories/{sid}/attachments", "media-story", "GET,HEAD,POST"},
	{"/api/v1/product/attachments/{aid}", "media-item", "GET,HEAD,PATCH,DELETE"},
	{"/api/v1/product/attachments/{aid}/content", "media-content", "PUT"},
	{"/api/v1/product/attachments/{aid}/annotations", "media-annotations", "GET,HEAD,POST"},
	{"/api/v1/product/annotations/{id}", "media-annotation", "PATCH,DELETE"},
}

func mediaSchema(name, method string) httpjson.Schema {
	optional := func(n string, k httpjson.Kind) httpjson.Field {
		return httpjson.Field{Name: n, Kind: k, Nullable: true, Default: true}
	}
	switch name {
	case "media-story":
		return httpjson.Schema{Name: "UploadReq", Fields: []httpjson.Field{{Name: "filename", Kind: httpjson.String, Required: true}, {Name: "mime", Kind: httpjson.String, Required: true}, optional("kind", httpjson.String), {Name: "data_b64", Kind: httpjson.String, Required: true}}}
	case "media-content":
		return httpjson.Schema{Name: "ContentPutReq", Fields: []httpjson.Field{{Name: "data_b64", Kind: httpjson.String, Required: true}, optional("base_updated_at", httpjson.String)}}
	case "media-item":
		return httpjson.Schema{Name: "AttachmentPatchReq", Fields: []httpjson.Field{optional("kind", httpjson.String), optional("filename", httpjson.String)}}
	case "media-annotations":
		return httpjson.Schema{Name: "AnnotationCreateReq", Fields: []httpjson.Field{{Name: "x_pct", Kind: httpjson.Float64, Required: true}, {Name: "y_pct", Kind: httpjson.Float64, Required: true}, {Name: "body", Kind: httpjson.String, Required: true}}}
	default:
		return httpjson.Schema{Name: "AnnotationPatchReq", Fields: []httpjson.Field{optional("body", httpjson.String), optional("resolved", httpjson.Bool)}}
	}
}
func (h *Handler) media(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	ctx := r.Context()
	var fields map[string]json.RawMessage
	var ok bool
	if r.Method == "POST" || r.Method == "PUT" || r.Method == "PATCH" {
		limit := int64(httpjson.DefaultBodyLimit)
		if name == "media-content" || name == "media-story" {
			limit = mediaBodyLimit
		}
		fields, ok = httpjson.DecodeLimit(w, r, mediaSchema(name, r.Method), limit)
		if !ok {
			return
		}
	}
	role := auth.Editor
	if r.Method == "GET" || r.Method == "HEAD" {
		role = auth.Viewer
	}
	fail := func(e error) bool {
		if e != nil {
			problem(w, r, e)
			return true
		}
		return false
	}
	str := func(n string) string {
		v := httpjson.StringField(fields, n)
		if v == nil {
			return ""
		}
		return *v
	}
	if name == "media-story" {
		story, e := h.o.Repository.GetStory(ctx, p["sid"])
		if fail(e) {
			return
		}
		if fail(h.roles.Check(ctx, a.EffectiveUser, story.WorkspaceID, role)) {
			return
		}
		if r.Method == "POST" {
			out, e := h.o.Media.Upload(ctx, story.ID, a.EffectiveUser.ID, product.AttachmentUpload{Filename: str("filename"), Mime: str("mime"), DataB64: str("data_b64"), Kind: httpjson.StringField(fields, "kind")})
			if !fail(e) {
				write(w, r, 200, out)
			}
			return
		}
		out, e := h.o.Repository.ListAttachmentsForStory(ctx, story.ID)
		if !fail(e) {
			write(w, r, 200, out)
		}
		return
	}
	if name == "media-annotation" {
		ann, e := h.o.Repository.GetAnnotation(ctx, p["id"])
		if fail(e) {
			return
		}
		if ann == nil {
			fail(core.Error{Kind: core.NotFound, Detail: "annotation " + p["id"]})
			return
		}
		if fail(h.roles.Check(ctx, a.EffectiveUser, ann.WorkspaceID, role)) {
			return
		}
		if r.Method == "DELETE" {
			if !fail(h.o.Repository.DeleteAnnotation(ctx, ann.ID)) {
				w.WriteHeader(204)
			}
			return
		}
		out, e := h.o.Repository.UpdateAnnotation(ctx, ann.ID, productrepo.AnnotationPatch{Body: httpjson.StringField(fields, "body"), Resolved: httpjson.BoolField(fields, "resolved")})
		if !fail(e) {
			write(w, r, 200, out)
		}
		return
	}
	att, e := h.o.Media.Load(ctx, p["aid"])
	if fail(e) {
		return
	}
	if fail(h.roles.Check(ctx, a.EffectiveUser, att.WorkspaceID, role)) {
		return
	}
	if name == "media-annotations" {
		if r.Method == "POST" {
			x, e := mediaCoordinate(fields["x_pct"])
			if fail(e) {
				return
			}
			y, e := mediaCoordinate(fields["y_pct"])
			if fail(e) {
				return
			}
			out, e := h.o.Repository.CreateAnnotation(ctx, productrepo.NewAnnotation{AttachmentID: att.ID, StoryID: att.StoryID, WorkspaceID: att.WorkspaceID, XPct: x, YPct: y, Body: str("body"), AuthorID: a.EffectiveUser.ID})
			if !fail(e) {
				write(w, r, 200, out)
			}
			return
		}
		out, e := h.o.Repository.ListAnnotationsForAttachment(ctx, att.ID)
		if !fail(e) {
			write(w, r, 200, out)
		}
		return
	}
	if name == "media-content" {
		out, e := h.o.Media.PutContent(ctx, att, httpjson.StringField(fields, "base_updated_at"), str("data_b64"))
		if !fail(e) {
			write(w, r, 200, out)
		}
		return
	}
	switch r.Method {
	case "DELETE":
		if !fail(h.o.Media.Delete(ctx, att)) {
			w.WriteHeader(204)
		}
	case "PATCH":
		kind := httpjson.StringField(fields, "kind")
		if kind != nil && strings.TrimSpace(*kind) == "" {
			kind = nil
		}
		filename := httpjson.StringField(fields, "filename")
		if filename != nil {
			v := product.AttachmentFilename(*filename)
			filename = &v
		}
		out, e := h.o.Repository.UpdateAttachment(ctx, att.ID, productrepo.AttachmentPatch{Kind: kind, Filename: filename})
		if !fail(e) {
			write(w, r, 200, out)
		}
	default:
		b, e := h.o.Media.Read(ctx, att)
		if fail(e) {
			return
		}
		disposition := `inline; filename="` + strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(att.Filename) + `"`
		if !httpguts.ValidHeaderFieldValue(att.Mime) || !httpguts.ValidHeaderFieldValue(disposition) {
			fail(core.Error{Kind: core.Internal, Detail: "build response: failed to parse header value"})
			return
		}
		w.Header().Set("Content-Type", att.Mime)
		w.Header().Set("Content-Disposition", disposition)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if product.AttachmentNeedsCSPSandbox(att.Mime) {
			w.Header().Set("Content-Security-Policy", product.AttachmentCSP)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.WriteHeader(200)
		if r.Method != "HEAD" {
			_, _ = w.Write(b)
		}
	}
}

// The typed validator retains original numeric bytes. Materialize those bytes
// through the existing source parser once, then project its round-trip scalar
// to Go f64. Parsing the original bytes with encoding/json changes source bits.
func mediaCoordinate(raw json.RawMessage) (float64, error) {
	n, e := serdejson.NormalizeNumber(strings.Trim(string(raw), " \r\n\t"))
	if e != nil {
		return 0, core.Error{Kind: core.Internal, Detail: "materialize validated annotation coordinate"}
	}
	value, e := strconv.ParseFloat(string(n), 64)
	if e != nil {
		return 0, core.Error{Kind: core.Internal, Detail: "materialize validated annotation coordinate"}
	}
	return value, nil
}
