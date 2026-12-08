// Package backuphttp exposes the source root-only backup/export operations.
// Services, authentication and profile ownership are explicit borrowed inputs.
package backuphttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/backup"
	"otto/internal/backup/archive"
	"otto/internal/backup/connectionexport"
	backupgit "otto/internal/backup/git"
	"otto/internal/connectionshttp"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"otto/internal/workspaces"
	"reflect"
	"strconv"
	"sync"
	"time"
)

type Options struct {
	Lifecycle        context.Context
	Store            *state.Store
	Service          *backup.Service
	Archive          *archive.Engine
	Git              *backupgit.Transport
	GitSync          GitSyncService
	Profiles         connectionshttp.ProfileExporter
	Resolve          func(*http.Request) (auth.Context, error)
	Policy           Policy
	InvalidateGrants func()
}
type Handler struct {
	o      Options
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	closed bool
	jobs   sync.WaitGroup
}

func nilInterface(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Ptr, reflect.Func, reflect.Map, reflect.Interface, reflect.Slice, reflect.Chan:
		return r.IsNil()
	}
	return false
}
func New(o Options) (*Handler, error) {
	if nilInterface(o.GitSync) && o.Git != nil {
		o.GitSync = o.Git
	}
	if o.Lifecycle == nil || o.Store == nil || o.Service == nil || o.Archive == nil || nilInterface(o.GitSync) || nilInterface(o.Profiles) || nilInterface(o.Policy) || o.Resolve == nil || o.Service.State() != o.Store || o.Archive.State() != o.Store || o.GitSync.Host() != o.Archive {
		return nil, errors.New("backup HTTP requires same-profile actual services, lifecycle, authentication and policy")
	}
	ctx, cancel := context.WithCancel(o.Lifecycle)
	return &Handler{o: o, ctx: ctx, cancel: cancel}, nil
}

var routes = map[string]string{"/api/v1/settings/export": "GET", "/api/v1/settings/import": "POST", "/api/v1/state/backup": "GET", "/api/v1/state/restore": "POST", "/api/v1/state/archive": "GET", "/api/v1/state/archive/preview": "POST", "/api/v1/state/archive/restore": "POST", "/api/v1/state/git/status": "POST", "/api/v1/state/git/preview": "POST", "/api/v1/state/git/export": "POST", "/api/v1/state/git/commit": "POST", "/api/v1/state/git/sync": "POST", "/api/v1/state/git/restore/preview": "POST", "/api/v1/state/git/restore": "POST", "/api/v1/state/connections/export/formats": "GET", "/api/v1/state/connections/export": "POST"}

func HandlesHTTP(path string) bool { _, ok := routes[path]; return ok }

type head struct{ http.ResponseWriter }

