package adoptionqualify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/adoption"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf16"
)

type SnapshotInputs struct {
	Generation, Database               string
	Manifest, MetadataReport, Registry adoption.PinnedFile
}
type NativeSelection struct {
	Windows                          []string
	SourceAPIOrigin, TargetAPIOrigin string
}
type Snapshot struct {
	input           SnapshotInputs
	profileIdentity adoption.ProfileIdentity
	databaseInfo    os.FileInfo
	databaseSHA     string
	normalized      json.RawMessage
}
type manifestRecord struct {
	ValidationOnly bool `json:"validation_only"`
	Ready          bool `json:"ready_for_adoption"`
	Database       struct {
		SHA       string           `json:"sha256"`
		SchemaSHA string           `json:"schema_sha256"`
		Counts    map[string]int64 `json:"table_rows"`
		Version   int64            `json:"sqlx_schema_version"`
		Integrity string           `json:"integrity"`
	} `json:"database"`
}
type historicalReport struct {
	Migrations  int64  `json:"applied_migrations"`
	Version     int64  `json:"schema_version"`
	FK          int64  `json:"foreign_key_violations"`
	Tables      int64  `json:"tables"`
	Objects     int64  `json:"schema_objects"`
	Rows        int64  `json:"rows"`
	DatabaseSHA string `json:"database_sha256"`
	SchemaSHA   string `json:"schema_sha256"`
	CountsSHA   string `json:"table_counts_sha256"`
	ManifestSHA string `json:"manifest_sha256"`
	RegistrySHA string `json:"registry_sha256"`
	Scope       string `json:"scope"`
	Validation  bool   `json:"snapshot_still_validation_only"`
	Processes   int64  `json:"process_argument_matches"`
	Owners      int64  `json:"open_database_owner_matches"`
	Credentials bool   `json:"credential_semantics_verified"`
	Adoption    bool   `json:"application_adoption_verified"`
}
type migrationEntry struct {
	Version int64  `json:"version"`
	File    string `json:"file"`
	SHA384  string `json:"sha384"`
}
type frozenRegistry struct {
	Count      int              `json:"migration_count"`
	Migrations []migrationEntry `json:"migrations"`
}

func required(raw []byte, fields ...string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return errQualification
	}
	for _, field := range fields {
		value, ok := object[field]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return errQualification
		}
	}
	return nil
}
func (s *Snapshot) Generation() string                        { return s.input.Generation }
func (s *Snapshot) DatabaseSHA256() string                    { return s.databaseSHA }
func (s *Snapshot) ProfileDirectory() string                  { return filepath.Dir(s.input.Database) }
func (s *Snapshot) ProfileIdentity() adoption.ProfileIdentity { return s.profileIdentity }
func (s *Snapshot) NormalizedMetadata() json.RawMessage {
	return append(json.RawMessage(nil), s.normalized...)
}
func (s *Snapshot) checkGeneration(ctx context.Context) error {
	if s == nil || !shaPattern.MatchString(s.input.Generation) || s.databaseInfo == nil {
		return errQualification
	}
	fi, err := privateInfo(s.ProfileDirectory(), true)
	if err != nil {
		return err
	}
	id, err := identity(fi)
	if err != nil || id != s.profileIdentity {
		return errQualification
	}
	marker, err := readUnpinnedMetadata(filepath.Join(s.ProfileDirectory(), "OTTO_MIGRATION_VALIDATION_ONLY"))
	if err != nil {
		return err
	}
	var flags struct {
		Validation bool `json:"validation_only"`
	}
	if json.Unmarshal(marker, &flags) != nil || !flags.Validation {
		return errQualification
	}
	for _, pin := range []adoption.PinnedFile{s.input.Manifest, s.input.MetadataReport, s.input.Registry} {
		if _, err = readPin(pin); err != nil {
			return err
		}
	}
	if err = noSidecars(s.input.Database); err != nil {
		return err
	}
	sum, held, err := hashFile(ctx, s.input.Database)
	if err != nil || sum != s.databaseSHA || !stableFile(s.databaseInfo, held) {
		return errQualification
	}
	return nil
}
func readUnpinnedMetadata(path string) ([]byte, error) {
	file, held, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if held.Size() > 8*1024*1024 {
		return nil, errQualification
	}
	raw := make([]byte, held.Size())
	if _, err = file.ReadAt(raw, 0); err != nil && len(raw) > 0 {
		return nil, err
	}
	if err = checkHeld(file, held); err != nil {
		return nil, err
	}
	return raw, nil
}

