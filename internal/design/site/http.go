package site

import (
	"errors"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/designhallhttp"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"otto/internal/rustutf8"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Service *designhall.Service
	Resolve func(*http.Request) (auth.Context, error)
	Policy  *designhallhttp.Policy
}
type Handler struct{ o Options }
type SitePage struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Slug  string `json:"slug"`
	File  string `json:"file"`
	URL   string `json:"url"`
}
type SiteLocalResponse struct {
	Publish  designhall.DesignPublish `json:"publish"`
	URL      string                   `json:"url"`
	Pages    []SitePage               `json:"pages"`
	Pinned   []PinnedRef              `json:"pinned"`
	Warnings []string                 `json:"warnings"`
}

func New(o Options) (*Handler, error) {
	if o.Service == nil || o.Service.Store() == nil || o.Service.Store().Pool() == nil || o.Resolve == nil || !o.Policy.UsesStore(o.Service.Store().Pool()) {
		return nil, errors.New("site HTTP requires actual shared Design service, authentication and matching Design policy")
	}
	return &Handler{o}, nil
}

type route struct{ path, method string }

var siteRoutes = []route{{"/design/artifacts/{id}/export", "POST"}, {"/design/artifacts/{id}/preview", "GET"}, {"/design/artifacts/{id}/preview/{page}", "GET"}, {"/design/artifacts/{id}/publishes", "GET"}}

