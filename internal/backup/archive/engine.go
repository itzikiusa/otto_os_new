package archive

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"

	"otto/internal/backup/archivefs"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/state"
)

type VaultScanner interface {
	Scan(context.Context, int64) error
}
type Options struct {
	Lifecycle        context.Context
	Store            *state.Store
	DataDir, Version string
	Vault            VaultScanner
	Now              func() chronotime.Time
}
type Engine struct {
	o      Options
	mu     sync.Mutex
	closed bool
	jobs   sync.WaitGroup
}

func New(o Options) (*Engine, error) {
	if o.Lifecycle == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.DataDir == "" || o.Vault == nil || reflect.ValueOf(o.Vault).Kind() == reflect.Ptr && reflect.ValueOf(o.Vault).IsNil() {
		return nil, errors.New("archive requires actual lifetime, owned state, explicit data directory and borrowed Vault scanner")
	}
	if o.Now == nil {
		o.Now = chronotime.Now
	}
	return &Engine{o: o}, nil
}
func (e *Engine) admit() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.o.Lifecycle.Err() != nil {
		return core.Error{Kind: core.Upstream, Detail: "archive service shutting down"}
	}
	e.jobs.Add(1)
	return nil
}
func (e *Engine) Close()     { e.mu.Lock(); e.closed = true; e.mu.Unlock(); e.jobs.Wait() }
func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func sortedKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func version(ctx context.Context, c SQL) (int64, error) {
	var v int64
	err := c.QueryRowContext(ctx, "SELECT COALESCE(MAX(version),0) FROM _sqlx_migrations WHERE success=1").Scan(&v)
	return v, dbError(err)
}
func archiveBytes(a StateArchive) ([]byte, error) {
	b, err := a.MarshalJSON()
	if err != nil {
		return nil, invalid(err.Error())
	}
	if len(b) > MaxArchiveBytes {
		return nil, invalid("Archive exceeds 256 MiB; use a smaller portable selection")
	}
	return b, nil
}
func restoreID(a StateArchive) (string, error) {
	b, e := archiveBytes(a)
	if e != nil {
		return "", e
	}
	return digest(b)[:24], nil
}
func (e *Engine) BuildSnapshot(ctx context.Context, opts SnapshotOptions) (StateArchive, error) {
	if err := e.admit(); err != nil {
		return StateArchive{}, err
	}
	defer e.jobs.Done()
	tx, err := e.o.Store.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return StateArchive{}, dbError(err)
	}
	defer tx.Rollback()
	tables, err := InspectSchema(ctx, tx)
	if err != nil {
		return StateArchive{}, err
	}
	excluded := []string{".otto-sync Git snapshot output directories", "Authentication sessions, password hashes, Keychain contents, secret references and active permission bindings/allowlists", "Live processes, sockets, PTY state, external repository working trees and database-engine data", "Derived FTS/Vault indexes, provider catalogs and disposable caches", "External provider transcript directories and workflow/agent worktrees (references retained)"}
	if opts.Portable {
		excluded = append(excluded, "Canvas session attachments (session histories are not portable)")
	}
	reconnect := map[string]bool{}
	records := map[string][]Row{}
	total := 0
	for _, name := range sortedKeys(tables) {
		spec := tables[name]
		if ExcludedTable(name, opts.Portable) {
			excluded = append(excluded, "table "+name)
			continue
		}
		rows, err := ReadRows(ctx, tx, name)
		if err != nil {
			return StateArchive{}, err
		}
		if name == "settings" {
			kept := []Row{}
			for _, r := range rows {
				if key, ok := r["key"].(string); !ok || !SecretKey(key) {
					kept = append(kept, r)
				}
			}
			rows = kept
		}
		for _, r := range rows {
			Sanitize(name, spec, r, reconnect)
		}
		values := []any{}
		for _, r := range rows {
			values = append(values, r)
		}
		b, err := orderedjson.Marshal(values)
		if err != nil {
			return StateArchive{}, invalid(err.Error())
		}
		total += len(b)
		if total > MaxArchiveBytes {
			return StateArchive{}, invalid("Saved records exceed 256 MiB; no partial archive was exported")
		}
		records[name] = rows
	}
	level, err := version(ctx, tx)
	if err != nil {
		return StateArchive{}, err
	}
	if err = tx.Commit(); err != nil {
		return StateArchive{}, dbError(err)
	}
	a := StateArchive{2, level, e.o.Version, e.o.Now().RFC3339(), records, []Root{}, []File{}, excluded, sortedKeys(reconnect)}
	if opts.IncludeFiles {
		type source struct {
			root Root
			path string
		}
		sources := []source{}
		for _, dir := range archivefs.DataRoots() {
			if opts.Portable && dir != "library" && dir != "canvas" && dir != "product" {
				continue
			}
			path := filepath.Join(e.o.DataDir, dir)
			if _, err := os.Stat(path); err == nil {
				owner := dir
				sources = append(sources, source{Root{ID: "data-" + dir, Kind: "data", OwnerID: &owner}, path})
			}
		}
		for _, r := range a.Records["vaults"] {
			id, ok := integer(r["id"])
			if !ok {
				return StateArchive{}, invalid("Invalid saved vault id")
			}
			path, ok := r["root_path"].(string)
			if !ok {
				return StateArchive{}, invalid("Invalid saved vault path")
			}
			owner := strconv.FormatInt(id, 10)
			sources = append(sources, source{Root{ID: "vault-" + owner, Kind: "vault", OwnerID: &owner}, path})
		}
		for _, src := range sources {
			if err := archivefs.SourceFiles(src.root, src.path, &a.Files, &a.Excluded, &total); err != nil {
				return StateArchive{}, err
			}
			a.Roots = append(a.Roots, src.root)
		}
		refs := DesignBlobRefs(a.Records)
		n, err := archivefs.DesignBlobFiles(e.o.DataDir, refs, &a.Files, &a.Excluded, &total)
		if err != nil {
			return StateArchive{}, err
		}
		if n > 0 {
			a.Roots = append(a.Roots, archivefs.DesignBlobsRoot())
		}
	} else {
		a.Excluded = append(a.Excluded, "File assets excluded by export selection")
	}
	if opts.Portable {
		a.Excluded = append(a.Excluded, "Portable selection excludes runtime history asset directories")
	}
	a.Excluded = uniqueSorted(a.Excluded)
	if _, err := archiveBytes(a); err != nil {
		return StateArchive{}, err
	}
	return a, nil
}
func integer(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	case interface{ Int64() (int64, error) }:
		n, e := x.Int64()
		return n, e == nil
	}
	return 0, false
}
func uniqueSorted(v []string) []string {
	sort.Strings(v)
	out := []string{}
	for _, s := range v {
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}
func DesignBlobRefs(records map[string][]Row) map[string]bool {
	out := map[string]bool{}
	for _, p := range [][2]string{{"design_versions", "blob_sha256"}, {"design_artifacts", "thumb_blob"}} {
		for _, r := range records[p[0]] {
			if sha, ok := r[p[1]].(string); ok && archivefs.IsBlobName(sha) {
				out[sha] = true
			}
		}
	}
	return out
}
func validateArchive(ctx context.Context, c SQL, a StateArchive) (map[string]TableSpec, error) {
	if _, err := archiveBytes(a); err != nil {
		return nil, err
	}
	if a.ArchiveFormat != 2 {
		return nil, invalid("Expected archive_format 2")
	}
	v, err := version(ctx, c)
	if err != nil {
		return nil, err
	}
	if a.SchemaVersion != v {
		return nil, invalid("Archive schema version differs from this daemon; restore using the matching Otto version")
	}
	tables, err := InspectSchema(ctx, c)
	if err != nil {
		return nil, err
	}
	for _, name := range sortedKeys(a.Records) {
		rows := a.Records[name]
		spec, ok := tables[name]
		if !ok {
			return nil, invalid("Unknown archive table " + name)
		}
		if ExcludedTable(name, false) {
			return nil, invalid("Excluded runtime/credential table " + name + " cannot be imported")
		}
		for _, r := range rows {
			bad := len(r) == 0
			for _, c := range spec.Columns {
				if c.PK > 0 && r[c.Name] == nil {
					bad = true
				}
			}
			for k := range r {
				found := false
				for _, c := range spec.Columns {
					found = found || c.Name == k
				}
				bad = bad || !found
			}
			if bad {
				return nil, invalid("Invalid columns for table " + name)
			}
		}
	}
	if err = archivefs.ValidateFiles(a.Roots, a.Files); err != nil {
		return nil, err
	}
	for _, root := range a.Roots {
		if root.Kind == "vault" {
			owner := false
			for _, r := range a.Records["vaults"] {
				if n, ok := integer(r["id"]); ok && root.OwnerID != nil && strconv.FormatInt(n, 10) == *root.OwnerID {
					owner = true
				}
			}
			if !owner {
				return nil, invalid("Vault asset root has no owning saved vault record")
			}
		}
	}
	return tables, nil
}
func rowKey(r Row, spec TableSpec) string {
	keys := []ColumnSpec{}
	for _, c := range spec.Columns {
		if c.PK > 0 {
			keys = append(keys, c)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].PK < keys[j].PK })
	if len(keys) == 0 {
		return digest([]byte(compact(r)))
	}
	parts := []string{}
	for _, c := range keys {
		parts = append(parts, c.Name+"="+compact(r[c.Name]))
	}
	return strings.Join(parts, ",")
}
func remap(v any, users map[string]string) any {
	switch x := v.(type) {
	case string:
		if id, ok := users[x]; ok {
			return id
		}
	case []any:
		for i, v := range x {
			x[i] = remap(v, users)
		}
	case *orderedjson.Object:
		x.Range(func(k string, v any) bool { x.Set(k, remap(v, users)); return true })
	case map[string]any:
		for k, v := range x {
			x[k] = remap(v, users)
		}
	}
	return v
}