// WithReadOnly accepts only trusted Go assessment code. It exposes no SQL or
// profile selector to a page. Physical immutable mode prevents even transient
// WAL/SHM creation; query_only and the authorizer also deny writes and ATTACH.
func (s *Snapshot) WithReadOnly(ctx context.Context, inspect func(*sql.DB) error) (err error) {
	if inspect == nil {
		return errQualification
	}
	if err = s.checkGeneration(ctx); err != nil {
		return err
	}
	db, err := openReadOnly(s.input.Database)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := db.Close()
		afterErr := s.checkGeneration(ctx)
		err = errors.Join(err, closeErr, afterErr)
	}()
	if err = db.PingContext(ctx); err != nil {
		return errQualification
	}
	if _, err = db.ExecContext(ctx, "BEGIN"); err != nil {
		return errQualification
	}
	inspectErr := inspect(db)
	_, rollbackErr := db.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
	return errors.Join(inspectErr, rollbackErr)
}
func VerifyMetadata(ctx context.Context, in SnapshotInputs) (*Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !shaPattern.MatchString(in.Generation) {
		return nil, errQualification
	}
	fi, err := privateInfo(filepath.Dir(in.Database), true)
	if err != nil {
		return nil, err
	}
	profileID, err := identity(fi)
	if err != nil {
		return nil, err
	}
	rawManifest, err := readPin(in.Manifest)
	if err != nil {
		return nil, err
	}
	rawReport, err := readPin(in.MetadataReport)
	if err != nil {
		return nil, err
	}
	rawRegistry, err := readPin(in.Registry)
	if err != nil {
		return nil, err
	}
	if err = required(rawManifest, "validation_only", "ready_for_adoption", "database"); err != nil {
		return nil, err
	}
	var manifestFields map[string]json.RawMessage
	_ = json.Unmarshal(rawManifest, &manifestFields)
	if err = required(manifestFields["database"], "sha256", "schema_sha256", "table_rows", "sqlx_schema_version", "integrity"); err != nil {
		return nil, err
	}
	if err = required(rawReport, "applied_migrations", "schema_version", "foreign_key_violations", "tables", "schema_objects", "rows", "database_sha256", "schema_sha256", "table_counts_sha256", "manifest_sha256", "registry_sha256", "scope", "snapshot_still_validation_only", "process_argument_matches", "open_database_owner_matches", "credential_semantics_verified", "application_adoption_verified"); err != nil {
		return nil, err
	}
	var manifest manifestRecord
	var report historicalReport
	var registry frozenRegistry
	if json.Unmarshal(rawManifest, &manifest) != nil || json.Unmarshal(rawReport, &report) != nil || json.Unmarshal(rawRegistry, &registry) != nil {
		return nil, errQualification
	}
	expected, err := validateRegistry(registry)
	if err != nil {
		return nil, err
	}
	// Both admitted inventories cover every version except the historical
	// gap at 0057. The release inventory is independently pinned below.
	migrationCount := int64(len(expected))
	version := int64(registry.Count + 1)
	if !manifest.ValidationOnly || manifest.Ready || manifest.Database.Version != version || manifest.Database.Integrity != "ok" || manifest.Database.Counts == nil {
		return nil, errQualification
	}
	if report.Migrations != migrationCount || report.Version != version || report.FK != 0 || report.Tables < 1 || report.Objects < 1 || report.Rows < 0 || report.ManifestSHA != in.Manifest.SHA256 || report.RegistrySHA != in.Registry.SHA256 || report.Scope != "Inactive copied profile metadata only" || !report.Validation || report.Processes != 0 || report.Owners != 0 || report.Credentials || report.Adoption {
		return nil, errQualification
	}
	if !shaPattern.MatchString(report.DatabaseSHA) || !shaPattern.MatchString(report.SchemaSHA) || !shaPattern.MatchString(report.CountsSHA) || report.DatabaseSHA != manifest.Database.SHA || report.SchemaSHA != manifest.Database.SchemaSHA {
		return nil, errQualification
	}
	hash, dbInfo, err := hashFile(ctx, in.Database)
	if err != nil || hash != report.DatabaseSHA {
		return nil, errQualification
	}
	snapshot := &Snapshot{input: in, profileIdentity: profileID, databaseInfo: dbInfo, databaseSHA: hash}
	err = snapshot.WithReadOnly(ctx, func(db *sql.DB) error {
		var queryOnly int
		if err := db.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil || queryOnly != 1 {
			return errQualification
		}
		rows, err := db.QueryContext(ctx, "PRAGMA quick_check")
		if err != nil {
			return errQualification
		}
		checks := 0
		for rows.Next() {
			var value string
			if err = rows.Scan(&value); err != nil || value != "ok" {
				rows.Close()
				return errQualification
			}
			checks++
		}
		scanErr := rows.Err()
		closeErr := rows.Close()
		if scanErr != nil || closeErr != nil || checks != 1 {
			return errQualification
		}
		rows, err = db.QueryContext(ctx, "PRAGMA foreign_key_check")
		if err != nil {
			return errQualification
		}
		bad := rows.Next()
		scanErr = rows.Err()
		closeErr = rows.Close()
		if bad || scanErr != nil || closeErr != nil {
			return errQualification
		}
		if err = verifyLedger(ctx, db, expected); err != nil {
			return err
		}
		schema, counts, err := readSchema(ctx, db)
		if err != nil {
			return err
		}
		schemaRaw, err := pythonJSON(schema)
		if err != nil {
			return err
		}
		countRaw, err := pythonJSON(counts)
		if err != nil {
			return err
		}
		var total int64
		for _, count := range counts {
			if count < 0 {
				return errQualification
			}
			total += count
		}
		if sha(schemaRaw) != report.SchemaSHA || sha(countRaw) != report.CountsSHA || !reflect.DeepEqual(counts, manifest.Database.Counts) || int64(len(counts)) != report.Tables || int64(len(schema)) != report.Objects || total != report.Rows {
			return errQualification
		}
		return nil
	})
	if err != nil {
		return nil, errQualification
	}
	normalized := map[string]any{"format_version": 1, "generation": in.Generation, "manifest_sha256": in.Manifest.SHA256, "database_sha256": hash, "applied_migrations": migrationCount, "schema_version": version, "foreign_key_violations": 0, "passed": true, "verification_scope": "Exact inactive copied profile metadata only", "metadata_report_sha256": in.MetadataReport.SHA256, "registry_sha256": in.Registry.SHA256, "final_freshness_verified": false, "credential_semantics_verified": false, "application_adoption_verified": false}
	if version == 259 {
		normalized["release_registry_fingerprint"] = state.Release0710RegistrySHA256
	}
	snapshot.normalized, err = json.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}
