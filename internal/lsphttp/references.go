package lsphttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/lsp"
	"otto/internal/serdejson"
)

const referencesPath = "/api/v1/ide/lsp/references"
const definitionPath = "/api/v1/ide/lsp/definition"
const implementationPath = "/api/v1/ide/lsp/implementation"

func isDocumentLookupPath(path string) bool {
	return path == referencesPath || path == definitionPath || path == implementationPath
}

var referenceFoldersField = httpjson.Field{
	Name: "project_folders", Aliases: []string{"projectFolders"}, Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.String},
}

var referenceTargetSchema = httpjson.Schema{Name: "IdeTargetSpec", Fields: []httpjson.Field{
	{Name: "kind", Kind: httpjson.Enum, Variants: []string{"local", "ssh"}, Default: true},
	{Name: "root", Kind: httpjson.String, Required: true},
	{Name: "workspace_id", Kind: httpjson.String, Default: true, Nullable: true},
	{Name: "connection_id", Kind: httpjson.String, Default: true, Nullable: true},
	{Name: "additional_roots", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.String}},
	referenceFoldersField,
}}

var referencesSchema = httpjson.Schema{Name: "IdeReferencesReq", Fields: []httpjson.Field{
	{Name: "target", Kind: httpjson.Struct, Schema: &referenceTargetSchema, Required: true},
	{Name: "path", Kind: httpjson.String, Required: true},
	{Name: "line", Kind: serdejson.Uint32, Required: true},
	{Name: "column", Kind: serdejson.Uint32, Default: true},
	{Name: "character", Kind: serdejson.Uint32, Default: true, Nullable: true},
	{Name: "symbol", Kind: httpjson.String, Default: true, Nullable: true},
	{Name: "content", Kind: httpjson.String, Default: true, Nullable: true},
	referenceFoldersField,
}}

type referenceTarget struct {
	Kind           string   `json:"kind"`
	Root           string   `json:"root"`
	ConnectionID   string   `json:"connection_id"`
	Additional     []string `json:"additional_roots"`
	ProjectFolders []string `json:"project_folders"`
}

type referenceLocation struct {
	Path    string `json:"path"`
	Line    uint32 `json:"line"`
	Column  uint32 `json:"column"`
	Preview string `json:"preview"`
}