type applied struct {
	inserted, skipped uint
	conflicts         []RestoreConflict
	skippedVaults     map[string]bool
	skippedOwners     map[[2]string]bool
	signature         string
	warnings          []string
}

func applyRows(ctx context.Context, tx *sql.Tx, dataDir string, a StateArchive, tables map[string]TableSpec, id string) (applied, error) {
	result := applied{conflicts: []RestoreConflict{}, skippedVaults: map[string]bool{}, skippedOwners: map[[2]string]bool{}, warnings: []string{}}
	signature := sha256.New()
	mapped := map[string]string{}
	users, err := ReadRows(ctx, tx, "users")
	if err != nil {
		return result, err
	}
	for _, r := range a.Records["users"] {
		for _, existing := range users {
			if reflect.DeepEqual(existing["username"], r["username"]) {
				from, fromOK := r["id"].(string)
				to, toOK := existing["id"].(string)
				if fromOK && toOK && from != to {
					mapped[from] = to
					result.warnings = append(result.warnings, fmt.Sprintf("User %s maps to the existing local identity; existing credentials and permissions remain unchanged", compact(r["username"])))
				}
				break
			}
		}
	}
	mappedValue := map[string]any{}
	for k, v := range mapped {
		mappedValue[k] = v
	}
	b, _ := orderedjson.Marshal(mappedValue)
	signature.Write(b)
	if _, err = tx.ExecContext(ctx, "PRAGMA defer_foreign_keys=ON"); err != nil {
		return result, dbError(err)
	}
	var defaultProfile *string
	for _, table := range sortedKeys(a.Records) {
		spec := tables[table]
		for _, original := range a.Records[table] {
			r := orderedjson.Clone(original).(map[string]any)
			if table == "users" {
				if id, ok := r["id"].(string); ok {
					if _, mappedIdentity := mapped[id]; mappedIdentity {
						result.skipped++
						continue
					}
				}
			}
			if table == "settings" {
				if k, ok := r["key"].(string); ok && SecretKey(k) {
					result.skipped++
					continue
				}
			}
			if table == "mcp_profiles" {
				if truthy(original, "is_default") {
					if id, ok := original["id"].(string); ok {
						defaultProfile = &id
					} else {
						defaultProfile = nil
					}
				}
				merged, err := RestoreMCPProfile(ctx, tx, r)
				if err != nil {
					return result, err
				}
				if merged {
					signature.Write([]byte(table))
					signature.Write([]byte(rowKey(r, spec)))
					continue
				}
			}
			Sanitize(table, spec, r, map[string]bool{})
			for _, column := range sortedKeys(r) {
				v := r[column]
				userColumn := false
				for _, c := range spec.UserColumns {
					userColumn = userColumn || c == column
				}
				if userColumn || set("user_id", "created_by", "author_id", "actor_id", "actor_user_id", "effective_user_id", "real_author_id", "owner_id", "approved_by", "decided_by", "requested_by", "executor_id", "human_rater", "promoted_by", "waived_by", "started_by_id", "caller_user_id", "real_actor_id", "imported_by")[column] {
					v = remap(v, mapped)
				}
				if s, ok := v.(string); ok && strings.HasPrefix(s, "/") {
					for _, root := range a.Roots {
						if root.Kind != "data" || root.OwnerID == nil {
							continue
						}
						marker := "/" + *root.OwnerID + "/"
						if n := strings.LastIndex(s, marker); n >= 0 {
							path := s[n+len(marker):]
							found := false
							for _, f := range a.Files {
								found = found || f.Root == root.ID && f.Path == path
							}
							if found {
								v = filepath.Join(dataDir, *root.OwnerID, path)
								break
							}
						}
					}
				}
				if column == "root_path" && table == "vaults" {
					n, ok := integer(original["id"])
					if !ok {
						return result, invalid("Invalid vault id")
					}
					for _, root := range a.Roots {
						if root.ID == "vault-"+strconv.FormatInt(n, 10) {
							relative, err := archivefs.RootRelative(root, id)
							if err != nil {
								return result, err
							}
							v = filepath.Join(dataDir, relative)
							break
						}
					}
				}
				r[column] = v
			}
			inserted, err := InsertRow(ctx, tx, table, spec, r)
			if err != nil {
				return result, err
			}
			signature.Write([]byte(table))
			signature.Write([]byte(rowKey(r, spec)))
			if inserted {
				signature.Write([]byte{1})
				result.inserted++
			} else {
				signature.Write([]byte{0})
				if id, ok := original["id"].(string); ok {
					result.skippedOwners[[2]string{table, id}] = true
				}
				result.skipped++
				result.conflicts = append(result.conflicts, RestoreConflict{"record", table + "/" + rowKey(r, spec), "Existing primary or unique key; existing record will be kept"})
				if table == "vaults" {
					if id, ok := integer(original["id"]); ok {
						result.skippedVaults[strconv.FormatInt(id, 10)] = true
					}
				}
			}
		}
	}
	if defaultProfile != nil {
		if err = RestoreDefaultProfile(ctx, tx, *defaultProfile); err != nil {
			return result, err
		}
	}
	broken, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return result, dbError(err)
	}
	names := map[string]bool{}
	for broken.Next() {
		var table, parent string
		var rowid any
		var fkid int
		if err = broken.Scan(&table, &rowid, &parent, &fkid); err != nil {
			broken.Close()
			return result, dbError(err)
		}
		names[table] = true
	}
	err = broken.Err()
	broken.Close()
	if err != nil {
		return result, dbError(err)
	}
	if len(names) > 0 {
		return result, invalid("Restore would leave missing references in: " + strings.Join(sortedKeys(names), ", ") + ". Include the related saved records or restore into a compatible profile.")
	}
	result.signature = hex.EncodeToString(signature.Sum(nil))
	return result, nil
}

