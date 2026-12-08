package adoption

import (
	"bytes"
	"encoding/json"
	"net"
	"net/url"
	"otto/internal/state"
	"reflect"
	"strings"
)

type manifestProof struct {
	ValidationOnly bool `json:"validation_only"`
	Ready          bool `json:"ready_for_adoption"`
	Database       struct {
		SHA256    string `json:"sha256"`
		Schema    int    `json:"sqlx_schema_version"`
		Integrity string `json:"integrity"`
	} `json:"database"`
}
type metadataProof struct {
	Version             int    `json:"format_version"`
	Generation          string `json:"generation"`
	ManifestSHA         string `json:"manifest_sha256"`
	DatabaseSHA         string `json:"database_sha256"`
	Migrations          int    `json:"applied_migrations"`
	Schema              int    `json:"schema_version"`
	FK                  int    `json:"foreign_key_violations"`
	Passed              bool   `json:"passed"`
	RegistryFingerprint string `json:"release_registry_fingerprint,omitempty"`
}

func (m metadataProof) isReleaseState() bool {
	return m.Migrations == 258 && m.Schema == 259 && m.RegistryFingerprint == state.Release0710RegistrySHA256
}

func (m metadataProof) isHistoricalState() bool {
	return m.Migrations == 195 && m.Schema == 196 && m.RegistryFingerprint == ""
}

type credentialProof struct {
	PlaintextSHA             string            `json:"plaintext_sha256"`
	SourceSelectedMode       string            `json:"source_selected_mode"`
	SourceSelectors          map[string]string `json:"source_selectors"`
	SourceSelectorSHA        string            `json:"source_selector_sha256"`
	SourceGenerationSHA      string            `json:"source_generation_sha256"`
	SourceGenerationVerified bool              `json:"source_generation_verified"`

	Version      int    `json:"format_version"`
	Generation   string `json:"generation"`
	DatabaseSHA  string `json:"database_sha256"`
	EncryptedSHA string `json:"encrypted_sha256"`
	Mode         string `json:"normal_credential_mode"`
	Normal       bool   `json:"normal_default_constructor"`
	References   int    `json:"referenced_secrets"`
	Resolved     int    `json:"resolved_secrets"`
	Accounts     int    `json:"existing_accounts"`
	Runtime      bool   `json:"runtime_started"`
	Outward      bool   `json:"outward_effects"`
}
type nativeProof struct {
	Version   int  `json:"format_version"`
	Ready     bool `json:"ready_for_adoption"`
	Activated bool `json:"native_activation_performed"`
	Stable    bool `json:"source_generation_stable"`
	Frames    int  `json:"window_frames"`
	Routes    int  `json:"remembered_routes"`
	Shortcuts int  `json:"shortcut_overrides"`
}
type nativeWindow struct {
	Label      string `json:"label"`
	X          int32  `json:"x"`
	Y          int32  `json:"y"`
	W          uint32 `json:"w"`
	H          uint32 `json:"h"`
	Fullscreen bool   `json:"fullscreen"`
}
type nativeWindows struct {
	NextID  uint32         `json:"next_id"`
	Windows []nativeWindow `json:"windows"`
}
type authorityProof struct {
	Generation        string              `json:"generation"`
	Windows           []string            `json:"windows"`
	SourceAPI         string              `json:"source_api_origin"`
	TargetAPI         string              `json:"target_api_origin"`
	IDs               map[string][]string `json:"ids"`
	SessionWorkspaces map[string]string   `json:"session_workspaces"`
	DocWorkspaces     map[string]string   `json:"doc_workspaces"`
	RequestWorkspaces map[string]string   `json:"request_workspaces"`
	UserConnections   map[string][]string `json:"user_connections"`
	UserClusters      map[string][]string `json:"user_clusters"`
	VaultPaths        map[string][]string `json:"vault_paths"`
}

func validAPIOrigin(origin string) bool {
	u, e := url.Parse(origin)
	if e != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || u.Port() == "" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}
func validNativeOrigin(origin string) bool {
	u, e := url.Parse(origin)
	return e == nil && u.Scheme != "" && u.Host != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}