func (h *Handler) documentLookup(w http.ResponseWriter, r *http.Request, actor auth.Context, lookupPath string) {
	operation := "reference"
	supported := "only local Go IDE references are supported"
	missingLocation := ""
	openDocument := h.o.Pool.OpenDocumentReferences
	switch lookupPath {
	case definitionPath:
		operation = "definition"
		supported = "only local Go IDE definition lookup is supported"
		missingLocation = "a definition"
		openDocument = h.o.Pool.OpenDocumentDefinition
	case implementationPath:
		operation = "implementation"
		supported = "only local Go IDE implementation lookup is supported"
		missingLocation = "an implementation"
		openDocument = h.o.Pool.OpenDocumentImplementation
	}
	if actor.ManagedSessionID != nil || actor.MCPSessionID != nil {
		problem(w, r, forbidden("this credential cannot query a language server"))
		return
	}
	input, ok := httpjson.Decode(w, r, referencesSchema)
	if !ok {
		return
	}
	var target referenceTarget
	if e := json.Unmarshal(input["target"], &target); e != nil || (target.Kind != "" && target.Kind != "local") || target.ConnectionID != "" {
		problem(w, r, invalid(supported))
		return
	}
	var rawPath, symbol string
	var line, column uint32
	var folders []string
	_ = json.Unmarshal(input["path"], &rawPath)
	_ = json.Unmarshal(input["symbol"], &symbol)
	_ = json.Unmarshal(input["line"], &line)
	_ = json.Unmarshal(input["column"], &column)
	if column == 0 {
		_ = json.Unmarshal(input["character"], &column)
	}
	if column == 0 {
		column = 1
	}
	if line == 0 || line > 1<<31 || column > 1<<31 {
		problem(w, r, invalid("invalid reference position"))
		return
	}
	_ = json.Unmarshal(input["project_folders"], &folders)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	roots, e := h.referenceRoots(ctx, actor.EffectiveUser, target, folders)
	if e != nil {
		problem(w, r, e)
		return
	}
	rawPath, ok = localReferencePath(rawPath)
	if !ok {
		problem(w, r, invalid("invalid local reference path"))
		return
	}
	if !filepath.IsAbs(rawPath) {
		rawPath = filepath.Join(roots[0], rawPath)
	}
	if !strings.EqualFold(filepath.Ext(rawPath), ".go") {
		problem(w, r, invalid(supported))
		return
	}
	path, ok := canonicalReferenceFile(rawPath)
	leaseRoot := referenceRoot(path, roots)
	if !ok || leaseRoot == "" || h.referenceFileDenied(path, actor.EffectiveUser) {
		problem(w, r, forbidden("document is outside the authorized reference roots"))
		return
	}
	key := lsp.PoolKey{Owner: actor.EffectiveUser.ID, Lang: "go", Root: leaseRoot}
	reply, e := openDocument(ctx, key, referenceURIs(rawPath, path), line-1, column-1)
	if e != nil {
		status, code := http.StatusBadGateway, "upstream"
		if errors.Is(e, lsp.ErrReferenceLeaseUnavailable) {
			status, code = http.StatusServiceUnavailable, "server_unavailable"
		}
		message := e.Error()
		if lookupPath != referencesPath {
			switch {
			case errors.Is(e, lsp.ErrReferenceLeaseUnavailable):
				message = "Go " + operation + " requires an initialized language server with the file open"
			case errors.Is(e, lsp.ErrReferenceRequestFailed):
				message = "Go language server could not find " + missingLocation
			}
		}
		respond(w, r, status, map[string]string{"code": code, "message": message})
		return
	}
	locations, e := h.referenceLocations(ctx, actor.EffectiveUser, roots, reply, lookupPath != referencesPath)
	if ctx.Err() != nil {
		respond(w, r, http.StatusGatewayTimeout, map[string]string{"code": "upstream", "message": "Go " + operation + " lookup timed out"})
		return
	}
	if e != nil {
		respond(w, r, http.StatusBadGateway, map[string]string{"code": "upstream", "message": "invalid Go " + operation + " locations"})
		return
	}
	respond(w, r, http.StatusOK, map[string]any{
		"symbol": strings.TrimSpace(symbol), "locations": locations, "source": "lsp",
	})
}

func (h *Handler) referenceRoots(ctx context.Context, user identity.User, target referenceTarget, folders []string) ([]string, error) {
	rawRoots := []string{target.Root}
	rawRoots = append(rawRoots, target.Additional...)
	rawRoots = append(rawRoots, target.ProjectFolders...)
	rawRoots = append(rawRoots, folders...)
	roots := make([]string, 0, len(rawRoots))
	seen := map[string]bool{}
	for i, raw := range rawRoots {
		if i > 0 && strings.TrimSpace(raw) == "" {
			continue
		}
		path, local := localReferencePath(raw)
		if !local || !filepath.IsAbs(path) {
			return nil, invalid("reference root must be a local absolute directory")
		}
		root, e := filepath.EvalSymlinks(path)
		if e != nil {
			return nil, invalid("reference root does not exist")
		}
		if seen[root] {
			continue
		}
		if len(roots) == 32 {
			return nil, invalid("too many reference roots")
		}
		info, e := os.Stat(root)
		if e != nil || !info.IsDir() {
			return nil, invalid("reference root must be a directory")
		}
		if h.o.Protected.IsDeniedDir(root) {
			return nil, forbidden("reference root is protected")
		}
		if e = h.authorizeRoot(ctx, user, root); e != nil {
			return nil, e
		}
		seen[root] = true
		roots = append(roots, root)
	}
	return roots, nil
}

// Match the deepest authorized project root, as the editor does for an attached folder.
func referenceRoot(path string, roots []string) string {
	selected := ""
	for _, root := range roots {
		if len(root) > len(selected) && within(path, root) {
			selected = root
		}
	}
	return selected
}

