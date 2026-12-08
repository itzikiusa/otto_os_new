package proofhttp

import (
	"encoding/base64"
	"fmt"
	"golang.org/x/net/http/httpguts"
	"io"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

const mediaBodyLimit = 40 * 1024 * 1024

var mediaMIMEs = []string{"image/png", "image/jpeg", "image/gif", "image/webp", "image/svg+xml", "video/mp4", "video/webm"}

func (h *Handler) media(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	values, ok := sourceQuery(w, r, map[string]queryKind{"kind": queryString, "title": queryString})
	if !ok {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, mediaBodyLimit+1))
	if err != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+err.Error())
		return
	}
	if len(raw) > mediaBodyLimit {
		httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return
	}
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Editor)
	if err != nil {
		problem(w, r, err)
		return
	}
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]))
	var kindText, title, mime string
	data := raw
	var metadata any = orderedjson.New()
	if ct == "application/json" || ct == "" {
		fields, e := serdejson.Parse(raw, serdejson.Schema{Name: "AttachMediaReq", Fields: []serdejson.Field{{Name: "kind", Kind: serdejson.String, Required: true}, {Name: "title", Kind: serdejson.String, Required: true}, {Name: "mime", Kind: serdejson.String, Required: true}, {Name: "data_base64", Kind: serdejson.String, Required: true}, {Name: "metadata", Kind: serdejson.Value, Nullable: true, Default: true}}})
		if e != nil {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "invalid media request: " + e.Plain()})
			return
		}
		kindText, title, mime = text(fields, "kind"), text(fields, "title"), text(fields, "mime")
		if v := fields["metadata"]; len(v) > 0 && string(v) != "null" {
			metadata, err = orderedjson.Decode(v)
			if err != nil {
				problem(w, r, err)
				return
			}
		}
		// Validate kind/MIME before expensive base64 decoding, as the source does.
		encoded := text(fields, "data_base64")
		if !validateMediaKindMIME(w, r, kindText, mime) {
			return
		}
		if strings.ContainsAny(encoded, "\r\n") {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "data_base64 is not valid base64"})
			return
		}
		data, err = base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "data_base64 is not valid base64"})
			return
		}
	} else {
		mime = ct
		kindText = values.Get("kind")
		if !values.Has("kind") {
			kindText = "screenshot"
			if strings.HasPrefix(ct, "video/") {
				kindText = "video"
			}
		}
		title = values.Get("title")
		if !validateMediaKindMIME(w, r, kindText, mime) {
			return
		}
	}
	if len(data) == 0 {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "empty media"})
		return
	}
	if len(data) > proof.MediaCap {
		problem(w, r, core.Error{Kind: core.PayloadTooLarge, Detail: fmt.Sprintf("media is %d bytes, exceeds the %d byte cap", len(data), proof.MediaCap)})
		return
	}
	if _, err = h.o.Service.AttachMedia(r.Context(), pack, proof.ArtifactKind(kindText), title, mime, data, metadata, a.EffectiveUser.ID); err != nil {
		problem(w, r, err)
		return
	}
	pack, err = h.repo.GetPack(r.Context(), pack.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	h.respondPack(w, r, pack)
}
func validateMediaKindMIME(w http.ResponseWriter, r *http.Request, kindText, mime string) bool {
	kind := proof.ArtifactKind(kindText)
	if !kind.Valid() {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown artifact kind '%s'", kindText)})
		return false
	}
	if !kind.IsMedia() {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "media kind must be 'screenshot' or 'video'"})
		return false
	}
	for _, allowed := range mediaMIMEs {
		if allowed == mime {
			return true
		}
	}
	problem(w, r, core.Error{Kind: core.UnsupportedMedia, Detail: fmt.Sprintf("unsupported media mime '%s' (allowed: %s)", mime, strings.Join(mediaMIMEs, ", "))})
	return false
}
func (h *Handler) blob(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	art, err := h.repo.GetArtifact(r.Context(), params["id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	if _, err = h.packFor(r.Context(), a, art.ProofPackID, auth.Viewer); err != nil {
		problem(w, r, err)
		return
	}
	sha, hasSHA := metadataOptionalString(art, "sha256")
	etag := ""
	if hasSHA {
		etag = `"` + sha + `"`
	}
	if etag != "" && visibleASCIIHeader(r.Header.Get("If-None-Match")) {
		for _, tag := range strings.Split(r.Header.Get("If-None-Match"), ",") {
			if strings.TrimSpace(tag) == etag {
				if !httpguts.ValidHeaderFieldValue(etag) {
					problem(w, r, core.Error{Kind: core.Internal, Detail: "blob response: failed to parse header value"})
					return
				}
				w.Header().Set("ETag", etag)
				w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
				w.WriteHeader(304)
				return
			}
		}
	}
	blob, err := h.repo.BlobForArtifact(r.Context(), art.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	if blob == nil {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no blob for artifact " + art.ID})
		return
	}
	filename := strings.NewReplacer(`"`, "_", "\n", "_", "\r", "_").Replace(art.Title)
	if !httpguts.ValidHeaderFieldValue(etag) || !httpguts.ValidHeaderFieldValue(blob.MIME) || !httpguts.ValidHeaderFieldValue(filename) {
		problem(w, r, core.Error{Kind: core.Internal, Detail: "blob response: failed to parse header value"})
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.Header().Set("Content-Type", blob.MIME)
	w.Header().Set("Content-Disposition", `inline; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(blob.Data)))
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		_, _ = w.Write(blob.Data)
	}
}

// Rust HeaderValue.to_str accepts visible ASCII and HTAB, unlike the broader
// byte values accepted when building a response header.
func visibleASCIIHeader(value string) bool {
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b != '\t' && (b < 32 || b >= 127) {
			return false
		}
	}
	return true
}
