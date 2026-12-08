// Package backup implements explicit saved-state export and additive restore.
// Authorization belongs to the HTTP host; exports never infer a profile path.
package backup

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"otto/internal/audit"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"otto/internal/settings"
	"otto/internal/state"
)

// Effects must bind the same live registries used by session startup. Import is
// not allowed to silently persist provider changes without updating that runtime.
type Effects interface {
	ReloadProviders(json.RawMessage)
	SetDisabledProviders([]string)
	SetExtraKubeconfigPlugins([]string)
	SetSkipPermissions(bool, json.RawMessage)
}
type Options struct {
	Store            *state.Store
	DataDir, Version string
	Effects          Effects
	Now              func() chronotime.Time
}
type Service struct {
	o        Options
	settings *settings.SettingsRepo
}

func New(o Options) (*Service, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || missingEffects(o.Effects) || o.DataDir == "" {
		return nil, errors.New("backup requires actual state, explicit data directory and live settings effects")
	}
	if o.Now == nil {
		o.Now = chronotime.Now
	}
	return &Service{o: o, settings: settings.New(o.Store)}, nil
}
func missingEffects(e Effects) bool {
	if e == nil {
		return true
	}
	v := reflect.ValueOf(e)
	switch v.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Interface, reflect.Chan:
		return v.IsNil()
	}
	return false
}
func invalid(s string) error  { return core.Error{Kind: core.Invalid, Detail: s} }
func internal(s string) error { return core.Error{Kind: core.Internal, Detail: s} }
func IsSecretKey(key string) bool {
	k := strings.ToLower(strings.ReplaceAll(key, "İ", "i\u0307"))
	for _, part := range []string{"password", "passwd", "secret", "token", "api_key", "apikey", "access_key", "private_key", "credential", "keychain", "keyref", "auth_token"} {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}
func ScrubSettings(raw *orderedjson.Object) (*orderedjson.Object, []string) {
	out := orderedjson.New()
	excluded := []string{}
	raw.Range(func(key string, value any) bool {
		if IsSecretKey(key) {
			excluded = append(excluded, key)
		} else {
			out.Set(key, redact.RedactJSON(value).Value)
		}
		return true
	})
	sort.Strings(excluded)
	return out, excluded
}

type SettingsExport struct {
	Settings     *orderedjson.Object `json:"settings"`
	ExcludedKeys []string            `json:"excluded_keys"`
	ExportFormat uint32              `json:"export_format"`
}
type StateManifest struct {
	WorkspaceNames []string `json:"workspace_names"`
	WorkspaceCount uint     `json:"workspace_count"`
	MigrationLevel string   `json:"migration_level"`
	DaemonVersion  string   `json:"daemon_version"`
	SnapshotAt     string   `json:"snapshot_at"`
}
type StateBackup struct {
	Settings     *orderedjson.Object `json:"settings"`
	ExcludedKeys []string            `json:"excluded_keys"`
	Manifest     StateManifest       `json:"manifest"`
	BackupFormat uint32              `json:"backup_format"`
}

func (s *Service) allOrdered(ctx context.Context) (*orderedjson.Object, error) {
	rows, e := s.o.Store.Reader.QueryContext(ctx, "SELECT key,value_json FROM settings")
	if e != nil {
		return nil, internal("settings: " + e.Error())
	}
	defer rows.Close()
	out := orderedjson.New()
	for rows.Next() {
		var key, raw string
		if e = rows.Scan(&key, &raw); e != nil {
			return nil, internal("settings: " + e.Error())
		}
		v, err := orderedjson.Decode([]byte(raw))
		if err != nil {
			return nil, internal("bad json column: " + err.Error())
		}
		out.Set(key, v)
	}
	if e = rows.Err(); e != nil {
		return nil, internal("settings: " + e.Error())
	}
	return out, nil
}
func (s *Service) RecordAction(ctx context.Context, user, action string, target *string, detail any) {
	var raw *json.RawMessage
	if detail != nil {
		b, e := orderedjson.Marshal(detail)
		if e != nil {
			slog.WarnContext(ctx, "backup audit encoding failed", "action", action)
			return
		}
		v := json.RawMessage(b)
		raw = &v
	}
	if _, e := audit.New(s.o.Store).Insert(ctx, audit.NewAuditEntry{UserID: &user, Action: action, Target: target, Detail: raw}); e != nil {
		slog.WarnContext(ctx, "backup audit failed", "action", action, "error", e)
	}
}
func (s *Service) ExportSettings(ctx context.Context, user string) (SettingsExport, error) {
	raw, e := s.allOrdered(ctx)
	if e != nil {
		return SettingsExport{}, e
	}
	clean, excluded := ScrubSettings(raw)
	s.RecordAction(ctx, user, "settings.export", nil, map[string]any{"excluded_key_count": len(excluded)})
	return SettingsExport{clean, excluded, 1}, nil
}
func stringList(v any) []string {
	a, ok := v.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(a))
	for _, v := range a {
		x, ok := v.(string)
		if !ok {
			return []string{}
		}
		out = append(out, x)
	}
	return out
}
func (s *Service) apply(ctx context.Context, values *orderedjson.Object) (accepted, rejected []string, err error) {
	accepted = []string{}
	rejected = []string{}
	values.Range(func(key string, value any) bool {
		if IsSecretKey(key) {
			rejected = append(rejected, key)
			return true
		}
		raw, e := orderedjson.Marshal(value)
		if e != nil {
			err = internal("encode setting: " + e.Error())
			return false
		}
		if e = s.settings.Put(ctx, key, raw); e != nil {
			err = e
			return false
		}
		accepted = append(accepted, key)
		switch key {
		case "providers":
			s.o.Effects.ReloadProviders(raw)
		case "disabled_providers":
			s.o.Effects.SetDisabledProviders(stringList(value))
		case "kubeconfig_exec_plugins":
			s.o.Effects.SetExtraKubeconfigPlugins(stringList(value))
		case "agent_skip_permissions":
			skip, ok := value.(bool)
			if !ok {
				skip = true
			}
			overrides, _ := s.settings.Get(ctx, "providers")
			s.o.Effects.SetSkipPermissions(skip, overrides)
		}
		return true
	})
	sort.Strings(accepted)
	sort.Strings(rejected)
	return
}
func (s *Service) ImportSettings(ctx context.Context, user string, values *orderedjson.Object) (map[string]json.RawMessage, error) {
	if values == nil {
		return nil, invalid("settings must be an object")
	}
	accepted, rejected, e := s.apply(ctx, values)
	if e != nil {
		return nil, e
	}
	if len(rejected) > 0 {
		slog.InfoContext(ctx, "settings.import: rejected secret-keyed entries", "user", user, "keys", rejected)
	}
	s.RecordAction(ctx, user, "settings.import", nil, map[string]any{"accepted_keys": accepted, "rejected_secret_keys": rejected})
	return s.settings.All(ctx)
}
func (s *Service) StateBackup(ctx context.Context, user string) (StateBackup, error) {
	raw, e := s.allOrdered(ctx)
	if e != nil {
		return StateBackup{}, e
	}
	clean, excluded := ScrubSettings(raw)
	rows, e := s.o.Store.Reader.QueryContext(ctx, "SELECT name,archived FROM workspaces ORDER BY created_at ASC")
	if e != nil {
		return StateBackup{}, internal("list workspaces: " + e.Error())
	}
	names := []string{}
	for rows.Next() {
		var name string
		var archived int64
		if e = rows.Scan(&name, &archived); e != nil {
			rows.Close()
			return StateBackup{}, internal("list workspaces: " + e.Error())
		}
		if archived == 0 {
			names = append(names, name)
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return StateBackup{}, internal("list workspaces: " + e.Error())
	}
	level := "unknown"
	var n int64
	if e = s.o.Store.Reader.QueryRowContext(ctx, "SELECT COALESCE(MAX(version),0) FROM _sqlx_migrations WHERE success=1").Scan(&n); e == nil {
		level = strconv.FormatInt(n, 10)
	}
	at := s.o.Now().RFC3339()
	s.RecordAction(ctx, user, "state.backup", nil, map[string]any{"snapshot_at": at, "workspace_count": len(names)})
	return StateBackup{clean, excluded, StateManifest{names, uint(len(names)), level, s.o.Version, at}, 1}, nil
}
func (s *Service) RestoreSettings(ctx context.Context, user string, backup StateBackup, confirm bool) error {
	if !confirm {
		return invalid(`state restore requires { "confirm": true }`)
	}
	if backup.Settings == nil {
		return invalid("backup settings must be an object")
	}
	accepted, _, e := s.apply(ctx, backup.Settings)
	if e != nil {
		return e
	}
	s.RecordAction(ctx, user, "state.restore", nil, map[string]any{"accepted_keys": accepted, "backup_format": backup.BackupFormat, "backup_daemon_version": backup.Manifest.DaemonVersion, "backup_snapshot_at": backup.Manifest.SnapshotAt})
	return nil
}

// State exposes borrowed profile identity for composition consistency checks.
func (s *Service) State() *state.Store { return s.o.Store }