type pendingFile struct {
	relative string
	index    int
}

func (e *Engine) planFiles(a StateArchive, id string, rows applied) ([]pendingFile, []RestoreConflict, string, error) {
	pending := []pendingFile{}
	conflicts := []RestoreConflict{}
	sig := sha256.New()
	for i, f := range a.Files {
		var root *Root
		for j := range a.Roots {
			if a.Roots[j].ID == f.Root {
				root = &a.Roots[j]
				break
			}
		}
		if root == nil {
			return nil, nil, "", invalid("Unknown file root")
		}
		base, err := archivefs.RootRelative(*root, id)
		if err != nil {
			return nil, nil, "", err
		}
		relative := base + "/" + f.Path
		skipped := root.Kind == "vault" && root.OwnerID != nil && rows.skippedVaults[*root.OwnerID]
		parts := strings.Split(f.Path, "/")
		owner := [2]string{}
		switch root.ID {
		case "data-canvas":
			owner = [2]string{"canvas_scenes", parts[0]}
		case "data-transcripts":
			owner = [2]string{"sessions", parts[0]}
		case "data-product":
			if len(parts) > 1 {
				switch parts[0] {
				case "attachments":
					owner = [2]string{"product_stories", parts[1]}
				case "mockup_assist":
					owner = [2]string{"product_attachments", parts[1]}
				}
			}
		}
		skipped = skipped || rows.skippedOwners[owner]
		exists, err := archivefs.Exists(e.o.DataDir, relative)
		if err != nil {
			return nil, nil, "", err
		}
		sig.Write([]byte(relative))
		var flags [2]byte
		if exists {
			flags[0] = 1
		}
		if skipped {
			flags[1] = 1
		}
		sig.Write(flags[:])
		if exists && root.ID == archivefs.DesignBlobsRootID {
			continue
		}
		if exists || skipped {
			reason := "Destination already exists; existing file will be kept"
			if skipped {
				reason = "Owning saved record already exists; its assets will be kept"
			}
			conflicts = append(conflicts, RestoreConflict{"file", f.Root + "/" + f.Path, reason})
		} else {
			pending = append(pending, pendingFile{relative, i})
		}
	}
	return pending, conflicts, hex.EncodeToString(sig.Sum(nil)), nil
}
func previewToken(a StateArchive, policy ConflictPolicy, rows, files string) (string, error) {
	b, err := archiveBytes(a)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write(b)
	debug := "Abort"
	if policy == SkipExisting {
		debug = "SkipExisting"
	}
	h.Write([]byte(debug + ":" + rows + ":" + files))
	return hex.EncodeToString(h.Sum(nil)), nil
}