func routeMatch(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split("/api/v1"+pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	p := map[string]string{}
	for i, s := range want {
		if strings.HasPrefix(s, "{") {
			if got[i] == "" {
				return nil, false
			}
			v, e := url.PathUnescape(got[i])
			if e != nil {
				return nil, false
			}
			key := strings.Trim(s, "{}")
			p[key] = v
			if !utf8.ValidString(v) && p["_path_error"] == "" {
				p["_path_error"] = "Invalid URL: Invalid UTF-8 in `" + key + "`"
			}
		} else if s != got[i] {
			return nil, false
		}
	}
	return p, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, rt := range siteRoutes {
		if _, ok := routeMatch(rt.path, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	for _, rt := range siteRoutes {
		p, ok := routeMatch(rt.path, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, "/api/v1"+rt.path)
		if r.Method != rt.method && !(rt.method == "GET" && r.Method == "HEAD") {
			allow := rt.method
			if rt.method == "GET" {
				allow += ",HEAD"
			}
			w.Header().Set("Allow", allow)
			w.WriteHeader(405)
			return
		}
		a, e := h.o.Resolve(r)
		if e != nil {
			problem(w, e)
			return
		}
		if a.EffectiveUser.ID == "" {
			problem(w, core.Error{Kind: core.Unauthorized})
			return
		}
		if e = h.o.Policy.Admit(r, a, rt.path); e != nil {
			problem(w, e)
			return
		}
		if p["_path_error"] != "" {
			httpjson.Text(w, 400, p["_path_error"])
			return
		}
		switch rt.path {
		case "/design/artifacts/{id}/export":
			h.exportRoute(w, r, a, p["id"])
		case "/design/artifacts/{id}/publishes":
			h.publishes(w, r, a, p["id"])
		default:
			h.preview(w, r, a, p["id"], p["page"])
		}
		return
	}
	http.NotFound(w, r)
}
func respond(w http.ResponseWriter, status int, v any) {
	b, e := orderedjson.Marshal(v)
	if e != nil {
		problem(w, core.Error{Kind: core.Internal, Detail: e.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
func problem(w http.ResponseWriter, e error) { status, p := core.AsProblem(e); respond(w, status, p) }
func isTooLarge(e error) bool {
	var ce core.Error
	return errors.As(e, &ce) && ce.Kind == core.PayloadTooLarge
}
func notFound(msg string) error { return core.Error{Kind: core.NotFound, Detail: msg} }
func (h *Handler) loadSite(r *http.Request, a auth.Context, id string, role auth.Role) (designhall.DesignArtifact, error) {
	art, e := h.o.Service.Store().RequireArtifact(r.Context(), id)
	if e != nil {
		return art, e
	}
	if e = h.o.Policy.Workspace(r.Context(), a.EffectiveUser, art.WorkspaceID, role); e != nil {
		return art, e
	}
	if art.Format != "otto-site" {
		return art, core.Error{Kind: core.Invalid, Detail: "design artifact " + art.ID + " is a " + art.Format + " document, not a site (otto-site)"}
	}
	return art, nil
}
func (h *Handler) siteVersion(r *http.Request, a designhall.DesignArtifact, sel *string) (designhall.DesignVersion, error) {
	if sel != nil && trim(*sel) != "" {
		return h.o.Service.ResolveVersion(r.Context(), a, trim(*sel))
	}
	if a.HeadVersionID == nil {
		return designhall.DesignVersion{}, notFound("site " + a.ID + " has no saved version yet")
	}
	v, e := h.o.Service.Store().GetVersion(r.Context(), *a.HeadVersionID)
	if e != nil {
		return designhall.DesignVersion{}, e
	}
	if v == nil {
		return designhall.DesignVersion{}, notFound("design version " + *a.HeadVersionID)
	}
	return *v, nil
}
func (h *Handler) exportRoute(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "SiteExportReq", Fields: []httpjson.Field{{Name: "target", Kind: httpjson.String, Required: true}, {Name: "version", Kind: httpjson.String, Nullable: true, Default: true}}})
	if !ok {
		return
	}
	raw := *httpjson.StringField(fields, "target")
	target := lowerASCII(trim(raw))
	if target != "zip" && target != "local" {
		problem(w, core.Error{Kind: core.Invalid, Detail: "target must be zip or local, not " + rustdebug.Quote(raw) + " (publishing outside this Mac is not built)"})
		return
	}
	art, e := h.loadSite(r, a, id, auth.Editor)
	if e != nil {
		problem(w, e)
		return
	}
	v, e := h.siteVersion(r, art, httpjson.StringField(fields, "version"))
	if e != nil {
		problem(w, e)
		return
	}
	b, e := h.o.Service.VersionBytes(r.Context(), v)
	if e != nil {
		problem(w, e)
		return
	}
	doc, e := ParseSiteDoc(b)
	if e != nil {
		problem(w, e)
		return
	}
	if len(doc.Pages) == 0 {
		problem(w, core.Error{Kind: core.Invalid, Detail: "this site has no pages yet — pick a template or add a page first"})
		return
	}
	mode := assetMode{kind: modePins}
	if target == "zip" {
		mode.kind = modeFiles
	}
	guard, e := h.o.Service.Blobs().ReferenceGuard(r.Context())
	if e != nil {
		problem(w, e)
		return
	}
	defer guard.Release()
	if e = revalidateSite(doc); e != nil {
		problem(w, e)
		return
	}
	resolved, e := resolve(r.Context(), h.o.Service, h.o.Policy, a.EffectiveUser, art, v, doc, nil, mode)
	if e != nil {
		problem(w, e)
		return
	}
	pinned, e := orderedjson.Marshal(resolved.Pinned)
	if e != nil {
		problem(w, core.Error{Kind: core.Internal, Detail: "pinned set: " + e.Error()})
		return
	}
	if target == "zip" {
		files, e := StaticFiles(doc, resolved, MaxExportBytes)
		if e != nil {
			problem(w, e)
			return
		}
		var total uint64
		for _, f := range files {
			total += uint64(len(f.Bytes))
		}
		if total > MaxExportBytes {
			problem(w, core.Error{Kind: core.PayloadTooLarge, Detail: "the export would be " + strconv.FormatUint(total/(1024*1024), 10) + " MB (cap 150 MB)"})
			return
		}
		archive := WriteZIP(files, DOSDatetime(v.CreatedAt))
		publish, e := h.o.Service.Store().InsertPublish(r.Context(), designhall.NewPublish{ArtifactID: art.ID, VersionID: v.ID, Target: "zip", PinnedSet: pinned, CreatedBy: a.EffectiveUser.ID})
		if e != nil {
			problem(w, e)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="`+ZIPName(art.Title, v.Seq)+`"`)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Design-Version", v.ID)
		w.Header().Set("X-Design-Seq", strconv.FormatInt(v.Seq, 10))
		w.Header().Set("X-Design-Publish", publish.ID)
		w.WriteHeader(200)
		_, _ = w.Write(archive)
		return
	}
	base := "/api/v1/design/artifacts/" + art.ID + "/preview"
	url := base + "?version=" + querySafe(v.ID)
	publish, e := h.o.Service.Store().InsertPublish(r.Context(), designhall.NewPublish{ArtifactID: art.ID, VersionID: v.ID, Target: "local", URL: &url, PinnedSet: pinned, CreatedBy: a.EffectiveUser.ID})
	if e != nil {
		problem(w, e)
		return
	}
	query := "?publish=" + querySafe(publish.ID)
	pages := []SitePage{}
	for i, p := range doc.Pages {
		u := base
		if seg := PreviewSegment(doc, i); seg != nil {
			u += "/" + *seg
		}
		pages = append(pages, SitePage{p.ID, p.Title, p.Slug, PageFileName(doc, i), u + query})
	}
	respond(w, 200, SiteLocalResponse{Publish: publish, URL: base + query, Pages: pages, Pinned: resolved.Pinned, Warnings: resolved.Warnings})
}
func (h *Handler) publishes(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	art, e := h.o.Service.Store().RequireArtifact(r.Context(), id)
	if e == nil {
		e = h.o.Policy.Workspace(r.Context(), a.EffectiveUser, art.WorkspaceID, auth.Viewer)
	}
	if e != nil {
		problem(w, e)
		return
	}
	rows, e := h.o.Service.Store().ListPublishes(r.Context(), id)
	if e != nil {
		problem(w, e)
		return
	}
	respond(w, 200, rows)
}
func (h *Handler) preview(w http.ResponseWriter, r *http.Request, a auth.Context, id, page string) {
	q, ok := previewQuery(w, r)
	if !ok {
		return
	}
	art, e := h.loadSite(r, a, id, auth.Viewer)
	if e != nil {
		problem(w, e)
		return
	}
	pid := trim(q["publish"])
	var v designhall.DesignVersion
	var pinned *[]PinnedRef
	if pid != "" {
		rows, err := h.o.Service.Store().ListPublishes(r.Context(), art.ID)
		if err != nil {
			problem(w, err)
			return
		}
		var found *designhall.DesignPublish
		for i := range rows {
			if rows[i].ID == pid {
				found = &rows[i]
				break
			}
		}
		if found == nil {
			problem(w, notFound("publish "+pid+" of site "+art.ID))
			return
		}
		row, err := h.o.Service.Store().GetVersion(r.Context(), found.VersionID)
		if err != nil {
			problem(w, err)
			return
		}
		if row == nil {
			problem(w, notFound("design version "+found.VersionID))
			return
		}
		v = *row
		pinned = parsePinnedSet(found.PinnedSet)
	} else {
		var sel *string
		if s, exists := q["version"]; exists {
			sel = &s
		}
		v, e = h.siteVersion(r, art, sel)
		if e != nil {
			problem(w, e)
			return
		}
	}
	b, e := h.o.Service.VersionBytes(r.Context(), v)
	if e != nil {
		problem(w, e)
		return
	}
	doc, e := ParseSiteDoc(b)
	if e != nil {
		problem(w, e)
		return
	}
	if e = revalidateSite(doc); e != nil {
		problem(w, e)
		return
	}
	var seg *string
	if page != "" {
		seg = &page
	}
	idx := PageIndex(doc, seg)
	if idx == nil {
		problem(w, notFound("page "+rustdebug.Quote(page)+" of site "+art.ID))
		return
	}
	resolved, e := resolve(r.Context(), h.o.Service, h.o.Policy, a.EffectiveUser, art, v, doc, pinned, assetMode{kind: modeInline, remaining: MaxPreviewInline})
	if e != nil {
		problem(w, e)
		return
	}
	query := ""
	if pid != "" {
		query = "?publish=" + querySafe(pid)
	} else if sel := trim(q["version"]); sel != "" {
		query = "?version=" + querySafe(sel)
	}
	html := PreviewHTML(doc, *idx, resolved, "/api/v1/design/artifacts/"+art.ID+"/preview", query)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(html)))
	w.Header().Set("Content-Security-Policy", PreviewCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Design-Version", v.ID)
	w.Header().Set("X-Design-Seq", strconv.FormatInt(v.Seq, 10))
	w.WriteHeader(200)
	_, _ = w.Write([]byte(html))
}
func querySafe(s string) string {
	out := []byte{}
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			out = append(out, byte(c))
			if len(out) == 80 {
				break
			}
		}
	}
	return string(out)
}
func formPart(s string) string {
	out := []byte{}
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			out = append(out, ' ')
		} else if s[i] == '%' && i+2 < len(s) {
			n, e := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if e == nil {
				out = append(out, byte(n))
				i += 2
			} else {
				out = append(out, s[i])
			}
		} else {
			out = append(out, s[i])
		}
	}
	return rustutf8.Lossy(out)
}
func previewQuery(w http.ResponseWriter, r *http.Request) (map[string]string, bool) {
	q := map[string]string{}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		k = formPart(k)
		if k != "version" && k != "publish" {
			continue
		}
		if _, found := q[k]; found {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
			return nil, false
		}
		q[k] = formPart(v)
	}
	return q, true
}

func revalidateSite(doc SiteDoc) error {
	raw, e := orderedjson.Marshal(doc)
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return e
	}
	if e = designhall.ValidateSite(v); e != nil {
		var ce core.Error
		if errors.As(e, &ce) {
			return core.Error{Kind: core.Invalid, Detail: "invalid site: Invalid(" + rustdebug.Quote(ce.Detail) + ")"}
		}
		return e
	}
	return nil
}
