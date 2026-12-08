package archive

import (
	"otto/internal/backup/archivefs"
	"otto/internal/orderedjson"
	"sort"
)

type Root = archivefs.Root
type File = archivefs.File
type SnapshotOptions struct {
	Portable     bool `json:"portable"`
	IncludeFiles bool `json:"include_files"`
}

func DefaultSnapshotOptions() SnapshotOptions { return SnapshotOptions{IncludeFiles: true} }

type StateArchive struct {
	ArchiveFormat uint32           `json:"archive_format"`
	SchemaVersion int64            `json:"schema_version"`
	DaemonVersion string           `json:"daemon_version"`
	SnapshotAt    string           `json:"snapshot_at"`
	Records       map[string][]Row `json:"records"`
	Roots         []Root           `json:"roots"`
	Files         []File           `json:"files"`
	Excluded      []string         `json:"excluded"`
	Reconnect     []string         `json:"reconnect"`
}
type ConflictPolicy string

const (
	Abort        ConflictPolicy = "abort"
	SkipExisting ConflictPolicy = "skip_existing"
)

type RestoreOptions struct {
	Conflicts    ConflictPolicy `json:"conflicts"`
	PreviewToken string         `json:"preview_token"`
	Confirm      bool           `json:"confirm"`
}
type RestoreConflict struct {
	Kind     string `json:"kind"`
	Location string `json:"location"`
	Reason   string `json:"reason"`
}
type RestorePreview struct {
	PreviewToken string            `json:"preview_token"`
	CanRestore   bool              `json:"can_restore"`
	RecordCount  uint              `json:"record_count"`
	FileCount    uint              `json:"file_count"`
	TableCounts  map[string]uint   `json:"table_counts"`
	Conflicts    []RestoreConflict `json:"conflicts"`
	Excluded     []string          `json:"excluded"`
	Reconnect    []string          `json:"reconnect"`
	Warnings     []string          `json:"warnings"`
}
type RestoreResult struct {
	RecordsInserted uint     `json:"records_inserted"`
	RecordsSkipped  uint     `json:"records_skipped"`
	FilesRestored   uint     `json:"files_restored"`
	FilesSkipped    uint     `json:"files_skipped"`
	RestoreRoot     string   `json:"restore_root"`
	Reconnect       []string `json:"reconnect"`
}

// Value materializes serde_json::to_value of the source envelope without a
// numeric text round-trip. Row/table maps are BTreeMaps; nested Values retain
// their insertion order and already materialized Float64 bits.
func (a StateArchive) Value() *orderedjson.Object {
	out := orderedjson.New()
	out.Set("archive_format", uint64(a.ArchiveFormat))
	out.Set("schema_version", a.SchemaVersion)
	out.Set("daemon_version", a.DaemonVersion)
	out.Set("snapshot_at", a.SnapshotAt)
	tables := orderedjson.New()
	keys := []string{}
	for k := range a.Records {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		rows := []any{}
		for _, r := range a.Records[k] {
			row := orderedjson.New()
			cols := []string{}
			for c := range r {
				cols = append(cols, c)
			}
			sort.Strings(cols)
			for _, c := range cols {
				row.Set(c, orderedjson.Clone(r[c]))
			}
			rows = append(rows, row)
		}
		tables.Set(k, rows)
	}
	out.Set("records", tables)
	roots := []any{}
	for _, r := range a.Roots {
		o := orderedjson.New()
		o.Set("id", r.ID)
		o.Set("kind", r.Kind)
		if r.OwnerID != nil {
			o.Set("owner_id", *r.OwnerID)
		}
		roots = append(roots, o)
	}
	out.Set("roots", roots)
	files := []any{}
	for _, f := range a.Files {
		o := orderedjson.New()
		o.Set("root", f.Root)
		o.Set("path", f.Path)
		o.Set("sha256", f.SHA256)
		o.Set("content_base64", f.ContentBase64)
		files = append(files, o)
	}
	out.Set("files", files)
	excluded := []any{}
	for _, s := range a.Excluded {
		excluded = append(excluded, s)
	}
	out.Set("excluded", excluded)
	reconnect := []any{}
	for _, s := range a.Reconnect {
		reconnect = append(reconnect, s)
	}
	out.Set("reconnect", reconnect)
	return out
}
func (a StateArchive) MarshalJSON() ([]byte, error) { return orderedjson.Marshal(a.Value()) }
