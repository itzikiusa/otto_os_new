package nativebridge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/adoption"
	"otto/internal/auth"
	"otto/internal/desktop/bridge"
	"otto/internal/identity"
	"otto/internal/rbac"
	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/state"
)

type ordinaryPreparedStore struct{ selection adoption.HostSelection }

func (s ordinaryPreparedStore) TargetStoreIdentifier() string {
	return "12345678-1234-4234-8234-123456789abc"
}
func (s ordinaryPreparedStore) SelectedProfileIdentity() (uint64, uint64, uint32) {
	return s.selection.ProfileIdentity.Device, s.selection.ProfileIdentity.Inode, s.selection.OwnerUID
}
func (ordinaryPreparedStore) ValidateSelectedStore(context.Context, bridge.Caller) error { return nil }
func (ordinaryPreparedStore) ValidateSelectedView(context.Context, NativeView) error     { return nil }

// Actual Prepared/database/normal token policy; only the native view/store
// callback is the same explicit unit fixture used by the existing host suite.
// This does not claim installed WK/native qualification.
func TestActualPreparedOrdinarySessionBeginValidatesCopiedDatabaseWithoutTouch(t *testing.T) {
	prepared, token, user := ordinaryPreparedFixture(t)
	selected, err := prepared.ContinuitySelection()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := prepared.InitialCopiedDatabasePin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	before := ordinaryFileSHA(t, pin.Path)
	coordinator, err := NewContinuityCoordinator(prepared, prepared.Journal())
	if err != nil {
		t.Fatal(err)
	}
	registry := bridge.NewWindowRegistry()
	if err := registry.Replace(selected.Registry); err != nil {
		t.Fatal(err)
	}
	host := newHost(bridge.Services{Continuity: coordinator, Windows: registry}, nil)
	host.apiOrigin = selected.TargetAPIOrigin
	if err := host.BindContinuityStore(ordinaryPreparedStore{selection: selected}); err != nil {
		t.Fatal(err)
	}
	target, err := host.register(911, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	frame := NativeMessage{ViewID: 911, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
	result := continuityObject(t, continuityCall(host, frame, "continuity_begin", nil))
	proof, ok := result["ordinary_session"].(map[string]any)
	if !ok {
		t.Fatal("actual copied ordinary session produced no preservation approval")
	}
	if proof["record_index"] != float64(1) || proof["user_id"] != user || proof["token_sha256"] != rbac.TokenHash(token) || proof["generation"] != selected.Generation || proof["envelope_sha256"] != selected.EnvelopeSHA256 || proof["lease"] != result["lease"] || proof["target_store_id"] != result["target_store_id"] || proof["target_api_origin"] != selected.TargetAPIOrigin {
		t.Fatal("ordinary approval was not bound to original record/selected lease/store/API")
	}
	if ordinaryFileSHA(t, pin.Path) != before {
		t.Fatal("qualifying copied login mutated the database")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(pin.Path + suffix); !os.IsNotExist(err) {
			t.Fatal("read-only auth created SQLite sidecar", suffix)
		}
	}
}

func TestCopiedOrdinarySessionReaderRejectsDigestUserAndSidecarChanges(t *testing.T) {
	prepared, token, user := ordinaryPreparedFixture(t)
	pin, err := prepared.InitialCopiedDatabasePin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	before := ordinaryFileSHA(t, pin.Path)
	if err := auth.ValidateCopiedInteractiveSession(context.Background(), pin.Path, pin.SHA256, token, user); err != nil {
		t.Fatal("valid copied session refused", err)
	}
	if err := auth.ValidateCopiedInteractiveSession(context.Background(), pin.Path, strings.Repeat("0", 64), token, user); err == nil {
		t.Fatal("wrong copied generation digest accepted")
	}
	if err := auth.ValidateCopiedInteractiveSession(context.Background(), pin.Path, pin.SHA256, token, "foreign-user"); err == nil {
		t.Fatal("foreign source user accepted")
	}
	sidecar := pin.Path + "-wal"
	ordinaryMustWrite(t, sidecar, []byte("private fixture sidecar"))
	if err := auth.ValidateCopiedInteractiveSession(context.Background(), pin.Path, pin.SHA256, token, user); err == nil {
		t.Fatal("mutable SQLite sidecar accepted as immutable full-copy auth")
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	if ordinaryFileSHA(t, pin.Path) != before {
		t.Fatal("copied login qualification rewrote database")
	}
}

func ordinaryMustWrite(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
func ordinaryFileSHA(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
func ordinaryWriteArtifact(t *testing.T, path string, value any) adoption.PinnedFile {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	ordinaryMustWrite(t, path, b)
	return adoption.PinnedFile{Path: path, SHA256: ordinaryFileSHA(t, path)}
}
func ordinaryScalarDigest(records []map[string]string) string {
	h := sha256.New()
	h.Write([]byte("otto-continuity-records-v1\x00"))
	for _, record := range records {
		for _, field := range []string{"storage", "key", "value"} {
			value := record[field]
			fmt.Fprintf(h, "%d:%s", len([]byte(value)), value)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
func ordinaryPreparedFixture(t *testing.T) (*adoption.Prepared, string, string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, native, inputDir := filepath.Join(base, "source"), filepath.Join(base, "native"), filepath.Join(base, "inputs")
	for _, p := range []string{source, native, inputDir} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	store, err := state.Open(context.Background(), filepath.Join(source, "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = store.Close()
		}
	})
	hash, err := rbac.HashPassword("synthetic-adoption-only-password")
	if err != nil {
		t.Fatal(err)
	}
	user, err := identity.New(store).Create(context.Background(), "copied-fixture-user", hash, "Copied fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.New(store).Issue(context.Background(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldSeen := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)
	if err := store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE auth_sessions SET last_seen_at=? WHERE token_hash=?", oldSeen, rbac.TokenHash(token))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	keep := []byte(`{"enabled":true,"port":7701}`)
	if err := settings.New(store).Put(context.Background(), "network_listener", json.RawMessage(keep)); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	ordinaryMustWrite(t, filepath.Join(source, secrets.ValidationMarker), []byte(secrets.ValidationMarkerContents))
	var master secrets.MasterKey
	for i := range master {
		master[i] = byte(i + 1)
	}
	encrypted, err := secrets.Seal(master, map[string]string{"fixture-opaque-reference": "synthetic-sensitive-value"})
	if err != nil {
		t.Fatal(err)
	}
	ordinaryMustWrite(t, filepath.Join(source, secrets.EncryptedFile), encrypted)
	ordinaryMustWrite(t, filepath.Join(source, "library", "fixture-note.md"), []byte("synthetic copied content\n"))
	generation := strings.Repeat("a", 64)
	manifest := ordinaryWriteArtifact(t, filepath.Join(source, "migration-manifest.json"), map[string]any{"validation_only": true, "ready_for_adoption": false, "database": map[string]any{"sha256": ordinaryFileSHA(t, filepath.Join(source, "otto.db")), "sqlx_schema_version": 196, "integrity": "ok"}})
	metadata := ordinaryWriteArtifact(t, filepath.Join(inputDir, "metadata.json"), map[string]any{"format_version": 1, "generation": generation, "manifest_sha256": manifest.SHA256, "database_sha256": ordinaryFileSHA(t, filepath.Join(source, "otto.db")), "applied_migrations": 195, "schema_version": 196, "foreign_key_violations": 0, "passed": true})
	credentials := ordinaryWriteArtifact(t, filepath.Join(inputDir, "credentials.json"), map[string]any{"format_version": 1, "generation": generation, "database_sha256": ordinaryFileSHA(t, filepath.Join(source, "otto.db")), "encrypted_sha256": ordinaryFileSHA(t, filepath.Join(source, secrets.EncryptedFile)), "normal_credential_mode": "encrypted", "normal_default_constructor": true, "referenced_secrets": 1, "resolved_secrets": 1, "existing_accounts": 1, "runtime_started": false, "outward_effects": false})
	frames := map[string]any{"next_id": 3, "windows": []any{map[string]any{"label": "main", "x": -2000, "y": 0, "w": 1280, "h": 800, "fullscreen": false}, map[string]any{"label": "w2", "x": 0, "y": 50, "w": 1440, "h": 900, "fullscreen": true}}}
	ordinaryWriteArtifact(t, filepath.Join(native, "desktop", "windows.json"), frames)
	ordinaryWriteArtifact(t, filepath.Join(native, "desktop", "popouts.json"), map[string]any{"frames": map[string]any{}, "order": []string{}})
	ordinaryWriteArtifact(t, filepath.Join(native, "desktop", "shortcuts.json"), map[string]any{"shortcuts": map[string]string{"snip": "", "assistant": "Alt+Space"}})
	ordinaryMustWrite(t, filepath.Join(native, secrets.ValidationMarker), []byte(secrets.ValidationMarkerContents))
	nm := ordinaryWriteArtifact(t, filepath.Join(native, "native-continuity-manifest.json"), map[string]any{"format_version": 1, "ready_for_adoption": false, "native_activation_performed": false, "source_generation_stable": true, "window_frames": 2, "remembered_routes": 0, "shortcut_overrides": 2})
	records := []map[string]string{{"storage": "localStorage", "key": "otto_theme", "value": "warm"}, {"storage": "localStorage", "key": "otto_token", "value": token}, {"storage": "localStorage", "key": "otto_direction", "value": "rtl"}}
	rawEnvelope, _ := json.Marshal(map[string]any{"generation": generation, "records": records})
	envelopePath := filepath.Join(inputDir, "envelope.json")
	ordinaryMustWrite(t, envelopePath, rawEnvelope)
	envelope := adoption.PinnedFile{Path: envelopePath, SHA256: ordinaryFileSHA(t, envelopePath)}
	ids := map[string]any{"workspaces": []string{}, "sessions": []string{}, "repos": []string{}, "connections": []string{}, "users": []string{user.ID}, "api_requests": []string{}, "api_collections": []string{}, "workbench_docs": []string{}, "vaults": []string{}, "clusters": []string{}}
	authority := ordinaryWriteArtifact(t, filepath.Join(inputDir, "authority.json"), map[string]any{"generation": generation, "ordinary_session": map[string]any{"version": 1, "user_id": user.ID, "source_origin": "tauri://localhost"}, "windows": []string{"main", "w2"}, "source_api_origin": "http://127.0.0.1:7700", "target_api_origin": "http://127.0.0.1:17700", "ids": ids, "session_workspaces": map[string]string{}, "doc_workspaces": map[string]string{}, "request_workspaces": map[string]string{}, "user_connections": map[string][]string{user.ID: {}}, "user_clusters": map[string][]string{user.ID: {}}, "vault_paths": map[string][]string{}})
	in := adoption.Inputs{Generation: generation, SourceProfile: source, Destination: filepath.Join(base, "new-selected-generation"), Manifest: manifest, Metadata: metadata, Credentials: credentials, NativeDirectory: native, NativeManifest: nm, Envelope: envelope, Authority: authority, TypedPlanSHA256: ordinaryScalarDigest(records), SourceOrigin: "tauri://localhost", TargetOrigin: "wails://wails", SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700", Registry: []string{"main", "w2"}, OwnerUID: uint32(os.Getuid())}
	p, err := adoption.Prepare(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return p, token, user.ID
}