var dryRun = errors.New("archive preview rollback")

func (e *Engine) PreviewRestore(ctx context.Context, a StateArchive, policy ConflictPolicy) (RestorePreview, error) {
	if err := e.admit(); err != nil {
		return RestorePreview{}, err
	}
	defer e.jobs.Done()
	if policy != Abort && policy != SkipExisting {
		return RestorePreview{}, invalid("Invalid conflict policy")
	}
	p := RestorePreview{TableCounts: map[string]uint{}, Conflicts: []RestoreConflict{}, Excluded: append([]string{}, a.Excluded...), Reconnect: append([]string{}, a.Reconnect...), Warnings: []string{"Existing rows and files are never overwritten. Imported schedules/services stay disabled; process histories are not resumed.", "External repository, connection and provider paths remain references; reconnect or remap them on this machine.", "Archives contain private free-form documents and history. Structured credentials are excluded; review user-written content before sharing.", "Database rows share one snapshot; files are read individually with change detection. Save edits before exporting for cross-file consistency."}}
	for table, rows := range a.Records {
		p.TableCounts[table] = uint(len(rows))
		p.RecordCount += uint(len(rows))
	}
	p.FileCount = uint(len(a.Files))
	err := e.o.Store.WithWrite(ctx, func(tx *sql.Tx) error {
		tables, err := validateArchive(ctx, tx, a)
		if err != nil {
			return err
		}
		id, err := restoreID(a)
		if err != nil {
			return err
		}
		rows, err := applyRows(ctx, tx, e.o.DataDir, a, tables, id)
		if err != nil {
			p.Warnings = append(p.Warnings, err.Error())
			return dryRun
		}
		_, conflicts, signature, err := e.planFiles(a, id, rows)
		if err != nil {
			return err
		}
		p.PreviewToken, err = previewToken(a, policy, rows.signature, signature)
		if err != nil {
			return err
		}
		p.Conflicts = append(rows.conflicts, conflicts...)
		p.CanRestore = policy == SkipExisting || len(p.Conflicts) == 0
		p.Warnings = append(p.Warnings, rows.warnings...)
		return dryRun
	})
	if errors.Is(err, dryRun) {
		err = nil
	}
	return p, err
}
func cloneArchive(a StateArchive) StateArchive {
	out := a
	out.Records = map[string][]Row{}
	for k, rows := range a.Records {
		copy := []Row{}
		for _, r := range rows {
			copy = append(copy, orderedjson.Clone(r).(map[string]any))
		}
		out.Records[k] = copy
	}
	out.Roots = append([]Root{}, a.Roots...)
	for i, r := range out.Roots {
		if r.OwnerID != nil {
			s := *r.OwnerID
			out.Roots[i].OwnerID = &s
		}
	}
	out.Files = append([]File{}, a.Files...)
	out.Excluded = append([]string{}, a.Excluded...)
	out.Reconnect = append([]string{}, a.Reconnect...)
	return out
}
func (e *Engine) RestoreSnapshot(ctx context.Context, a StateArchive, opts RestoreOptions) (RestoreResult, error) {
	if err := e.admit(); err != nil {
		return RestoreResult{}, err
	}
	defer e.jobs.Done()
	if !opts.Confirm || opts.PreviewToken == "" {
		return RestoreResult{}, invalid("Review a preview and confirm before restoring")
	}
	if opts.Conflicts != Abort && opts.Conflicts != SkipExisting {
		return RestoreResult{}, invalid("Invalid conflict policy")
	} // Accepted mutation is owned even after its initiating client disconnects.
	ctx = context.WithoutCancel(ctx)
	a = cloneArchive(a)
	stage, err := os.MkdirTemp(e.o.DataDir, "otto-restore-")
	if err != nil {
		return RestoreResult{}, invalid(err.Error())
	}
	defer os.RemoveAll(stage)
	for i, file := range a.Files {
		b, err := archivefs.DecodeBase64(file.ContentBase64)
		if err != nil {
			return RestoreResult{}, invalid("Invalid asset encoding")
		}
		f, err := os.OpenFile(filepath.Join(stage, strconv.Itoa(i)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return RestoreResult{}, invalid(err.Error())
		}
		_, err = f.Write(b)
		if err == nil {
			err = f.Sync()
		}
		f.Close()
		if err != nil {
			return RestoreResult{}, invalid(err.Error())
		}
	}
	published := [][2]string{}
	rollback := func() {
		for i := len(published) - 1; i >= 0; i-- {
			_ = archivefs.RemoveMatching(e.o.DataDir, published[i][0], published[i][1])
		}
	}
	var result RestoreResult
	var appliedRows applied
	var id string
	err = e.o.Store.WithWrite(ctx, func(tx *sql.Tx) error {
		tables, err := validateArchive(ctx, tx, a)
		if err != nil {
			return err
		}
		id, err = restoreID(a)
		if err != nil {
			return err
		}
		rows, err := applyRows(ctx, tx, e.o.DataDir, a, tables, id)
		if err != nil {
			return err
		}
		appliedRows = rows
		pending, conflicts, signature, err := e.planFiles(a, id, rows)
		if err != nil {
			return err
		}
		token, err := previewToken(a, opts.Conflicts, rows.signature, signature)
		if err != nil {
			return err
		}
		if token != opts.PreviewToken {
			return core.Error{Kind: core.Conflict, Detail: "Restore target changed after preview; preview again"}
		}
		if opts.Conflicts == Abort && (len(rows.conflicts) > 0 || len(conflicts) > 0) {
			return core.Error{Kind: core.Conflict, Detail: "Restore has conflicts; choose skip existing or use another profile"}
		}
		skipped := uint(len(conflicts))
		for _, p := range pending {
			supported, wrote, err := archivefs.PublishRenamed(e.o.DataDir, stage, strconv.Itoa(p.index), p.relative)
			if err != nil {
				return err
			}
			if !supported {
				b, err := os.ReadFile(filepath.Join(stage, strconv.Itoa(p.index)))
				if err != nil {
					return invalid(err.Error())
				}
				wrote, err = archivefs.Publish(e.o.DataDir, p.relative, b)
				if err != nil {
					return err
				}
			}
			if wrote {
				published = append(published, [2]string{p.relative, a.Files[p.index].SHA256})
			} else if opts.Conflicts == SkipExisting {
				skipped++
			} else {
				return core.Error{Kind: core.Conflict, Detail: "A destination appeared during restore; preview again"}
			}
		}
		result = RestoreResult{rows.inserted, rows.skipped, uint(len(published)), skipped, filepath.Join(e.o.DataDir, "restored", id), append([]string{}, a.Reconnect...)}
		return nil
	})
	if err != nil {
		rollback()
		return RestoreResult{}, err
	}
	for _, root := range a.Roots {
		if root.Kind == "vault" && root.OwnerID != nil {
			if n, err := strconv.ParseInt(*root.OwnerID, 10, 64); err == nil && !appliedRows.skippedVaults[strconv.FormatInt(n, 10)] {
				_ = e.o.Vault.Scan(ctx, n)
			}
		}
	}
	return result, nil
}

// State exposes borrowed profile identity; the engine never owns Store.Close.
func (e *Engine) State() *state.Store { return e.o.Store }
