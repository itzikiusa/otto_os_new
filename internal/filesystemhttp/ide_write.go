package filesystemhttp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/fsio"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/keyedlocks"
	"otto/internal/serdejson"
)

const maxIDEWriteBody = 16 * 1024 * 1024

var ideWriteSlots = make(chan struct{}, 4)
var ideWrites = keyedlocks.New[string]()

var ideTargetFields = httpjson.Schema{Name: "IdeTargetSpec", Fields: []httpjson.Field{
	{Name: "kind", Kind: httpjson.Enum, Variants: []string{"local", "ssh"}, Default: true},
	{Name: "root", Kind: httpjson.String, Required: true},
	{Name: "workspace_id", Kind: httpjson.String, Nullable: true},
	{Name: "connection_id", Kind: httpjson.String, Nullable: true},
	{Name: "additional_roots", Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.String}, Default: true},
	{Name: "project_folders", Aliases: []string{"projectFolders"}, Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.String}, Default: true},
}}

var ideWriteFields = httpjson.Schema{Name: "IdeFileWriteReq", Fields: []httpjson.Field{
	{Name: "target", Kind: httpjson.Struct, Schema: &ideTargetFields, Required: true},
	{Name: "path", Kind: httpjson.String, Required: true},
	{Name: "content", Kind: httpjson.String, Required: true},
	{Name: "expected_sha256", Kind: httpjson.String, Nullable: true},
	{Name: "create_dirs", Kind: httpjson.Bool, Default: true},
	{Name: "allow_overwrite_large", Kind: httpjson.Bool, Default: true},
	{Name: "local_history_enabled", Aliases: []string{"record_local_history"}, Kind: httpjson.Bool, Default: true},
	{Name: "local_history_retention_days", Kind: serdejson.Uint32, Nullable: true},
}}

type ideFileWrite struct {
	Path   string `json:"path"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

func (h *handler) serveIDEWrite(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	select {
	case ideWriteSlots <- struct{}{}:
		defer func() { <-ideWriteSlots }()
	default:
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "Filesystem access is busy. Retry shortly."})
		return
	}
	fields, ok := httpjson.DecodeLimit(w, r, ideWriteFields, maxIDEWriteBody)
	if !ok {
		return
	}
	var target struct {
		Kind         string `json:"kind"`
		Root         string `json:"root"`
		ConnectionID string `json:"connection_id"`
	}
	if err := json.Unmarshal(fields["target"], &target); err != nil {
		problem(w, r, invalid("invalid IDE file target"))
		return
	}
	if (target.Kind != "" && target.Kind != "local") || strings.TrimSpace(target.ConnectionID) != "" {
		problem(w, r, invalid("only local IDE file targets are supported"))
		return
	}
	if create := httpjson.BoolField(fields, "create_dirs"); create != nil && *create {
		problem(w, r, invalid("creating directories is not supported by local editor Save"))
		return
	}
	if override := httpjson.BoolField(fields, "allow_overwrite_large"); override != nil && *override {
		problem(w, r, invalid("large-file overwrite is not supported by local editor Save"))
		return
	}
	content := *httpjson.StringField(fields, "content")
	if strings.ContainsRune(content, 0) {
		problem(w, r, forbidden("binary content cannot be saved through the text editor"))
		return
	}
	out, err := h.writeIDEFile(r.Context(), actor.EffectiveUser, target.Root, *httpjson.StringField(fields, "path"), content,
		httpjson.StringField(fields, "expected_sha256"))
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, out)
}

func ideSaveConflict(path string) error {
	return core.Error{Kind: core.Conflict, Detail: "file '" + path + "' changed on disk before save"}
}

func (h *handler) writeIDEFile(ctx context.Context, user identity.User, root, path, content string, expected *string) (ideFileWrite, error) {
	var out ideFileWrite
	target, err := h.resolveIDEFile(ctx, user, root, path, true)
	if err != nil {
		return out, err
	}
	defer target.dir.Close()
	guard, err := ideWrites.Lock(ctx, target.path)
	if err != nil {
		return out, checkCancel(ctx)
	}
	defer guard.Close()
	file, info, err := target.open()
	if err != nil {
		var problem core.Error
		if errors.As(err, &problem) && problem.Kind == core.NotFound {
			return out, core.Error{Kind: core.Conflict, Detail: "file '" + target.path + "' was deleted on disk before save"}
		}
		return out, err
	}
	defer file.Close()
	if info.Mode().Perm()&0222 == 0 {
		return out, forbidden("file is read-only")
	}
	if info.Size() > maxIDEFileBytes {
		return out, core.Error{Kind: core.Conflict, Detail: "refusing to overwrite >4 MiB file from a truncated buffer"}
	}
	old, err := io.ReadAll(io.LimitReader(file, maxIDEFileBytes+1))
	if err != nil {
		return out, filesystemError("read existing file for conflict check", target.path, err)
	}
	if len(old) > maxIDEFileBytes {
		return out, core.Error{Kind: core.Conflict, Detail: "refusing to overwrite >4 MiB file from a truncated buffer"}
	}
	if bytes.IndexByte(old, 0) >= 0 || !utf8.Valid(old) {
		return out, forbidden("file is read-only because it is binary or invalid UTF-8")
	}
	current, err := file.Stat()
	if err != nil || !fsio.SameFileVersion(info, current) {
		return out, ideSaveConflict(target.path)
	}
	if expected != nil && *expected != "" {
		sum := sha256.Sum256(old)
		actual := hex.EncodeToString(sum[:])
		if !strings.EqualFold(actual, *expected) {
			return out, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("file '%s' changed on disk (expected sha256 %s, actual %s)", target.path, *expected, actual)}
		}
	}
	if err = fsio.ReplaceRootFile(ctx, target.dir, target.name, content, info); err != nil {
		if errors.Is(err, fsio.ErrRootFileChanged) {
			return out, ideSaveConflict(target.path)
		}
		if ctx.Err() != nil {
			return out, checkCancel(ctx)
		}
		return out, filesystemError("save file", target.path, err)
	}
	saved := sha256.Sum256([]byte(content))
	return ideFileWrite{Path: displayPath(target.path), Size: len(content), SHA256: hex.EncodeToString(saved[:])}, nil
}
