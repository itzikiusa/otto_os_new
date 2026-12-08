package filesystemhttp

import (
	"context"
	"encoding/json"
	"go/format"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/httpjson"
)

var ideFormatSlots = make(chan struct{}, 4)

var ideFormatFields = httpjson.Schema{Name: "IdeFormatReq", Fields: []httpjson.Field{
	{Name: "target", Kind: httpjson.Struct, Schema: &ideTargetFields, Required: true},
	{Name: "path", Kind: httpjson.String, Required: true},
	{Name: "content", Kind: httpjson.String, Required: true},
	{Name: "language", Kind: httpjson.String, Nullable: true},
	{Name: "organize_imports", Kind: httpjson.Bool},
}}

type ideFormatResult struct {
	Formatted string `json:"formatted"`
	Changed   bool   `json:"changed"`
	Formatter string `json:"formatter"`
}

func (h *handler) serveIDEFormat(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	fields, ok := httpjson.DecodeLimit(w, r, ideFormatFields, maxIDEWriteBody)
	if !ok {
		return
	}
	var target struct {
		Kind         string `json:"kind"`
		Root         string `json:"root"`
		ConnectionID string `json:"connection_id"`
	}
	if err := json.Unmarshal(fields["target"], &target); err != nil || (target.Kind != "" && target.Kind != "local") || strings.TrimSpace(target.ConnectionID) != "" {
		problem(w, r, invalid("only local Go document formatting is supported"))
		return
	}
	if imports := httpjson.BoolField(fields, "organize_imports"); imports != nil && *imports {
		problem(w, r, invalid("organizing Go imports is not supported by this formatter"))
		return
	}
	if hint := httpjson.StringField(fields, "language"); hint != nil {
		lang := strings.ToLower(strings.TrimSpace(*hint))
		if lang != "" && lang != "plaintext" && lang != "go" {
			problem(w, r, invalid("only local Go document formatting is supported"))
			return
		}
	}
	content := *httpjson.StringField(fields, "content")
	if len(content) > maxIDEFileBytes || strings.ContainsRune(content, 0) {
		problem(w, r, invalid("formatting requires source within the IDE text file limit"))
		return
	}
	path := *httpjson.StringField(fields, "path")
	result, err := filesystemWork(r.Context(), ideFormatSlots, 5*time.Second, func(ctx context.Context) (any, error) {
		if err := checkCancel(ctx); err != nil {
			return nil, err
		}
		file, err := h.resolveIDEFile(ctx, actor.EffectiveUser, target.Root, path, false)
		if err != nil {
			return nil, err
		}
		defer file.dir.Close()
		if !strings.EqualFold(filepath.Ext(file.path), ".go") {
			return nil, invalid("only local Go document formatting is supported")
		}
		opened, _, err := file.open()
		if err != nil {
			return nil, err
		}
		opened.Close()
		if err := checkCancel(ctx); err != nil {
			return nil, err
		}
		formatted, err := format.Source([]byte(content))
		if ctx.Err() != nil {
			return nil, canceled()
		}
		if err != nil {
			// The existing builtin fallback leaves an invalid Go draft unchanged.
			return ideFormatResult{Formatted: content, Formatter: "builtin"}, nil
		}
		text := string(formatted)
		return ideFormatResult{Formatted: text, Changed: text != content, Formatter: "gofmt"}, nil
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, result)
}