func canonicalReferenceFile(path string) (string, bool) {
	if !filepath.IsAbs(path) {
		return "", false
	}
	full, err := filepath.EvalSymlinks(path)
	if err == nil {
		info, e := os.Stat(full)
		return full, e == nil && info.Mode().IsRegular()
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	// An open, not-yet-saved document may be prospective, but a broken symlink is not.
	if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		return "", false
	}
	parent, e := filepath.EvalSymlinks(filepath.Dir(path))
	if e != nil {
		return "", false
	}
	return filepath.Join(parent, filepath.Base(path)), true
}

func localReferencePath(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(raw), "file://") {
		uri, err := url.Parse(raw)
		if err != nil || uri.User != nil || (uri.Host != "" && !strings.EqualFold(uri.Host, "localhost")) ||
			uri.Fragment != "" || uri.RawQuery != "" || uri.ForceQuery || !filepath.IsAbs(uri.Path) {
			return "", false
		}
		raw = uri.Path
	}
	if raw == "" || strings.Contains(raw, "://") || strings.HasPrefix(raw, "jar:") || strings.ContainsRune(raw, 0) {
		return "", false
	}
	return filepath.Clean(raw), true
}

func referenceURIs(raw, canonical string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(path string) {
		uri := (&url.URL{Scheme: "file", Path: path}).String()
		if !seen[uri] {
			seen[uri] = true
			out = append(out, uri)
		}
	}
	add(raw)
	add(canonical)
	if runtime.GOOS == "darwin" && (strings.HasPrefix(canonical, "/private/tmp/") || strings.HasPrefix(canonical, "/private/var/")) {
		add(strings.TrimPrefix(canonical, "/private"))
	}
	return out
}

func (h *Handler) referenceFileDenied(path string, user identity.User) bool {
	if h.o.ScratchRoot != nil {
		if _, allowed := h.o.ScratchRoot(user, path); !allowed {
			return true
		}
	}
	return h.o.Protected.IsDeniedFile(path) || h.o.Protected.IsDeniedDir(path) ||
		(!user.IsRoot && h.o.Protected.InProtectedDir(path))
}

type lspLocationRange struct {
	Start *struct {
		Line      *uint32 `json:"line"`
		Character *uint32 `json:"character"`
	} `json:"start"`
}

type lspLocationReply struct {
	URI                  string           `json:"uri"`
	Range                lspLocationRange `json:"range"`
	TargetURI            string           `json:"targetUri"`
	TargetSelectionRange lspLocationRange `json:"targetSelectionRange"`
}

func (h *Handler) referenceLocations(ctx context.Context, user identity.User, roots []string, data json.RawMessage, navigation bool) ([]referenceLocation, error) {
	var locations []lspLocationReply
	if wire := bytes.TrimSpace(data); navigation && len(wire) != 0 && wire[0] == '{' {
		var loc lspLocationReply
		if e := json.Unmarshal(data, &loc); e != nil {
			return nil, e
		}
		locations = []lspLocationReply{loc}
	} else if e := json.Unmarshal(data, &locations); e != nil {
		return nil, e
	}
	out := make([]referenceLocation, 0, min(len(locations), 500))
	for _, loc := range locations {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start := loc.Range.Start
		if navigation && loc.URI == "" {
			loc.URI, start = loc.TargetURI, loc.TargetSelectionRange.Start
		}
		if start == nil || start.Line == nil || start.Character == nil ||
			*start.Line >= 1<<31 || *start.Character >= 1<<31 || !strings.HasPrefix(strings.ToLower(loc.URI), "file://") {
			continue
		}
		raw, ok := localReferencePath(loc.URI)
		if !ok {
			continue
		}
		path, ok := canonicalReferenceFile(raw)
		if !ok || referenceRoot(path, roots) == "" || h.referenceFileDenied(path, user) {
			continue
		}
		out = append(out, referenceLocation{Path: path, Line: *start.Line + 1, Column: *start.Character + 1})
		if len(out) == 500 {
			break
		}
	}
	return out, nil
}
