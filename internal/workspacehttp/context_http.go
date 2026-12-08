package workspacehttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/workspaces"
)

type ContextOptions struct {
	Options
	Engine ContextEngine
}
type contextHandler struct {
	base   *handler
	engine ContextEngine
}

func NewContext(o ContextOptions) (http.Handler, error) {
	base, e := prepare(o.Options, true)
	if e != nil {
		return nil, e
	}
	if o.Engine == nil {
		return nil, errors.New("workspacehttp: actual context engine is required")
	}
	return &contextHandler{&handler{base}, o.Engine}, nil
}
func contextRoute(r *http.Request) route {
	tail, ok := strings.CutPrefix(r.URL.EscapedPath(), "/api/v1/workspaces/")
	if !ok {
		return route{}
	}
	parts := strings.Split(tail, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] != "context" {
		return route{}
	}
	pattern := "/api/v1/workspaces/{id}/context"
	if len(parts) == 2 {
		return route{pattern: pattern, id: parts[0], allow: "GET,HEAD,PUT", allowed: r.Method == "GET" || r.Method == "HEAD" || r.Method == "PUT"}
	}
	if len(parts) == 3 && (parts[2] == "materialize" || parts[2] == "preview") {
		return route{pattern: pattern + "/" + parts[2], id: parts[0], allow: "POST", allowed: r.Method == "POST"}
	}
	return route{}
}
func (h *contextHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt := contextRoute(r)
	if rt.pattern == "" {
		w.WriteHeader(404)
		return
	}
	if !rt.allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	a, ok := h.base.authenticate(w, r)
	if !ok {
		return
	}
	// Source's outer scratch_guard follows auth but precedes feature policy and
	// handler extractors, including the JSON body and path UTF-8 checks.
	if decoded, e := url.PathUnescape(rt.id); e == nil && decoded == workspaces.ScratchWorkspaceID {
		w.WriteHeader(404)
		return
	}
	if e := h.base.o.Policy.Authorize(r, a, rt.pattern); e != nil {
		problem(w, r, e)
		return
	}
	id, ok := pathID(w, rt.id)
	if !ok {
		return
	}
	var fields map[string]json.RawMessage
	materialize := strings.HasSuffix(rt.pattern, "/materialize")
	preview := strings.HasSuffix(rt.pattern, "/preview")
	var providers []string
	if materialize {
		var seen bool
		for _, entry := range strings.Split(r.URL.RawQuery, "&") {
			if entry == "" {
				continue
			}
			key, value, _ := strings.Cut(entry, "=")
			if decodeForm(key) != "provider" {
				continue
			}
			if seen {
				httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `provider`")
				return
			}
			seen = true
			providers = []string{decodeForm(value)}
		}
	} else if preview {
		fields, ok = httpjson.Decode(w, r, previewSchema())
		if !ok {
			return
		}
	} else if r.Method == "PUT" {
		fields, ok = httpjson.Decode(w, r, contextUpdateSchema())
		if !ok {
			return
		}
	}
	need := auth.Viewer
	if materialize {
		need = auth.Editor
	} else if r.Method == "PUT" {
		need = auth.Admin
	}
	if e := h.base.o.Policy.Workspace(r.Context(), a, id, need); e != nil {
		problem(w, r, e)
		return
	}
	ws, e := h.base.o.Repo.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if !materialize && !preview {
		if r.Method == "PUT" {
			raw, _ := json.Marshal(fields)
			var req workspaces.UpdateWorkspaceContextReq
			if e = json.Unmarshal(raw, &req); e != nil {
				problem(w, r, e)
				return
			}
			ws, e = h.base.o.Repo.UpdateContext(r.Context(), id, req)
			if e != nil {
				problem(w, r, e)
				return
			}
		}
		write(w, r, 200, ConfigFromSettings(ws.Settings))
		return
	}
	cfg := ConfigFromSettings(ws.Settings)
	cwd := ws.RootPath
	if preview {
		overrides := make(map[string]json.RawMessage)
		for key, raw := range fields {
			if key == "provider" || key == "cwd" {
				continue
			}
			if string(raw) == "null" && key != "skills" && key != "soul" {
				continue
			}
			overrides[key] = raw
		}
		applyConfig(&cfg, overrides)
		if p := httpjson.StringField(fields, "provider"); p != nil {
			providers = []string{*p}
		}
		cwd, e = ResolvePreviewCWD(ws.RootPath, httpjson.StringField(fields, "cwd"))
		if e != nil {
			problem(w, r, e)
			return
		}
	}
	if providers == nil {
		providers = []string{"claude", "codex", "agy"}
	}
	if materialize {
		out := make([]MaterializeProviderResult, 0, len(providers))
		for _, p := range providers {
			v, e := h.engine.Materialize(r.Context(), cfg, cwd, p)
			if e != nil {
				problem(w, r, e)
				return
			}
			out = append(out, v)
		}
		write(w, r, 200, struct {
			Results []MaterializeProviderResult `json:"provider_results"`
		}{out})
		return
	}
	out := make([]PreviewProvider, 0, len(providers))
	for _, p := range providers {
		v, e := h.engine.Preview(r.Context(), cfg, cwd, p)
		if e != nil {
			problem(w, r, e)
			return
		}
		out = append(out, v)
	}
	write(w, r, 200, struct {
		Providers []PreviewProvider `json:"providers"`
	}{out})
}
func ResolvePreviewCWD(root string, cwd *string) (string, error) {
	if cwd == nil {
		return root, nil
	}
	canon := func(path string) (string, error) {
		p, e := filepath.EvalSymlinks(path)
		if e != nil {
			return "", e
		}
		return filepath.Abs(p)
	}
	cr, e := canon(root)
	if e != nil {
		return "", invalid("workspace root does not resolve: " + e.Error())
	}
	cc, e := canon(*cwd)
	if e != nil {
		return "", invalid("cwd does not resolve: " + e.Error())
	}
	rel, e := filepath.Rel(cr, cc)
	if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", forbidden("cwd must be inside the workspace root")
	}
	return cc, nil
}