func validateProofs(in Inputs, source, native map[string]string, archive map[string][]byte) error {
	// Qualification is positive evidence. Missing/null booleans and counters
	// must never acquire Go's false/zero defaults and masquerade as a pass.
	for _, proof := range []struct {
		name   string
		fields []string
	}{
		{"manifest.json", []string{"validation_only", "ready_for_adoption", "database"}},
		{"metadata.json", []string{"format_version", "generation", "manifest_sha256", "database_sha256", "applied_migrations", "schema_version", "foreign_key_violations", "passed"}},
		{"credentials.json", []string{"format_version", "generation", "database_sha256", "normal_credential_mode", "normal_default_constructor", "referenced_secrets", "resolved_secrets", "existing_accounts", "runtime_started", "outward_effects"}},
		{"native.json", []string{"format_version", "ready_for_adoption", "native_activation_performed", "source_generation_stable", "window_frames", "remembered_routes", "shortcut_overrides"}},
	} {
		if err := requireEvidenceFields(archive[proof.name], proof.fields...); err != nil {
			return err
		}
	}
	var manifestFields map[string]json.RawMessage
	if err := json.Unmarshal(archive["manifest.json"], &manifestFields); err != nil {
		return errRecovery
	}
	if err := requireEvidenceFields(manifestFields["database"], "sha256", "sqlx_schema_version", "integrity"); err != nil {
		return err
	}

	var m manifestProof
	var meta metadataProof
	var credentials credentialProof
	var n nativeProof
	for _, entry := range []struct {
		name  string
		value any
	}{{"manifest.json", &m}, {"metadata.json", &meta}, {"credentials.json", &credentials}, {"native.json", &n}} {
		if err := decode(archive[entry.name], entry.value); err != nil {
			return err
		}
	}
	db, ok := source["otto.db"]
	if !ok || !digestPattern.MatchString(db) || m.Database.SHA256 != db || !m.ValidationOnly || m.Ready || m.Database.Integrity != "ok" || m.Database.Schema != meta.Schema {
		return errRecovery
	}
	if meta.Version != 1 || meta.Generation != in.Generation || meta.ManifestSHA != in.Manifest.SHA256 || meta.DatabaseSHA != db || !meta.isHistoricalState() && !meta.isReleaseState() || meta.FK != 0 || !meta.Passed {
		return errRecovery
	}
	if credentials.Version != 1 || credentials.Generation != in.Generation || credentials.DatabaseSHA != db || !credentials.Normal || credentials.References < 0 || credentials.References != credentials.Resolved || credentials.Accounts < 1 || credentials.Runtime || credentials.Outward {
		return errRecovery
	}
	// First release qualification supports the prior daemon's explicitly
	// captured fixture-only file selector. An old encrypted assessment has
	// no original selector witness and cannot silently choose a store here.
	if meta.isReleaseState() && credentials.Mode != "plaintext" {
		return errRecovery
	}
	switch credentials.Mode {
	case "encrypted":
		if requireEvidenceFields(archive["credentials.json"], "encrypted_sha256") != nil {
			return errRecovery
		}
		secret, ok := source[encryptedFile]
		if !ok || credentials.EncryptedSHA != secret {
			return errRecovery
		}
	case "plaintext":
		if requireEvidenceFields(archive["credentials.json"], "plaintext_sha256", "source_selected_mode", "source_selectors", "source_selector_sha256", "source_generation_sha256", "source_generation_verified") != nil {
			return errRecovery
		}
		plain, ok := source["secrets.json"]
		if !ok || credentials.PlaintextSHA != plain || credentials.SourceSelectedMode != "file" || !credentials.SourceGenerationVerified || !digestPattern.MatchString(credentials.SourceSelectorSHA) || !digestPattern.MatchString(credentials.SourceGenerationSHA) || len(credentials.SourceSelectors) != 2 || credentials.SourceSelectors["OTTO_SECRETS"] != "file" || credentials.SourceSelectors["OTTO_SECRETS_ALLOW_PLAINTEXT"] != "1" {
			return errRecovery
		}
	default:
		return errRecovery
	}
	if n.Version != 1 || n.Ready || n.Activated || !n.Stable || n.Frames < 1 || n.Routes < 0 || n.Shortcuts < 0 {
		return errRecovery
	}
	if !validNativeOrigin(in.SourceOrigin) || !validNativeOrigin(in.TargetOrigin) || !validAPIOrigin(in.SourceAPIOrigin) || !validAPIOrigin(in.TargetAPIOrigin) {
		return errRecovery
	}
	if source["migration-manifest.json"] != in.Manifest.SHA256 || native["native-continuity-manifest.json"] != in.NativeManifest.SHA256 {
		return errRecovery
	}
	var windows nativeWindows
	b, err := readRegular(in.NativeDirectory+"/desktop/windows.json", in.OwnerUID)
	if err != nil {
		return err
	}
	if err = decode(b, &windows); err != nil {
		return err
	}
	if int64(len(windows.Windows)) != int64(n.Frames) || windows.NextID < 1 {
		return errRecovery
	}
	labels := []string{}
	seen := map[string]bool{}
	for _, w := range windows.Windows {
		if w.Label == "" || seen[w.Label] || w.W == 0 || w.H == 0 {
			return errRecovery
		}
		seen[w.Label] = true
		labels = append(labels, w.Label)
	}
	if !seen["main"] || !reflect.DeepEqual(labels, in.Registry) {
		return errRecovery
	}
	var shortcuts struct {
		Shortcuts map[string]string `json:"shortcuts"`
	}
	b, err = readRegular(in.NativeDirectory+"/desktop/shortcuts.json", in.OwnerUID)
	if err != nil {
		return err
	}
	if err = decode(b, &shortcuts); err != nil {
		return err
	}
	if len(shortcuts.Shortcuts) != n.Shortcuts {
		return errRecovery
	}
	// Popout JSON is retained byte-for-byte; capture qualification owns its typed
	// legacy fallback and recency contract. Require valid shape, never monitor bounds.
	b, err = readRegular(in.NativeDirectory+"/desktop/popouts.json", in.OwnerUID)
	if err != nil {
		return err
	}
	if !json.Valid(b) {
		return errRecovery
	}
	var envelope struct {
		Generation string                                 `json:"generation"`
		Records    []struct{ Storage, Key, Value string } `json:"records"`
		Held       []json.RawMessage                      `json:"held"`
		Conflicts  []json.RawMessage                      `json:"conflicts"`
	}
	if err = decode(archive["envelope.json"], &envelope); err != nil {
		return err
	}
	if envelope.Generation != in.Generation || envelope.Records == nil || len(envelope.Held) != 0 || len(envelope.Conflicts) != 0 {
		return errRecovery
	}
	keys := map[string]bool{}
	for _, r := range envelope.Records {
		if r.Storage != "localStorage" || r.Key == "" || keys[r.Key] || strings.HasPrefix(r.Key, "__otto_continuity_receipt") {
			return errRecovery
		}
		keys[r.Key] = true
	}
	version, indexedDB, err := envelopeIndexedDB(archive["envelope.json"], in.Generation)
	if err != nil {
		return err
	}
	if version == 2 {
		expectedPlan, err := indexedDBPlanDigest(archive["envelope.json"], in.Generation, in.SourceAPIOrigin, in.TargetAPIOrigin, indexedDB)
		if err != nil || expectedPlan != in.TypedPlanSHA256 {
			return errRecovery
		}
	}
	var authority authorityProof
	if err = decode(archive["authority.json"], &authority); err != nil {
		return err
	}
	if authority.Generation != in.Generation || authority.SourceAPI != in.SourceAPIOrigin || authority.TargetAPI != in.TargetAPIOrigin || !reflect.DeepEqual(authority.Windows, in.Registry) {
		return errRecovery
	}
	entities := map[string]map[string]bool{}
	for _, kind := range []string{"workspaces", "sessions", "repos", "connections", "users", "api_requests", "api_collections", "workbench_docs", "vaults", "clusters"} {
		ids, ok := authority.IDs[kind]
		if !ok || ids == nil {
			return errRecovery
		}
		entities[kind] = map[string]bool{}
		for _, id := range ids {
			if id == "" || entities[kind][id] {
				return errRecovery
			}
			entities[kind][id] = true
		}
	}
	for _, pair := range []struct {
		values         map[string]string
		source, target string
	}{{authority.SessionWorkspaces, "sessions", "workspaces"}, {authority.DocWorkspaces, "workbench_docs", "workspaces"}, {authority.RequestWorkspaces, "api_requests", "workspaces"}} {
		for key, value := range pair.values {
			if !entities[pair.source][key] || !entities[pair.target][value] {
				return errRecovery
			}
		}
	}
	for _, pair := range []struct {
		values         map[string][]string
		source, target string
	}{{authority.UserConnections, "users", "connections"}, {authority.UserClusters, "users", "clusters"}} {
		for key, values := range pair.values {
			if !entities[pair.source][key] {
				return errRecovery
			}
			for _, value := range values {
				if !entities[pair.target][value] {
					return errRecovery
				}
			}
		}
	}
	for vault, paths := range authority.VaultPaths {
		if !entities["vaults"][vault] {
			return errRecovery
		}
		for _, path := range paths {
			if path == "" || strings.HasPrefix(path, "/") || strings.Contains(path, "\\") {
				return errRecovery
			}
			for _, part := range strings.Split(path, "/") {
				if part == ".." || part == "." {
					return errRecovery
				}
			}
		}
	}
	return nil
}

func requireEvidenceFields(raw []byte, fields ...string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return errRecovery
	}
	for _, field := range fields {
		value, ok := object[field]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return errRecovery
		}
	}
	return nil
}
