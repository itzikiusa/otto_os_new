package backuphttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/backup/archive"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

const ArchiveBodyLimit = int64(archive.MaxArchiveBytes + 1024*1024)

func stringField(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: true}
}
func list(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}
}
func conflictField() serdejson.Field {
	return serdejson.Field{Name: "conflicts", Kind: serdejson.Enum, Required: true, Variants: []string{"abort", "skip_existing"}}
}
func schema(path string) serdejson.Schema {
	s := serdejson.Schema{}
	settings := serdejson.Field{Name: "settings", Kind: serdejson.Map, Required: true, Element: &serdejson.Field{Kind: serdejson.Value}}
	a := archive.StateArchiveSchema()
	switch path {
	case "/api/v1/settings/import":
		s = serdejson.Schema{Name: "SettingsImportReq", Fields: []serdejson.Field{settings}}
	case "/api/v1/state/restore":
		manifest := serdejson.Schema{Name: "StateManifest", Fields: []serdejson.Field{list("workspace_names"), {Name: "workspace_count", Kind: serdejson.Usize, Required: true}, stringField("migration_level"), stringField("daemon_version"), stringField("snapshot_at")}}
		backup := serdejson.Schema{Name: "StateBackupResp", Fields: []serdejson.Field{settings, list("excluded_keys"), {Name: "manifest", Kind: serdejson.Struct, Schema: &manifest, Required: true}, {Name: "backup_format", Kind: serdejson.Uint32, Required: true}}}
		s = serdejson.Schema{Name: "StateRestoreReq", Fields: []serdejson.Field{{Name: "backup", Kind: serdejson.Struct, Schema: &backup, Required: true}, {Name: "confirm", Kind: serdejson.Bool, Default: true}}}
	case "/api/v1/state/archive/preview":
		s = serdejson.Schema{Name: "ArchivePreviewRequest", Fields: []serdejson.Field{{Name: "archive", Kind: serdejson.Struct, Schema: &a, Required: true}, conflictField()}}
	case "/api/v1/state/archive/restore":
		options := serdejson.Schema{Name: "RestoreOptions", Fields: []serdejson.Field{conflictField(), stringField("preview_token"), {Name: "confirm", Kind: serdejson.Bool, Required: true}}}
		s = serdejson.Schema{Name: "ArchiveRestoreRequest", Fields: []serdejson.Field{{Name: "archive", Kind: serdejson.Struct, Schema: &a, Required: true}}, Flatten: &options}
	case "/api/v1/state/connections/export":
		workspaces := list("workspace_ids")
		workspaces.Required = false
		workspaces.Default = true
		s = serdejson.Schema{Name: "ExportRequest", DenyUnknown: true, Fields: []serdejson.Field{stringField("format"), stringField("scope"), workspaces, {Name: "include_passwords", Kind: serdejson.Bool, Default: true}}}
	case "/api/v1/state/git/status", "/api/v1/state/git/preview":
		s = serdejson.Schema{Name: "RepoRequest", Fields: []serdejson.Field{stringField("repo_path")}}
	case "/api/v1/state/git/export":
		s = serdejson.Schema{Name: "ExportRequest", Fields: []serdejson.Field{stringField("repo_path"), stringField("preview_token")}}
	case "/api/v1/state/git/commit":
		s = serdejson.Schema{Name: "CommitRequest", Fields: []serdejson.Field{stringField("repo_path"), {Name: "expected_head", Kind: serdejson.String, Nullable: true}, stringField("snapshot_digest"), stringField("message")}}
	case "/api/v1/state/git/sync":
		s = serdejson.Schema{Name: "SyncRequest", Fields: []serdejson.Field{stringField("repo_path"), {Name: "expected_head", Kind: serdejson.String, Nullable: true}, stringField("action"), stringField("remote")}}
	case "/api/v1/state/git/restore/preview", "/api/v1/state/git/restore":
		s = serdejson.Schema{Name: "RestoreRequest", Fields: []serdejson.Field{stringField("repo_path"), conflictField(), {Name: "preview_token", Kind: serdejson.String, Default: true}, {Name: "confirm", Kind: serdejson.Bool, Default: true}}}
	}
	return s
}
func decode(w http.ResponseWriter, r *http.Request, path string) (map[string]json.RawMessage, bool) {
	limit := int64(httpjson.DefaultBodyLimit)
	if path == "/api/v1/state/archive/preview" || path == "/api/v1/state/archive/restore" {
		limit = ArchiveBodyLimit
	}
	return httpjson.DecodeLimit(w, r, schema(path), limit)
}
func str(m map[string]json.RawMessage, k string) string {
	p := httpjson.StringField(m, k)
	if p == nil {
		return ""
	}
	return *p
}
func flag(m map[string]json.RawMessage, k string) bool {
	p := httpjson.BoolField(m, k)
	return p != nil && *p
}
func policyOf(m map[string]json.RawMessage) archive.ConflictPolicy {
	v, _ := serdejson.ParseEnum(m["conflicts"], []string{"abort", "skip_existing"})
	return archive.ConflictPolicy(v)
}
func settingsObject(raw []byte) (*orderedjson.Object, error) {
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, e
	}
	return v.(*orderedjson.Object), nil
}