// form_urlencoded's parser tolerates malformed percent escapes and replaces
// each ill-formed UTF-8 sequence, unlike net/url.ParseQuery's stricter rules.
func decodeForm(s string) string {
	bytes := []byte(strings.ReplaceAll(s, "+", " "))
	decoded := make([]byte, 0, len(bytes))
	hex := func(b byte) (byte, bool) {
		switch {
		case b >= '0' && b <= '9':
			return b - '0', true
		case b >= 'a' && b <= 'f':
			return b - 'a' + 10, true
		case b >= 'A' && b <= 'F':
			return b - 'A' + 10, true
		}
		return 0, false
	}
	for i := 0; i < len(bytes); i++ {
		if bytes[i] == '%' && i+2 < len(bytes) {
			hi, a := hex(bytes[i+1])
			lo, b := hex(bytes[i+2])
			if a && b {
				decoded = append(decoded, hi*16+lo)
				i += 2
				continue
			}
		}
		decoded = append(decoded, bytes[i])
	}
	var out strings.Builder
	for len(decoded) > 0 {
		r, n := utf8.DecodeRune(decoded)
		if r == utf8.RuneError && n == 1 {
			// Match Rust Utf8Error.error_len: preserve a valid continuation
			// prefix as one invalid sequence, stopping before the bad byte.
			width := 1
			lead := decoded[0]
			switch {
			case lead >= 0xc2 && lead <= 0xdf:
				width = 2
			case lead >= 0xe0 && lead <= 0xef:
				width = 3
			case lead >= 0xf0 && lead <= 0xf4:
				width = 4
			}
			take := 1
			for take < width && take < len(decoded) {
				b := decoded[take]
				valid := b >= 0x80 && b <= 0xbf
				if take == 1 {
					switch lead {
					case 0xe0:
						valid = b >= 0xa0 && b <= 0xbf
					case 0xed:
						valid = b >= 0x80 && b <= 0x9f
					case 0xf0:
						valid = b >= 0x90 && b <= 0xbf
					case 0xf4:
						valid = b >= 0x80 && b <= 0x8f
					}
				}
				if !valid {
					break
				}
				take++
			}
			out.WriteRune(utf8.RuneError)
			decoded = decoded[take:]
			continue
		}
		out.WriteRune(r)
		decoded = decoded[n:]
	}
	return out.String()
}
