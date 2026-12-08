package designhallhttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

const revalidate = "private, no-cache"
const immutable = "private, max-age=31536000, immutable"

// http::HeaderValue::to_str accepts visible ASCII and HTAB, not arbitrary
// UTF-8. One non-ASCII byte invalidates the complete header value.
func headerText(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !(b >= 32 && b < 127 || b == '\t') {
			return false
		}
	}
	return true
}
func etagMatch(r *http.Request, sha string) bool {
	for _, v := range r.Header.Values("If-None-Match") {
		if !headerText(v) {
			continue
		}
		for _, tag := range strings.Split(v, ",") {
			tag = strings.TrimSpace(tag)
			for strings.HasPrefix(tag, "W/") {
				tag = strings.TrimPrefix(tag, "W/")
			}
			tag = strings.Trim(tag, "\"")
			if tag == "*" || tag == sha {
				return true
			}
		}
	}
	return false
}
func cached(w http.ResponseWriter, r *http.Request, sha, cache string) bool {
	if !etagMatch(r, sha) {
		return false
	}
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("ETag", "\""+sha+"\"")
	w.WriteHeader(304)
	return true
}
func (h *Handler) content(w http.ResponseWriter, r *http.Request, a auth.Context, path string, p map[string]string) {
	svc := h.o.Service
	ctx := r.Context()
	id := p["id"]
	thumb := strings.HasSuffix(path, "/thumbnail")
	var buffered []byte
	if r.Method == "PUT" {
		cap := contentCap
		if thumb {
			cap = 2*1024*1024 + 64*1024
		}
		var ok bool
		buffered, ok = bytesBody(w, r, cap)
		if !ok {
			return
		}
	}
	var q query
	if thumb && readMethod(r) {
		var ok bool
		q, ok = getQuery(w, r, "v")
		if !ok {
			return
		}
	}
	role := auth.Viewer
	if r.Method == "PUT" {
		role = auth.Editor
	}
	ar, e := h.artifact(r, a.EffectiveUser, id, role)
	if e != nil {
		problem(w, e)
		return
	}
	if thumb {
		if r.Method == "PUT" {
			out, e := svc.SetThumbnail(ctx, ar, buffered)
			finish(w, 200, out, e)
			return
		}
		if ar.ThumbBlob == nil {
			problem(w, notFound("design artifact "+id+" has no thumbnail"))
			return
		}
		cache := revalidate
		if q["v"] == *ar.ThumbBlob {
			cache = immutable
		}
		if cached(w, r, *ar.ThumbBlob, cache) {
			return
		}
		b, e := svc.Blobs().Get(ctx, *ar.ThumbBlob)
		if e != nil {
			problem(w, e)
			return
		}
		mime := "image/png"
		if m := designhall.ThumbMIME(b); m != nil {
			mime = *m
		}
		w.Header().Set("Cache-Control", cache)
		w.Header().Set("ETag", "\""+*ar.ThumbBlob+"\"")
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.Header().Set("Content-Type", mime)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(200)
		_, _ = w.Write(b)
		return
	}
	if r.Method == "PUT" {
		m := strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]
		m = strings.TrimSpace(m)
		if !strings.EqualFold(m, "application/json") && !(strings.HasPrefix(m, "application/") && strings.HasSuffix(m, "+json")) {
			problem(w, core.Error{Kind: core.UnsupportedMedia, Detail: "expected application/json"})
			return
		}
		b, se := serdejson.Parse(buffered, contentSchema)
		if se != nil {
			problem(w, invalid("invalid JSON body: "+se.Plain()))
			return
		}
		bytes, e := designhall.DecodeContent(str(b, "content"), str(b, "content_b64"))
		if e != nil {
			problem(w, e)
			return
		}
		if bytes == nil {
			problem(w, invalid("send `content` or `content_b64`"))
			return
		}
		if e = h.o.Validator.ValidateContent(ar.Format, bytes); e != nil {
			problem(w, e)
			return
		}
		author, e := designhall.AuthorFromRequest(a.EffectiveUser.ID, str(b, "author_kind"), str(b, "session_id"))
		if e != nil {
			problem(w, e)
			return
		}
		kind := "autosave"
		if author.Kind == "agent" {
			kind = "agent"
		}
		out, e := svc.CommitBytes(ctx, ar, bytes, designhall.SaveOptions{Base: str(b, "base_version"), Kind: kind, Author: author, Message: text(b, "message"), Provenance: raw(b, "provenance"), Validate: true, Change: "content"})
		finish(w, 200, out, e)
		return
	}
	cache := revalidate
	var v designhall.DesignVersion
	if p["v"] != "" {
		v, e = svc.ResolveVersion(ctx, ar, p["v"])
		cache = immutable
	} else {
		v, e = svc.HeadVersion(ctx, ar)
	}
	if e != nil {
		problem(w, e)
		return
	}
	if cached(w, r, v.BlobSHA256, cache) {
		return
	}
	b, e := svc.VersionBytes(ctx, v)
	if e != nil {
		problem(w, e)
		return
	}
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("ETag", "\""+v.BlobSHA256+"\"")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Header().Set("Content-Type", ar.Mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Design-Version", v.ID)
	w.Header().Set("X-Design-Seq", strconv.FormatInt(v.Seq, 10))
	w.WriteHeader(200)
	_, _ = w.Write(b)
}
func (h *Handler) versions(w http.ResponseWriter, r *http.Request, a auth.Context, path string, p map[string]string) {
	svc := h.o.Service
	ctx := r.Context()
	id := p["id"]
	if readMethod(r) {
		q, ok := getQuery(w, r, "kind limit offset")
		if !ok {
			return
		}
		if _, e := h.artifact(r, a.EffectiveUser, id, auth.Viewer); e != nil {
			problem(w, e)
			return
		}
		rows, e := svc.Store().ListVersions(ctx, id, q.ptr("kind"), q.num("limit", 200), q.num("offset", 0))
		finish(w, 200, rows, e)
		return
	}
	s := commitSchema
	if strings.HasSuffix(path, "/restore") {
		s = restoreSchema
	}
	if strings.HasSuffix(path, "/approve") {
		s = approveSchema
	}
	b, ok := decode(w, r, s, contentCapFor(path))
	if !ok {
		return
	}
	ar, e := h.artifact(r, a.EffectiveUser, id, auth.Editor)
	if e != nil {
		problem(w, e)
		return
	}
	author := designhall.UserAuthor(a.EffectiveUser.ID)
	if strings.HasSuffix(path, "/approve") {
		out, e := svc.Approve(ctx, id, str(b, "version_id"), author)
		finish(w, 200, out, e)
		return
	}
	if strings.HasSuffix(path, "/restore") {
		v, e := svc.ResolveVersion(ctx, ar, p["v"])
		if e != nil {
			problem(w, e)
			return
		}
		out, e := svc.RestoreVersion(ctx, ar, v, str(b, "base_version"), author, str(b, "message"))
		finish(w, 200, out, e)
		return
	}
	bytes, e := designhall.DecodeContent(str(b, "content"), str(b, "content_b64"))
	if e == nil && bytes == nil {
		bytes, e = svc.WorkingBytes(ctx, ar)
	}
	if e != nil {
		problem(w, e)
		return
	}
	if e = h.o.Validator.ValidateContent(ar.Format, bytes); e != nil {
		problem(w, e)
		return
	}
	author, e = designhall.AuthorFromRequest(a.EffectiveUser.ID, str(b, "author_kind"), str(b, "session_id"))
	if e != nil {
		problem(w, e)
		return
	}
	out, e := svc.CommitNamed(ctx, ar, bytes, str(b, "base_version"), author, text(b, "message"), raw(b, "provenance"))
	finish(w, 201, out, e)
}
func contentCapFor(path string) int {
	if strings.HasSuffix(path, "/versions") {
		return contentCap
	}
	return httpjson.DefaultBodyLimit
}