func (w head) Write(b []byte) (int, error) { return len(b), nil }
func respond(w http.ResponseWriter, status int, v any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(v); e != nil {
		problem(w, core.Error{Kind: core.Internal, Detail: "response serialization failed"})
		return
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
func problem(w http.ResponseWriter, e error) { status, p := core.AsProblem(e); respond(w, status, p) }
func requireRoot(r *http.Request, a auth.Context) error {
	if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
		return auth.RootRefusal(r.Context())
	}
	return nil
}
func requireHuman(a auth.Context) error {
	if !human(a) {
		return forbidden("a person signed in to Otto must do this — an agent session's, MCP or share credential cannot")
	}
	return nil
}
func (h *Handler) freshRoot(r *http.Request, id string) error {
	u, e := identity.New(h.o.Store).Get(r.Context(), id)
	if e != nil {
		return e
	}
	if u.Disabled {
		return forbidden("connection export requires an active root user")
	}
	if !auth.RootAuthority(r.Context(), u) {
		return auth.RootRefusal(r.Context())
	}
	return nil
}
func (h *Handler) Close() { h.mu.Lock(); h.closed = true; h.cancel(); h.mu.Unlock(); h.jobs.Wait() }
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = head{w}
	}
	path := r.URL.EscapedPath()
	method, ok := routes[path]
	if !ok {
		w.WriteHeader(404)
		return
	}
	// This is a positive lookup in the finite static route table.
	telemetryrequest.SelectedRoute(r, path)
	if r.Method != method && !(r.Method == "HEAD" && method == "GET") {
		allow := method
		if method == "GET" {
			allow = "GET,HEAD"
		}
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	h.mu.Lock()
	if h.closed || h.ctx.Err() != nil {
		h.mu.Unlock()
		respond(w, http.StatusServiceUnavailable, core.Problem{Code: "upstream", Message: "upstream: backup service shutting down"})
		return
	}
	h.jobs.Add(1)
	h.mu.Unlock()
	defer h.jobs.Done()
	ctx, cancel := context.WithCancel(r.Context())
	lifeDone := make(chan struct{})
	stopLife := context.AfterFunc(h.ctx, func() { defer close(lifeDone); cancel() })
	defer func() {
		if !stopLife() {
			<-lifeDone
		}
		cancel()
	}()
	r = r.WithContext(ctx)
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		problem(w, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.o.Policy.Authorize(r, a, path); e != nil {
		problem(w, e)
		return
	}
	body, writer := r.Body, w
	bodyDone := make(chan struct{})
	stopBody := context.AfterFunc(r.Context(), func() {
		defer close(bodyDone)
		_ = http.NewResponseController(writer).SetReadDeadline(time.Now())
		if body != nil {
			_ = body.Close()
		}
	})
	defer func() {
		if !stopBody() {
			<-bodyDone
		}
	}()
	var fields map[string]json.RawMessage
	if method == "POST" {
		fields, ok = decode(w, r, path)
		if !ok {
			return
		}
	}
	if path == "/api/v1/state/connections/export/formats" || path == "/api/v1/state/connections/export" {
		if e = h.freshRoot(r, a.EffectiveUser.ID); e != nil {
			problem(w, e)
			return
		}
	} else if e = requireRoot(r, a); e != nil {
		problem(w, e)
		return
	}
	mutation := path == "/api/v1/settings/import" || path == "/api/v1/state/restore" || path == "/api/v1/state/archive/restore" || path == "/api/v1/state/connections/export" || path == "/api/v1/state/git/export" || path == "/api/v1/state/git/commit" || path == "/api/v1/state/git/sync" || path == "/api/v1/state/git/restore"
	if mutation {
		if e = requireHuman(a); e != nil {
			problem(w, e)
			return
		}
	}
	var result any
	status := 200
	switch path {
	case "/api/v1/settings/export":
		result, e = h.o.Service.ExportSettings(r.Context(), a.EffectiveUser.ID)
	case "/api/v1/settings/import":
		var values *orderedjson.Object
		values, e = settingsObject(fields["settings"])
		if e == nil {
			result, e = h.o.Service.ImportSettings(r.Context(), a.EffectiveUser.ID, values)
		}
	case "/api/v1/state/backup":
		result, e = h.o.Service.StateBackup(r.Context(), a.EffectiveUser.ID)
	case "/api/v1/state/restore":
		var b backup.StateBackup
		b, e = decodeBackup(fields["backup"])
		if e == nil {
			e = h.o.Service.RestoreSettings(r.Context(), a.EffectiveUser.ID, b, flag(fields, "confirm"))
			status = 204
		}
	case "/api/v1/state/archive":
		result, e = h.o.Archive.BuildSnapshot(r.Context(), archive.DefaultSnapshotOptions())
		if e == nil {
			h.o.Service.RecordAction(r.Context(), a.EffectiveUser.ID, "state.archive.export", nil, nil)
		}
	case "/api/v1/state/archive/preview":
		var value archive.StateArchive
		value, e = archive.ParseArchiveJSON(fields["archive"])
		if e == nil {
			result, e = h.o.Archive.PreviewRestore(r.Context(), value, policyOf(fields))
		}
		if e == nil {
			h.o.Service.RecordAction(r.Context(), a.EffectiveUser.ID, "state.archive.preview", nil, nil)
		}
	case "/api/v1/state/archive/restore":
		var value archive.StateArchive
		value, e = archive.ParseArchiveJSON(fields["archive"])
		if e == nil {
			owned := r.WithContext(context.WithoutCancel(r.Context()))
			fresh, err := identity.New(h.o.Store).Get(owned.Context(), a.EffectiveUser.ID)
			e = err
			if e == nil && fresh.Disabled {
				e = forbidden("User is disabled")
			}
			if e == nil {
				e = requireRoot(owned, auth.Context{EffectiveUser: fresh})
			}
			if e == nil {
				result, e = h.o.Archive.RestoreSnapshot(owned.Context(), value, archive.RestoreOptions{Conflicts: policyOf(fields), PreviewToken: str(fields, "preview_token"), Confirm: flag(fields, "confirm")})
			}
			if e == nil {
				if h.o.InvalidateGrants != nil {
					h.o.InvalidateGrants()
				}
				h.o.Service.RecordAction(owned.Context(), fresh.ID, "state.archive.restore", nil, nil)
			}
		}
	case "/api/v1/state/connections/export/formats":
		result = map[string]any{"formats": connectionexport.Formats()}
	case "/api/v1/state/connections/export":
		result, e = h.exportConnections(r, a, fields)
		if e == nil {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Pragma", "no-cache")
		}
	default:
		result, e = h.gitOperation(r, a, path, fields)
	}
	if e != nil {
		problem(w, e)
		return
	}
	if status == 204 {
		w.WriteHeader(status)
		return
	}
	respond(w, status, result)
}
func decodeBackup(raw []byte) (backup.StateBackup, error) {
	bs := schema("/api/v1/state/restore").Fields[0].Schema
	fields, failure := serdejson.Parse(raw, *bs)
	if failure != nil {
		return backup.StateBackup{}, failure
	}
	values, e := settingsObject(fields["settings"])
	if e != nil {
		return backup.StateBackup{}, e
	}
	mf, e := serdejson.Parse(fields["manifest"], *bs.Fields[2].Schema)
	if e != nil {
		return backup.StateBackup{}, e
	}
	var excluded, names []string
	var count uint
	var format uint32
	_ = json.Unmarshal(fields["excluded_keys"], &excluded)
	_ = json.Unmarshal(fields["backup_format"], &format)
	_ = json.Unmarshal(mf["workspace_names"], &names)
	_ = json.Unmarshal(mf["workspace_count"], &count)
	return backup.StateBackup{Settings: values, ExcludedKeys: excluded, BackupFormat: format, Manifest: backup.StateManifest{WorkspaceNames: names, WorkspaceCount: count, MigrationLevel: str(mf, "migration_level"), DaemonVersion: str(mf, "daemon_version"), SnapshotAt: str(mf, "snapshot_at")}}, nil
}

func inScope(scope string, ids []string, workspace *string) bool {
	if scope == "all" || workspace == nil {
		return true
	}
	for _, id := range ids {
		if *workspace == id {
			return true
		}
	}
	return false
}
func (h *Handler) exportConnections(r *http.Request, a auth.Context, m map[string]json.RawMessage) (connectionexport.Result, error) {
	scope, format := str(m, "scope"), str(m, "format")
	var ids []string
	if b := m["workspace_ids"]; b != nil {
		_ = json.Unmarshal(b, &ids)
	}
	include := flag(m, "include_passwords")
	if !(scope == "all" && len(ids) == 0 || scope == "workspaces" && len(ids) > 0 && len(ids) <= 1000) {
		return connectionexport.Result{}, core.Error{Kind: core.Invalid, Detail: "Choose scope all without workspace_ids, or workspaces with 1–1000 workspace_ids"}
	}
	var definition *connectionexport.Format
	for _, f := range connectionexport.Formats() {
		if f.ID == format {
			copy := f
			definition = &copy
			break
		}
	}
	if definition == nil {
		return connectionexport.Result{}, core.Error{Kind: core.Invalid, Detail: "Unknown connection export format"}
	}
	for _, id := range ids {
		if _, e := workspaces.New(h.o.Store).Get(r.Context(), id); e != nil {
			return connectionexport.Result{}, e
		}
	}
	rows, e := h.o.Store.Reader.QueryContext(r.Context(), "SELECT id,workspace_id FROM connections ORDER BY name,id LIMIT 10001")
	if e != nil {
		return connectionexport.Result{}, core.Error{Kind: core.Internal, Detail: "Could not enumerate connection profiles"}
	}
	type row struct {
		id        string
		workspace *string
	}
	all := []row{}
	for rows.Next() {
		var v row
		if e = rows.Scan(&v.id, &v.workspace); e != nil {
			rows.Close()
			return connectionexport.Result{}, core.Error{Kind: core.Internal, Detail: "Could not enumerate connection profiles"}
		}
		all = append(all, v)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return connectionexport.Result{}, core.Error{Kind: core.Internal, Detail: "Could not enumerate connection profiles"}
	}
	if len(all) > 10000 {
		return connectionexport.Result{}, core.Error{Kind: core.Invalid, Detail: "Connection export exceeds 10,000 profiles"}
	}
	profiles := []connectionexport.Profile{}
	size := 0
	for _, v := range all {
		if !inScope(scope, ids, v.workspace) {
			continue
		}
		profile, e := h.o.Profiles.ExportProfile(r.Context(), v.id, a.EffectiveUser.ID, false)
		if e != nil {
			return connectionexport.Result{}, e
		}
		value, e := orderedjson.Decode(profile.Record)
		if e != nil {
			return connectionexport.Result{}, core.Error{Kind: core.Internal, Detail: "Could not serialize connection profile"}
		}
		record := value.(*orderedjson.Object)
		kind, _ := record.Get("kind")
		supported := false
		for _, k := range definition.Kinds {
			supported = supported || k == "*" || k == kind
		}
		if include && supported {
			profile, e = h.o.Profiles.ExportProfile(r.Context(), v.id, a.EffectiveUser.ID, true)
			if e != nil {
				return connectionexport.Result{}, e
			}
			value, e = orderedjson.Decode(profile.Record)
			if e != nil {
				return connectionexport.Result{}, e
			}
			record = value.(*orderedjson.Object)
		}
		var workspace *string
		if x, ok := record.Get("workspace_id"); ok {
			if id, ok := x.(string); ok {
				workspace = &id
			}
		}
		if !inScope(scope, ids, workspace) {
			continue
		}
		raw, e := orderedjson.Marshal(record)
		if e != nil {
			return connectionexport.Result{}, e
		}
		size += len(raw)
		if profile.Password != nil {
			size += len(*profile.Password)
		}
		if size > 32*1024*1024 {
			return connectionexport.Result{}, core.Error{Kind: core.Invalid, Detail: "Connection export exceeds 32 MiB; select fewer workspaces"}
		}
		profiles = append(profiles, connectionexport.Profile{Record: record, Password: profile.Password})
	}
	result, e := connectionexport.Render(format, profiles, include)
	if e != nil {
		return result, e
	}
	if e = h.freshRoot(r, a.EffectiveUser.ID); e != nil {
		return connectionexport.Result{}, e
	}
	h.o.Service.RecordAction(r.Context(), a.EffectiveUser.ID, "connections.export", nil, map[string]any{"format": format, "scope": scope, "include_passwords": include, "exported_connections": result.ExportedConnections, "skipped_connections": len(result.Skipped)})
	if e = h.freshRoot(r, a.EffectiveUser.ID); e != nil {
		return connectionexport.Result{}, e
	}
	return result, nil
}
func (h *Handler) gitOperation(r *http.Request, a auth.Context, path string, m map[string]json.RawMessage) (any, error) {
	repo := str(m, "repo_path")
	actor := a.EffectiveUser.ID
	r = r.WithContext(backupgit.WithMutationAudit(r.Context(), func(ctx context.Context, action, canonical string, detail any) {
		h.o.Service.RecordAction(context.WithoutCancel(ctx), actor, action, &canonical, detail)
	}))
	var result any
	var e error
	switch path {
	case "/api/v1/state/git/status":
		result, e = h.o.GitSync.RepoStatus(r.Context(), backupgit.RepoRequest{RepoPath: repo})
	case "/api/v1/state/git/preview":
		result, e = h.o.GitSync.Preview(r.Context(), backupgit.RepoRequest{RepoPath: repo})
	case "/api/v1/state/git/export":
		result, e = h.o.GitSync.Export(r.Context(), backupgit.ExportRequest{RepoPath: repo, PreviewToken: str(m, "preview_token")})
	case "/api/v1/state/git/commit":
		result, e = h.o.GitSync.Commit(r.Context(), backupgit.CommitRequest{RepoPath: repo, ExpectedHead: httpString(m, "expected_head"), SnapshotDigest: str(m, "snapshot_digest"), Message: str(m, "message")})
	case "/api/v1/state/git/sync":
		result, e = h.o.GitSync.Sync(r.Context(), backupgit.SyncRequest{RepoPath: repo, ExpectedHead: httpString(m, "expected_head"), Action: str(m, "action"), Remote: str(m, "remote")})
	case "/api/v1/state/git/restore/preview":
		result, e = h.o.GitSync.RestorePreview(r.Context(), backupgit.RestoreRequest{RepoPath: repo, Conflicts: policyOf(m), PreviewToken: str(m, "preview_token"), Confirm: flag(m, "confirm")})
	case "/api/v1/state/git/restore":
		result, e = h.o.GitSync.Restore(r.Context(), backupgit.RestoreRequest{RepoPath: repo, Conflicts: policyOf(m), PreviewToken: str(m, "preview_token"), Confirm: flag(m, "confirm")})
	}
	return result, e
}
func httpString(m map[string]json.RawMessage, k string) *string {
	raw, ok := m[k]
	if !ok || string(raw) == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil
	}
	return &s
}
