package adoption

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"otto/internal/rbac"
	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/state"
)

type preparedFixture struct {
	input          Inputs
	sourceTrees    map[string]map[string]string
	sourceSettings []byte
}

func mustWrite(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
func fileSHA(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
func writeArtifact(t *testing.T, path string, value any) PinnedFile {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, b)
	return PinnedFile{Path: path, SHA256: fileSHA(t, path)}
}
func treeSHA(t *testing.T, root string) map[string]string {
	t.Helper()
	result := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("nonregular synthetic fixture")
		}
		r, e := filepath.Rel(root, p)
		if e != nil {
			return e
		}
		result[filepath.ToSlash(r)] = fileSHA(t, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}
func sameTree(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
func exactRecordsDigest() string {
	h := sha256.New()
	_, _ = h.Write([]byte("otto-continuity-records-v1\x00"))
	for _, v := range []string{"localStorage", "otto_theme", "warm"} {
		_, _ = fmt.Fprintf(h, "%d:", len([]byte(v)))
		_, _ = h.Write([]byte(v))
	}
	return hex.EncodeToString(h.Sum(nil))
}
func fixture(t *testing.T) preparedFixture { return adoptionFixture(t, false) }

// Only current-host Store/schema contract tests may request this fixture.
func currentHostFixture(t *testing.T) preparedFixture { return adoptionFixture(t, true) }

func adoptionFixture(t *testing.T, currentHost bool) preparedFixture {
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
	hash, err := rbac.HashPassword("synthetic-adoption-only-password")
	if err != nil {
		t.Fatal(err)
	}
	keep := []byte(`{"enabled":true,"port":7701}`)
	userID, migrations, schema, err := adoptionSeedFixture(context.Background(), source, hash, keep, currentHost)
	if err != nil {
		t.Fatal(err)
	}
	if !currentHost && (migrations != 195 || schema != 196) {
		t.Fatal("legacy source fixture has a host ledger")
	}
	mustWrite(t, filepath.Join(source, secrets.ValidationMarker), []byte(secrets.ValidationMarkerContents))
	var master secrets.MasterKey
	for i := range master {
		master[i] = byte(i + 1)
	}
	encrypted, err := secrets.Seal(master, map[string]string{"fixture-opaque-reference": "synthetic-sensitive-value"})
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(source, secrets.EncryptedFile), encrypted)
	mustWrite(t, filepath.Join(source, "library", "fixture-note.md"), []byte("synthetic copied content\n"))
	generation := strings.Repeat("a", 64)
	manifest := writeArtifact(t, filepath.Join(source, "migration-manifest.json"), map[string]any{"validation_only": true, "ready_for_adoption": false, "database": map[string]any{"sha256": fileSHA(t, filepath.Join(source, "otto.db")), "sqlx_schema_version": schema, "integrity": "ok"}})
	metadata := writeArtifact(t, filepath.Join(inputDir, "metadata.json"), map[string]any{"format_version": 1, "generation": generation, "manifest_sha256": manifest.SHA256, "database_sha256": fileSHA(t, filepath.Join(source, "otto.db")), "applied_migrations": migrations, "schema_version": schema, "foreign_key_violations": 0, "passed": true})
	credentials := writeArtifact(t, filepath.Join(inputDir, "credentials.json"), map[string]any{"format_version": 1, "generation": generation, "database_sha256": fileSHA(t, filepath.Join(source, "otto.db")), "encrypted_sha256": fileSHA(t, filepath.Join(source, secrets.EncryptedFile)), "normal_credential_mode": "encrypted", "normal_default_constructor": true, "referenced_secrets": 1, "resolved_secrets": 1, "existing_accounts": 1, "runtime_started": false, "outward_effects": false})
	frames := map[string]any{"next_id": 3, "windows": []any{map[string]any{"label": "main", "x": -2000, "y": 0, "w": 1280, "h": 800, "fullscreen": false}, map[string]any{"label": "w2", "x": 0, "y": 50, "w": 1440, "h": 900, "fullscreen": true}}}
	writeArtifact(t, filepath.Join(native, "desktop", "windows.json"), frames)
	writeArtifact(t, filepath.Join(native, "desktop", "popouts.json"), map[string]any{"frames": map[string]any{}, "order": []string{}})
	writeArtifact(t, filepath.Join(native, "desktop", "shortcuts.json"), map[string]any{"shortcuts": map[string]string{"snip": "", "assistant": "Alt+Space"}})
	mustWrite(t, filepath.Join(native, secrets.ValidationMarker), []byte(secrets.ValidationMarkerContents))
	nm := writeArtifact(t, filepath.Join(native, "native-continuity-manifest.json"), map[string]any{"format_version": 1, "ready_for_adoption": false, "native_activation_performed": false, "source_generation_stable": true, "window_frames": 2, "remembered_routes": 0, "shortcut_overrides": 2})
	rawEnvelope := []byte(`{"generation":"` + generation + `","records":[{"storage":"localStorage","key":"otto_theme","value":"warm"}]}`)
	envelopePath := filepath.Join(inputDir, "envelope.json")
	mustWrite(t, envelopePath, rawEnvelope)
	envelope := PinnedFile{Path: envelopePath, SHA256: fileSHA(t, envelopePath)}
	ids := map[string]any{"workspaces": []string{}, "sessions": []string{}, "repos": []string{}, "connections": []string{}, "users": []string{userID}, "api_requests": []string{}, "api_collections": []string{}, "workbench_docs": []string{}, "vaults": []string{}, "clusters": []string{}}
	authority := writeArtifact(t, filepath.Join(inputDir, "authority.json"), map[string]any{"generation": generation, "windows": []string{"main", "w2"}, "source_api_origin": "http://127.0.0.1:7700", "target_api_origin": "http://127.0.0.1:17700", "ids": ids, "session_workspaces": map[string]string{}, "doc_workspaces": map[string]string{}, "request_workspaces": map[string]string{}, "user_connections": map[string][]string{userID: {}}, "user_clusters": map[string][]string{userID: {}}, "vault_paths": map[string][]string{}})
	in := Inputs{Generation: generation, SourceProfile: source, Destination: filepath.Join(base, "new-selected-generation"), Manifest: manifest, Metadata: metadata, Credentials: credentials, NativeDirectory: native, NativeManifest: nm, Envelope: envelope, Authority: authority, TypedPlanSHA256: exactRecordsDigest(), SourceOrigin: "tauri://localhost", TargetOrigin: "wails://wails", SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700", Registry: []string{"main", "w2"}, OwnerUID: uint32(os.Getuid())}
	trees := map[string]map[string]string{}
	for _, r := range []string{source, native, inputDir} {
		trees[r] = treeSHA(t, r)
	}
	return preparedFixture{input: in, sourceTrees: trees, sourceSettings: keep}
}
func assertSources(t *testing.T, f preparedFixture) {
	t.Helper()
	for p, before := range f.sourceTrees {
		if !sameTree(before, treeSHA(t, p)) {
			t.Fatal("adoption modified a source synthetic generation")
		}
	}
}
func prepare(t *testing.T, f preparedFixture) *Prepared {
	t.Helper()
	p, err := Prepare(context.Background(), f.input)
	if err != nil {
		t.Fatalf("new-generation preparation unavailable: %v", err)
	}
	if p == nil {
		t.Fatal("Prepare returned nil selection")
	}
	return p
}
func begin(t *testing.T, p *Prepared, in Inputs) {
	t.Helper()
	if err := p.Journal().Begin(context.Background(), in.Generation, in.Envelope.SHA256, in.TypedPlanSHA256, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
}
func dataReady(t *testing.T, p *Prepared, in Inputs) {
	t.Helper()
	if err := p.Journal().DataReady(context.Background(), in.Generation, in.Envelope.SHA256, in.TypedPlanSHA256, in.TypedPlanSHA256, receiptDigest(in), "11111111-2222-4333-8444-555555555555"); err != nil {
		t.Fatal(err)
	}
}

type readyProbe struct{ fail bool }

func (r readyProbe) AssertReady(ctx context.Context, generation, origin string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.fail || generation != strings.Repeat("a", 64) || origin != "http://127.0.0.1:17700" {
		return errors.New("actual child/peer unavailable")
	}
	return nil
}
func finish(t *testing.T, p *Prepared, in Inputs) {
	t.Helper()
	active, err := p.ActivateNormal(context.Background(), &ownerProbe{generation: in.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if err = active.MarkReady(context.Background(), readyProbe{}); err != nil {
		t.Fatal(err)
	}
	commit(t, p, in)
}
func commit(t *testing.T, p *Prepared, in Inputs) {
	t.Helper()
	if err := p.Journal().Commit(context.Background(), in.Generation, in.Envelope.SHA256, in.TypedPlanSHA256, in.TypedPlanSHA256); err != nil {
		t.Fatal(err)
	}
}
func status(t *testing.T, p *Prepared, in Inputs) string {
	t.Helper()
	v, err := p.Journal().Status(context.Background(), in.Generation, in.Envelope.SHA256, in.TypedPlanSHA256)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPrepareNewGenerationRetainsMarkerCopiesBytesAndProducesOpaqueSelection(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	assertSources(t, f)
	if p.ProfileDirectory() != filepath.Join(f.input.Destination, "profile") {
		t.Fatal("prepared target escaped new generation")
	}
	for _, name := range []string{"otto.db", secrets.EncryptedFile, "library/fixture-note.md"} {
		if fileSHA(t, filepath.Join(p.ProfileDirectory(), name)) != fileSHA(t, filepath.Join(f.input.SourceProfile, name)) {
			t.Fatal("copied profile content mismatch")
		}
	}
	if _, err := os.Lstat(filepath.Join(p.ProfileDirectory(), secrets.ValidationMarker)); err != nil {
		t.Fatal("prepared profile lost inert marker")
	}
	for _, name := range []string{"windows.json", "popouts.json", "shortcuts.json"} {
		if fileSHA(t, filepath.Join(p.ProfileDirectory(), "desktop", name)) != fileSHA(t, filepath.Join(f.input.NativeDirectory, "desktop", name)) {
			t.Fatal("native continuation state changed")
		}
	}
	selection, err := p.ContinuitySelection()
	if err != nil {
		t.Fatal(err)
	}
	if selection.Generation != f.input.Generation || selection.EnvelopeSHA256 != f.input.Envelope.SHA256 || selection.TypedPlanSHA256 != f.input.TypedPlanSHA256 || selection.ProfileIdentity.Device == 0 || selection.ProfileIdentity.Inode == 0 {
		t.Fatal("opaque selection lost bound generation/digests/identity")
	}
	raw, _ := os.ReadFile(f.input.Envelope.Path)
	if selection.EnvelopeJSON != string(raw) {
		t.Fatal("original exact envelope bytes were reencoded")
	}
	if selection.OwnerUID != f.input.OwnerUID || selection.TargetOrigin != f.input.TargetOrigin || selection.TargetAPIOrigin != f.input.TargetAPIOrigin {
		t.Fatal("host origins/owner altered")
	}
	if status(t, p, f.input) != "pending" {
		t.Fatal("new selected generation was automatically activated")
	}
	if len(selection.Registry) != 2 || len(selection.Authority) == 0 {
		t.Fatal("selected registry/authority absent")
	}
	selection.Registry[0] = "forged"
	selection.Authority[0] = '!'
	f.input.Registry[0] = "forged-input"
	again, err := p.ContinuitySelection()
	if err != nil || again.Registry[0] != "main" || !json.Valid(again.Authority) {
		t.Fatal("mutable caller state changed opaque selection")
	}
}
func TestPrepareRejectsStalePinsForeignGenerationsUnresolvedReferencesAndUnreadyNative(t *testing.T) {
	changes := []struct {
		name   string
		change func(*testing.T, *Inputs)
	}{
		{"manifest pin", func(t *testing.T, in *Inputs) { in.Manifest.SHA256 = strings.Repeat("0", 64) }},
		{"database bytes", func(t *testing.T, in *Inputs) {
			mustWrite(t, filepath.Join(in.SourceProfile, "otto.db"), []byte("changed synthetic database"))
		}},
		{"metadata generation", func(t *testing.T, in *Inputs) {
			var v map[string]any
			b, _ := os.ReadFile(in.Metadata.Path)
			_ = json.Unmarshal(b, &v)
			v["generation"] = strings.Repeat("c", 64)
			in.Metadata = writeArtifact(t, in.Metadata.Path, v)
		}},
		{"metadata schema", func(t *testing.T, in *Inputs) {
			var v map[string]any
			b, _ := os.ReadFile(in.Metadata.Path)
			_ = json.Unmarshal(b, &v)
			v["schema_version"] = 195
			in.Metadata = writeArtifact(t, in.Metadata.Path, v)
		}},
		{"unresolved references", func(t *testing.T, in *Inputs) {
			var v map[string]any
			b, _ := os.ReadFile(in.Credentials.Path)
			_ = json.Unmarshal(b, &v)
			v["resolved_secrets"] = 0
			in.Credentials = writeArtifact(t, in.Credentials.Path, v)
		}},
		{"not normal credential mode", func(t *testing.T, in *Inputs) {
			var v map[string]any
			b, _ := os.ReadFile(in.Credentials.Path)
			_ = json.Unmarshal(b, &v)
			v["normal_default_constructor"] = false
			in.Credentials = writeArtifact(t, in.Credentials.Path, v)
		}},
		{"unready native generation", func(t *testing.T, in *Inputs) {
			var v map[string]any
			b, _ := os.ReadFile(in.NativeManifest.Path)
			_ = json.Unmarshal(b, &v)
			v["source_generation_stable"] = false
			in.NativeManifest = writeArtifact(t, in.NativeManifest.Path, v)
		}},
		{"registry mismatch", func(t *testing.T, in *Inputs) { in.Registry = []string{"main", "w3"} }},
		{"authority generation", func(t *testing.T, in *Inputs) {
			var v map[string]any
			b, _ := os.ReadFile(in.Authority.Path)
			_ = json.Unmarshal(b, &v)
			v["generation"] = strings.Repeat("d", 64)
			in.Authority = writeArtifact(t, in.Authority.Path, v)
		}},
	}
	for _, c := range changes {
		t.Run(c.name, func(t *testing.T) {
			f := fixture(t)
			c.change(t, &f.input)
			if _, err := Prepare(context.Background(), f.input); err == nil {
				t.Fatal("unqualified input accepted")
			}
			if _, err := os.Lstat(f.input.Destination); !os.IsNotExist(err) {
				t.Fatal("rejected source reserved or altered destination")
			}
		})
	}
}
func TestPrepareNeverOverwritesExistingDestinationOrNestsInSource(t *testing.T) {
	f := fixture(t)
	if err := os.Mkdir(f.input.Destination, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(f.input.Destination, "user-work")
	mustWrite(t, sentinel, []byte("retain"))
	if _, err := Prepare(context.Background(), f.input); err == nil {
		t.Fatal("existing generation overwritten")
	}
	if string(mustRead(t, sentinel)) != "retain" {
		t.Fatal("existing work changed")
	}
	f.input.Destination = filepath.Join(f.input.SourceProfile, "nested")
	if _, err := Prepare(context.Background(), f.input); err == nil {
		t.Fatal("source destination overlap accepted")
	}
	assertSources(t, f)
}
func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestPrepareRejectsSymlinkAndCancellationWithoutMutatingSource(t *testing.T) {
	f := fixture(t)
	alias := filepath.Join(filepath.Dir(f.input.SourceProfile), "source-alias")
	if err := os.Symlink(f.input.SourceProfile, alias); err != nil {
		t.Fatal(err)
	}
	changed := f.input
	changed.SourceProfile = alias
	if _, err := Prepare(context.Background(), changed); err == nil {
		t.Fatal("selected profile alias accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Prepare(ctx, f.input); err == nil {
		t.Fatal("canceled preparation succeeded")
	}
	assertSources(t, f)
}
func TestJournalBindsEveryDigestAndDurablyRetainsInertProfile(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	j := p.Journal()
	ctx := context.Background()
	if err := j.Begin(ctx, strings.Repeat("f", 64), f.input.Envelope.SHA256, f.input.TypedPlanSHA256, strings.Repeat("b", 64)); err == nil {
		t.Fatal("foreign generation began")
	}
	begin(t, p, f.input)
	if err := j.Commit(ctx, f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong readback committed")
	}
	dataReady(t, p, f.input)
	if _, err := os.Lstat(filepath.Join(p.ProfileDirectory(), secrets.ValidationMarker)); err != nil {
		t.Fatal("UI commit silently activated copied backend")
	}
	finish(t, p, f.input)
	if status(t, p, f.input) != "committed" {
		t.Fatal("correct continuity receipt not durable")
	}
	assertSources(t, f)
}
func TestJournalInterruptedWritingAndIncompleteRollbackStayBlockedAcrossReload(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(fmt.Sprint(abort), func(t *testing.T) {
			f := fixture(t)
			p := prepare(t, f)
			begin(t, p, f.input)
			if abort {
				if err := p.Journal().Abort(context.Background(), f.input.Generation, false); err != nil {
					t.Fatal(err)
				}
			}
			loaded, err := LoadPrepared(context.Background(), f.input.Destination, p.ReceiptSHA256())
			if err != nil {
				t.Fatal(err)
			}
			if status(t, loaded, f.input) != "blocked" {
				t.Fatal("interrupted transaction resumed as fresh/committed")
			}
			if _, err := loaded.ContinuitySelection(); err == nil {
				t.Fatal("blocked copy exposed writable selected plan")
			}
			assertSources(t, f)
		})
	}
}
func TestJournalCompleteRollbackPermitsRetryWithoutDroppingAnySelection(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	if err := p.Journal().Abort(context.Background(), f.input.Generation, true); err != nil {
		t.Fatal(err)
	}
	if status(t, p, f.input) != "pending" {
		t.Fatal("complete rollback cannot retry")
	}
	s, err := p.ContinuitySelection()
	if err != nil || s.TypedPlanSHA256 != f.input.TypedPlanSHA256 {
		t.Fatal("rollback silently reduced selected plan")
	}
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	finish(t, p, f.input)
}

type ownerProbe struct {
	calls      int
	failAt     int
	generation string
}

func (o *ownerProbe) AssertExclusive(ctx context.Context, generation string) error {
	o.calls++
	if err := ctx.Err(); err != nil {
		return err
	}
	if generation != o.generation || o.calls == o.failAt {
		return errors.New("original owner remains active")
	}
	return nil
}
func TestNormalActivationHeldUntilContinuityAndExclusiveOwnerProof(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	owner := &ownerProbe{generation: f.input.Generation}
	if _, err := p.ActivateNormal(context.Background(), owner); err == nil {
		t.Fatal("uncommitted UI copy activated")
	}
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	if _, err := p.ActivateNormal(context.Background(), nil); err == nil {
		t.Fatal("missing original ownership lease accepted")
	}
	busy := &ownerProbe{generation: f.input.Generation, failAt: 1}
	if _, err := p.ActivateNormal(context.Background(), busy); err == nil {
		t.Fatal("live original jobs ownership accepted")
	}
	if _, err := os.Lstat(filepath.Join(p.ProfileDirectory(), secrets.ValidationMarker)); err != nil {
		t.Fatal("failed activation removed inert marker")
	}
	assertSources(t, f)
}
func TestNormalActivationRechecksOwnerAndRetainsMarkerOnLostLease(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	owner := &ownerProbe{generation: f.input.Generation, failAt: 2}
	if _, err := p.ActivateNormal(context.Background(), owner); err == nil {
		t.Fatal("lost original ownership still activated")
	}
	if owner.calls < 2 {
		t.Fatal("normal transition did not recheck held ownership")
	}
	if _, err := os.Lstat(filepath.Join(p.ProfileDirectory(), secrets.ValidationMarker)); err != nil {
		t.Fatal("lost lease removed marker")
	}
	assertSources(t, f)
}
func TestNormalActivationIsExplicitAndPreservesOriginalMarkerAndSettings(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	owner := &ownerProbe{generation: f.input.Generation}
	active, err := p.ActivateNormal(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if active == nil || active.ProfileDirectory() != p.ProfileDirectory() {
		t.Fatal("normal selection changed destination")
	}
	if err := active.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(p.ProfileDirectory(), secrets.ValidationMarker)); !os.IsNotExist(err) {
		t.Fatal("normal transition did not explicitly transfer validation marker")
	}
	if !bytes.Equal(mustRead(t, filepath.Join(p.ProfileDirectory(), MarkerHistory)), []byte(secrets.ValidationMarkerContents)) {
		t.Fatal("normal transition lost original inert-marker history")
	}
	if _, err := os.Lstat(filepath.Join(p.ProfileDirectory(), ActivationMarker)); err != nil {
		t.Fatal("normal profile lacks mandatory adopted-generation startup gate")
	}
	check, err := state.Open(context.Background(), filepath.Join(p.ProfileDirectory(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	value, readErr := settings.New(check).Get(context.Background(), "network_listener")
	closeErr := check.Close()
	if readErr != nil || closeErr != nil || !bytes.Equal(value, f.sourceSettings) {
		t.Fatal("normal activation overwrote original enabled settings")
	}
	assertSources(t, f)
}
func TestCommittedRestartDoesNotReimportOrDependOnOriginalSource(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	owner := &ownerProbe{generation: f.input.Generation}
	active, err := p.ActivateNormal(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if err = active.MarkReady(context.Background(), readyProbe{}); err != nil {
		t.Fatal(err)
	}
	commit(t, p, f.input)
	target, err := state.Open(context.Background(), filepath.Join(p.ProfileDirectory(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.New(target).Put(context.Background(), "qualification-user-setting", json.RawMessage(`{"changed":true}`)); err != nil {
		_ = target.Close()
		t.Fatal(err)
	}
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	for r := range f.sourceTrees {
		if err := os.Rename(r, r+"-unavailable"); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := LoadPrepared(context.Background(), f.input.Destination, p.ReceiptSHA256())
	if err != nil {
		t.Fatal("committed restart depended on old source or original target hashes")
	}
	if status(t, loaded, f.input) != "committed" {
		t.Fatal("restart forgot durable completed import")
	}
	selection, err := loaded.ContinuitySelection()
	if err != nil || selection.Generation != f.input.Generation {
		t.Fatal("committed source selection cannot be checked without rewriting")
	}
	again, err := state.Open(context.Background(), filepath.Join(loaded.ProfileDirectory(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	got, err := settings.New(again).Get(context.Background(), "qualification-user-setting")
	if err != nil || string(got) != `{"changed":true}` {
		t.Fatal("restart reset new user state")
	}
}
func TestJournalNeverPersistsRawLeaseOrEnvelopePayloadInPublicReceipt(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	rawLease := "synthetic-raw-unhashed-lease"
	if err := p.Journal().Begin(context.Background(), f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, rawLease); err == nil {
		t.Fatal("raw un-hashed lease accepted")
	}
	begin(t, p, f.input)
	entries, err := os.ReadDir(f.input.Destination)
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		raw := mustRead(t, filepath.Join(f.input.Destination, e.Name()))
		if bytes.Contains(raw, []byte(`"warm"`)) || bytes.Contains(raw, []byte("synthetic-sensitive-value")) || bytes.Contains(raw, []byte(rawLease)) {
			t.Fatal("public generation receipt contains selected payload/secret")
		}
	}
	assertSources(t, f)
}

func TestDataReadyPreventsRollbackAndPrematureFinalCommit(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	if status(t, p, f.input) != "data_ready" {
		t.Fatal("validated data was prematurely committed")
	}
	before := treeSHA(t, p.ProfileDirectory())
	for _, complete := range []bool{false, true} {
		if err := p.Journal().Abort(context.Background(), f.input.Generation, complete); err == nil {
			t.Fatal("DataReady allowed destructive rollback")
		}
	}
	if err := p.Journal().Commit(context.Background(), f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, f.input.TypedPlanSHA256); err == nil {
		t.Fatal("final commit accepted without actual child readiness")
	}
	if !sameTree(before, treeSHA(t, p.ProfileDirectory())) {
		t.Fatal("refused rollback changed copied state")
	}
	if err := p.Journal().Begin(context.Background(), f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, strings.Repeat("d", 64)); err != nil {
		t.Fatal(err)
	}
	if status(t, p, f.input) != "data_ready" {
		t.Fatal("fresh frame lease reset DataReady")
	}
	active, err := p.ActivateNormal(context.Background(), &ownerProbe{generation: f.input.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if err = active.MarkReady(context.Background(), readyProbe{fail: true}); err == nil {
		t.Fatal("failed actual peer proof accepted")
	}
	if err = p.Journal().Commit(context.Background(), f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, f.input.TypedPlanSHA256); err == nil {
		t.Fatal("failed child readiness still committed")
	}
	assertSources(t, f)
}
func TestDataReadyRestartRetainsNewDatabaseAndResumesActivationWithoutRecopy(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	if _, err := p.ActivateNormal(context.Background(), &ownerProbe{generation: f.input.Generation}); err != nil {
		t.Fatal(err)
	}
	target, err := state.Open(context.Background(), filepath.Join(p.ProfileDirectory(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err = settings.New(target).Put(context.Background(), "new-state-after-startup", json.RawMessage(`{"retain":true}`)); err != nil {
		t.Fatal(err)
	}
	if err = target.Close(); err != nil {
		t.Fatal(err)
	}
	before := fileSHA(t, filepath.Join(p.ProfileDirectory(), "otto.db"))
	loaded, err := LoadPrepared(context.Background(), f.input.Destination, p.ReceiptSHA256())
	if err != nil {
		t.Fatal(err)
	}
	if status(t, loaded, f.input) != "data_ready" {
		t.Fatal("interrupted activation lost durable data-ready phase")
	}
	begin(t, loaded, f.input)
	finish(t, loaded, f.input)
	if fileSHA(t, filepath.Join(p.ProfileDirectory(), "otto.db")) != before {
		t.Fatal("activation restart recopied old database")
	}
	assertSources(t, f)
}

func receiptDigest(in Inputs) string {
	raw := `{"version":1,"generation":"` + in.Generation + `","envelope_sha256":"` + in.Envelope.SHA256 + `","typed_plan_sha256":"` + in.TypedPlanSHA256 + `","target_store_id":"11111111-2222-4333-8444-555555555555"}`
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

func TestPreparePreservesExecutableFilesAndEmptyDirectories(t *testing.T) {
	f := fixture(t)
	script := filepath.Join(f.input.SourceProfile, "plugins", "fixture-helper")
	mustWrite(t, script, []byte("#!/bin/sh\nexit 0\n"))
	if err := os.Chmod(script, 0700); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(f.input.SourceProfile, "library", "empty-retained")
	if err := os.Mkdir(empty, 0700); err != nil {
		t.Fatal(err)
	}
	p := prepare(t, f)
	got, err := os.Stat(filepath.Join(p.ProfileDirectory(), "plugins", "fixture-helper"))
	if err != nil || got.Mode().Perm() != 0700 {
		t.Fatal("copied plugin lost executable permissions")
	}
	got, err = os.Stat(filepath.Join(p.ProfileDirectory(), "library", "empty-retained"))
	if err != nil || !got.IsDir() {
		t.Fatal("copied profile dropped empty directory")
	}
}
func TestDataReadyRejectsForgedTargetReceiptAndForeignStoreWithoutReset(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	j := p.Journal()
	ctx := context.Background()
	if err := j.DataReady(ctx, f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, f.input.TypedPlanSHA256, strings.Repeat("0", 64), "11111111-2222-4333-8444-555555555555"); err == nil {
		t.Fatal("forged target receipt accepted")
	}
	if status(t, p, f.input) != "writing" {
		t.Fatal("invalid receipt changed journal phase")
	}
	dataReady(t, p, f.input)
	if err := j.DataReady(ctx, f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, f.input.TypedPlanSHA256, receiptDigest(f.input), "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"); err == nil {
		t.Fatal("foreign actual datastore rebound durable import")
	}
	if status(t, p, f.input) != "data_ready" {
		t.Fatal("foreign store reset retained import")
	}
}