func validateRegistry(registry frozenRegistry) (map[int64]migrationEntry, error) {
	if (registry.Count != 195 && registry.Count != 258) || len(registry.Migrations) != registry.Count {
		return nil, errQualification
	}
	versionLimit := int64(registry.Count + 1)
	expected := map[int64]migrationEntry{}
	for _, entry := range registry.Migrations {
		match := migrationPattern.FindStringSubmatch(entry.File)
		if len(match) != 3 || entry.Version < 1 || entry.Version > versionLimit || entry.Version == 57 || !sum384Pattern.MatchString(entry.SHA384) {
			return nil, errQualification
		}
		version, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil || version != entry.Version {
			return nil, errQualification
		}
		if _, ok := expected[version]; ok {
			return nil, errQualification
		}
		expected[version] = entry
	}
	fingerprint := sha256.New()
	for version := int64(1); version <= versionLimit; version++ {
		if version == 57 {
			continue
		}
		entry, ok := expected[version]
		if !ok {
			return nil, errQualification
		}
		fmt.Fprintf(fingerprint, "crates/otto-state/migrations/%s\x00%s\n", entry.File, entry.SHA384)
	}
	if versionLimit == 259 && hex.EncodeToString(fingerprint.Sum(nil)) != state.Release0710RegistrySHA256 {
		return nil, errQualification
	}
	return expected, nil
}
func verifyLedger(ctx context.Context, db *sql.DB, expected map[int64]migrationEntry) error {
	rows, err := db.QueryContext(ctx, "SELECT version,description,CAST(success AS INTEGER),typeof(success),checksum FROM _sqlx_migrations")
	if err != nil {
		return errQualification
	}
	defer rows.Close()
	seen := map[int64]bool{}
	for rows.Next() {
		var version, success int64
		var description, storage string
		var checksum []byte
		if err = rows.Scan(&version, &description, &success, &storage, &checksum); err != nil {
			return errQualification
		}
		entry, ok := expected[version]
		if !ok || seen[version] || storage != "integer" || success != 1 {
			return errQualification
		}
		match := migrationPattern.FindStringSubmatch(entry.File)
		if description != strings.ReplaceAll(match[2], "_", " ") || hex.EncodeToString(checksum) != entry.SHA384 {
			return errQualification
		}
		seen[version] = true
	}
	if rows.Err() != nil || len(seen) != len(expected) {
		return errQualification
	}
	return nil
}
func readSchema(ctx context.Context, db *sql.DB) ([][]any, map[string]int64, error) {
	schema := [][]any{}
	rows, err := db.QueryContext(ctx, "SELECT type,name,tbl_name,sql FROM sqlite_master ORDER BY type,name")
	if err != nil {
		return nil, nil, errQualification
	}
	for rows.Next() {
		var kind, name, table string
		var text sql.NullString
		if err = rows.Scan(&kind, &name, &table, &text); err != nil {
			rows.Close()
			return nil, nil, errQualification
		}
		var sqlValue any
		if text.Valid {
			sqlValue = text.String
		}
		schema = append(schema, []any{kind, name, table, sqlValue})
	}
	scanErr := rows.Err()
	closeErr := rows.Close()
	if scanErr != nil || closeErr != nil {
		return nil, nil, errQualification
	}
	counts := map[string]int64{}
	for _, row := range schema {
		if row[0] != "table" || strings.HasPrefix(row[1].(string), "sqlite_") {
			continue
		}
		name := row[1].(string)
		var count int64
		if err = db.QueryRowContext(ctx, `SELECT count(*) FROM "`+strings.ReplaceAll(name, `"`, `""`)+`"`).Scan(&count); err != nil {
			return nil, nil, errQualification
		}
		counts[name] = count
	}
	return schema, counts, nil
}

// Match Python's json.dumps(..., ensure_ascii=True, separators=(',',':')).
// Source SQL text may contain Unicode or HTML characters; hashes must not
// depend on Go's default HTML escaping or literal Unicode serialization.
func pythonJSON(value any) ([]byte, error) {
	var compact bytes.Buffer
	encoder := json.NewEncoder(&compact)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	raw := bytes.TrimSuffix(compact.Bytes(), []byte("\n"))
	var result bytes.Buffer
	for _, r := range string(raw) {
		if r <= 126 {
			result.WriteRune(r)
			continue
		}
		if r <= 0xffff {
			fmt.Fprintf(&result, "\\u%04x", r)
		} else {
			high, low := utf16.EncodeRune(r)
			fmt.Fprintf(&result, "\\u%04x\\u%04x", high, low)
		}
	}
	return result.Bytes(), nil
}
