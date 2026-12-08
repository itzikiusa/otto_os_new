package adoption

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"otto/internal/secrets"
)

// The JSON wire selector deliberately compiles against today's Inputs. Today
// encoding/json silently drops it and Prepare ignores the selected overlay:
// these tests must fail on missing composition/rejection, not an undefined API.
// Proposed production field: SensitiveOverlay *SensitiveOverlaySelection.
type sensitiveOverlayCase struct {
	f          preparedFixture
	directory  string
	pin        PinnedFile
	manifest   map[string]any
	categories []string
	files      map[string]string
	modes      map[string]uint32
}

func sensitiveOverlayJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal(mustRead(t, path), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func sensitiveOverlayFixture(t *testing.T) sensitiveOverlayCase {
	t.Helper()
	f := fixture(t) // Existing real historical196 SQLite + encrypted fixture.
	base := sensitiveOverlayJSON(t, f.input.Manifest.Path)
	base["source"] = filepath.Join(filepath.Dir(f.input.SourceProfile), "original-profile-reference-only")
	// Capture provenance is private metadata, not plaintext/Keychain material.
	base["secret_source_generation"] = map[string]any{"format_version": 1, "files": map[string]any{
		"secrets.enc":  map[string]any{"device": 7, "inode": 8, "size": 96, "mtime_ns": 9, "ctime_ns": 10},
		"secrets.json": nil, "secrets.json.wiping": nil, "secrets.migrate-backup.enc": nil,
	}}
	f.input.Manifest = writeArtifact(t, f.input.Manifest.Path, base)
	metadata := sensitiveOverlayJSON(t, f.input.Metadata.Path)
	metadata["manifest_sha256"] = f.input.Manifest.SHA256
	f.input.Metadata = writeArtifact(t, f.input.Metadata.Path, metadata)
	for path := range f.sourceTrees {
		f.sourceTrees[path] = treeSHA(t, path)
	}
	// A legitimate separate sibling capture, outside the app workspace itself.
	directory := filepath.Join(filepath.Dir(f.input.SourceProfile), "separate-sensitive-capture")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	payloads := map[string]string{
		".claude/settings.local.json": `{"hooks":{},"permissions":{"additionalDirectories":["/outside-workspace/already-authorized"]}}`,
		".claude/hooks/on-start":      "#!/bin/sh\nexit 93\n",
		".mcp.json":                   `{"mcpServers":{}}`, "CLAUDE.md": "synthetic user instructions\n", "AGENTS.md": "synthetic agent instructions\n",
		"tls/key.pem": "SYNTHETIC-PRIVATE-TLS-KEY\n", "tls/cert.pem": "SYNTHETIC-CERT\n",
		"kube/config.yaml":                      "apiVersion: v1\nclusters: []\nusers: []\ncontexts: []\n",
		"provider-accounts/account-a/auth.json": `{"token":"SYNTHETIC-PROVIDER-AUTH"}`,
	}
	files, modes := map[string]string{}, map[string]uint32{}
	for name, payload := range payloads {
		path := filepath.Join(directory, filepath.FromSlash(name))
		mustWrite(t, path, []byte(payload))
		mode := uint32(0600)
		if name == ".claude/hooks/on-start" {
			mode = 0700
			if err := os.Chmod(path, os.FileMode(mode)); err != nil {
				t.Fatal(err)
			}
		}
		files[name], modes[name] = fileSHA(t, path), mode
	}
	if err := os.Mkdir(filepath.Join(directory, ".claude", "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(directory, validationMarker), []byte(secrets.ValidationMarkerContents))
	info, err := os.Lstat(f.input.SourceProfile)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	categories := []string{"kube", "profile-context", "provider-accounts", "tls"}
	manifest := map[string]any{
		"format_version": 2, "mode": "sensitive-snapshot", "validation_only": true, "ready_for_adoption": false,
		"source_generation_stable": true, "source": base["source"], "owner_uid": f.input.OwnerUID,
		"base_profile": f.input.SourceProfile, "base_profile_identity": map[string]any{"device": uint64(st.Dev), "inode": st.Ino},
		"base_manifest_sha256": f.input.Manifest.SHA256, "base_database_sha256": fileSHA(t, filepath.Join(f.input.SourceProfile, "otto.db")),
		"secret_source_generation": base["secret_source_generation"], "categories": categories,
		"captured_file_sha256": files, "captured_file_modes": modes,
		"captured_directory_modes": map[string]uint32{".": 0700, ".claude": 0700, ".claude/hooks": 0700, ".claude/empty": 0700, "tls": 0700, "kube": 0700, "provider-accounts": 0700, "provider-accounts/account-a": 0700},
	}
	pin := writeArtifact(t, filepath.Join(directory, "migration-manifest.json"), manifest)
	return sensitiveOverlayCase{f, directory, pin, manifest, categories, files, modes}
}

func (c *sensitiveOverlayCase) input(t *testing.T) Inputs {
	t.Helper()
	raw, err := json.Marshal(c.f.input)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err = json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	selection, err := json.Marshal(map[string]any{"Directory": c.directory, "Manifest": c.pin, "Categories": c.categories})
	if err != nil {
		t.Fatal(err)
	}
	wire["SensitiveOverlay"] = selection
	raw, err = json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	var in Inputs
	if err = json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	return in
}

func (c *sensitiveOverlayCase) repin(t *testing.T) {
	t.Helper()
	c.pin = writeArtifact(t, filepath.Join(c.directory, "migration-manifest.json"), c.manifest)
}

// Observe synthetic ownership/modes/bytes, without following malicious fixture
// symlinks. This helper neither reads installed state nor imposes a workspace
// boundary on the legitimate data/configuration carried inside the overlay.
func sensitiveOverlayObservation(t *testing.T, root string) map[string]string {
	t.Helper()
	result := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		st := info.Sys().(*syscall.Stat_t)
		value := fmt.Sprintf("%o/%d/%d/%d", info.Mode(), st.Uid, st.Ino, st.Nlink)
		if entry.Type()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			value += "/link:" + link
		} else if info.Mode().IsRegular() {
			value += "/sha:" + fileSHA(t, path)
		}
		result[filepath.ToSlash(rel)] = value
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSensitiveOverlayPrepareComposesAllAuthorizedCategoriesWithoutExecutingOrActivating(t *testing.T) {
	c := sensitiveOverlayFixture(t)
	before := sensitiveOverlayObservation(t, c.directory)
	in := c.input(t)
	p, err := Prepare(context.Background(), in)
	if err != nil {
		t.Fatal("authorized same-lineage private overlay rejected", err)
	}
	for name, expected := range c.files {
		path := filepath.Join(p.ProfileDirectory(), filepath.FromSlash(name))
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("selected sensitive overlay payload missing from prepared profile: %s", name)
		}
		if !info.Mode().IsRegular() || fileSHA(t, path) != expected || uint32(info.Mode().Perm()) != c.modes[name] {
			t.Fatal("selected payload bytes/type/mode changed", name)
		}
	}
	for _, name := range []string{".claude", ".claude/empty", "tls", "kube", "provider-accounts"} {
		info, err := os.Stat(filepath.Join(p.ProfileDirectory(), name))
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Fatal("private/empty selected directory lost", name)
		}
	}
	if fileSHA(t, filepath.Join(p.ProfileDirectory(), secrets.EncryptedFile)) != fileSHA(t, filepath.Join(in.SourceProfile, secrets.EncryptedFile)) {
		t.Fatal("base encrypted credential bytes changed")
	}
	for _, name := range []string{secrets.PlaintextFile, ActivationMarker, MarkerHistory} {
		if _, err := os.Lstat(filepath.Join(p.ProfileDirectory(), name)); !os.IsNotExist(err) {
			t.Fatal("preparation introduced plaintext or activation state", name)
		}
	}
	if string(mustRead(t, filepath.Join(p.ProfileDirectory(), validationMarker))) != secrets.ValidationMarkerContents {
		t.Fatal("inert base marker changed")
	}
	if p.journal.Phase != "prepared" || p.activation != nil {
		t.Fatal("composition activated the profile")
	}
	if p.receipt.Archive["sensitive-overlay.json"] != c.pin.SHA256 {
		t.Fatal("selected overlay provenance not archived and receipt-pinned")
	}
	if fileSHA(t, filepath.Join(in.Destination, "selection", "sensitive-overlay.json")) != c.pin.SHA256 {
		t.Fatal("archived overlay manifest changed")
	}
	loaded, err := LoadPrepared(context.Background(), in.Destination, p.ReceiptSHA256())
	if err != nil || loaded == nil {
		t.Fatal("composed receipt cannot be recovered", err)
	}
	begin(t, loaded, in)
	if err := loaded.Journal().Abort(context.Background(), in.Generation, true); err != nil {
		t.Fatal("overlay preparation broke ordinary rollback", err)
	}
	if loaded.journal.Phase != "prepared" {
		t.Fatal("rollback did not retain inactive prepared state")
	}
	if !reflect.DeepEqual(before, sensitiveOverlayObservation(t, c.directory)) {
		t.Fatal("overlay source changed during preparation/rollback")
	}
	assertSources(t, c.f)
}

func TestSensitiveOverlayPrepareRejectsWrongLineageAndUnqualifiedProofBeforePublication(t *testing.T) {
	cases := []struct {
		name   string
		change func(*testing.T, *sensitiveOverlayCase)
	}{
		{"old-format-no-lineage", func(t *testing.T, c *sensitiveOverlayCase) {
			c.manifest["format_version"] = 1
			delete(c.manifest, "base_manifest_sha256")
			c.repin(t)
		}},
		{"wrong-base-profile", func(t *testing.T, c *sensitiveOverlayCase) { c.manifest["base_profile"] = c.directory; c.repin(t) }},
		{"wrong-base-identity", func(t *testing.T, c *sensitiveOverlayCase) {
			c.manifest["base_profile_identity"] = map[string]any{"device": 1, "inode": 2}
			c.repin(t)
		}},
		{"wrong-base-manifest", func(t *testing.T, c *sensitiveOverlayCase) {
			c.manifest["base_manifest_sha256"] = strings.Repeat("0", 64)
			c.repin(t)
		}},
		{"wrong-base-database", func(t *testing.T, c *sensitiveOverlayCase) {
			c.manifest["base_database_sha256"] = strings.Repeat("0", 64)
			c.repin(t)
		}},
		{"different-original-source", func(t *testing.T, c *sensitiveOverlayCase) {
			c.manifest["source"] = "/different-original-profile"
			c.repin(t)
		}},
		{"different-secret-generation", func(t *testing.T, c *sensitiveOverlayCase) {
			c.manifest["secret_source_generation"] = map[string]any{"format_version": 1, "files": map[string]any{}}
			c.repin(t)
		}},
		{"missing-secret-generation", func(t *testing.T, c *sensitiveOverlayCase) {
			delete(c.manifest, "secret_source_generation")
			c.repin(t)
		}},
		{"wrong-declared-owner", func(t *testing.T, c *sensitiveOverlayCase) {
			c.manifest["owner_uid"] = c.f.input.OwnerUID + 1
			c.repin(t)
		}},
		{"validation-false", func(t *testing.T, c *sensitiveOverlayCase) { c.manifest["validation_only"] = false; c.repin(t) }},
		{"already-ready", func(t *testing.T, c *sensitiveOverlayCase) { c.manifest["ready_for_adoption"] = true; c.repin(t) }},
		{"unstable-generation", func(t *testing.T, c *sensitiveOverlayCase) {
			c.manifest["source_generation_stable"] = false
			c.repin(t)
		}},
		{"category-not-selected", func(t *testing.T, c *sensitiveOverlayCase) { c.categories = []string{"profile-context"} }},
		{"manifest-pin-mismatch", func(t *testing.T, c *sensitiveOverlayCase) { c.pin.SHA256 = strings.Repeat("0", 64) }},
		{"manifest-outside-overlay", func(t *testing.T, c *sensitiveOverlayCase) {
			c.pin = writeArtifact(t, filepath.Join(filepath.Dir(c.directory), "outside-overlay-manifest.json"), c.manifest)
		}},
		{"missing-marker", func(t *testing.T, c *sensitiveOverlayCase) {
			if err := os.Remove(filepath.Join(c.directory, validationMarker)); err != nil {
				t.Fatal(err)
			}
		}},
		{"wrong-marker", func(t *testing.T, c *sensitiveOverlayCase) {
			mustWrite(t, filepath.Join(c.directory, validationMarker), []byte("{}"))
		}},
		{"active-marker", func(t *testing.T, c *sensitiveOverlayCase) {
			mustWrite(t, filepath.Join(c.directory, ActivationMarker), []byte("active"))
		}},
		{"partial-marker", func(t *testing.T, c *sensitiveOverlayCase) {
			mustWrite(t, filepath.Join(c.directory, "FAILED_VALIDATION_ONLY"), []byte("partial"))
		}},
		{"unlisted-plaintext-store", func(t *testing.T, c *sensitiveOverlayCase) {
			mustWrite(t, filepath.Join(c.directory, secrets.PlaintextFile), []byte(`{"unexpected":"SYNTHETIC"}`))
		}},
		{"unlisted-runtime-partial", func(t *testing.T, c *sensitiveOverlayCase) {
			mustWrite(t, filepath.Join(c.directory, "tls", "unfinished.partial"), []byte("partial"))
		}},
		{"wrong-captured-sha", func(t *testing.T, c *sensitiveOverlayCase) {
			c.files["tls/key.pem"] = strings.Repeat("0", 64)
			c.repin(t)
		}},
		{"missing-payload", func(t *testing.T, c *sensitiveOverlayCase) {
			if err := os.Remove(filepath.Join(c.directory, "tls/key.pem")); err != nil {
				t.Fatal(err)
			}
		}},
		{"payload-escape", func(t *testing.T, c *sensitiveOverlayCase) {
			c.files["../outside"] = strings.Repeat("0", 64)
			c.modes["../outside"] = 0600
			c.repin(t)
		}},
		{"payload-mode-mismatch", func(t *testing.T, c *sensitiveOverlayCase) { c.modes["tls/key.pem"] = 0700; c.repin(t) }},
		{"world-readable-payload", func(t *testing.T, c *sensitiveOverlayCase) {
			if err := os.Chmod(filepath.Join(c.directory, "tls/key.pem"), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"world-readable-directory", func(t *testing.T, c *sensitiveOverlayCase) {
			if err := os.Chmod(filepath.Join(c.directory, "tls"), 0755); err != nil {
				t.Fatal(err)
			}
		}},
		{"leaf-symlink", func(t *testing.T, c *sensitiveOverlayCase) {
			path := filepath.Join(c.directory, "tls/key.pem")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(c.f.input.SourceProfile, secrets.EncryptedFile), path); err != nil {
				t.Fatal(err)
			}
		}},
		{"hardlinked-payload", func(t *testing.T, c *sensitiveOverlayCase) {
			if err := os.Link(filepath.Join(c.directory, "tls/key.pem"), filepath.Join(filepath.Dir(c.directory), "second-link")); err != nil {
				t.Fatal(err)
			}
		}},
		{"conflicting-base-file", func(t *testing.T, c *sensitiveOverlayCase) {
			mustWrite(t, filepath.Join(c.f.input.SourceProfile, ".mcp.json"), []byte("existing independent base config"))
			c.f.sourceTrees[c.f.input.SourceProfile] = treeSHA(t, c.f.input.SourceProfile)
		}},
		{"symlink-overlay-root", func(t *testing.T, c *sensitiveOverlayCase) {
			link := c.directory + "-link"
			if err := os.Symlink(c.directory, link); err != nil {
				t.Fatal(err)
			}
			c.directory = link
		}},
		{"noncanonical-overlay-root", func(t *testing.T, c *sensitiveOverlayCase) { c.directory += "/." }},
		{"source-overlap", func(t *testing.T, c *sensitiveOverlayCase) { c.directory = c.f.input.SourceProfile }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			c := sensitiveOverlayFixture(t)
			test.change(t, &c)
			before := sensitiveOverlayObservation(t, c.directory)
			_, err := Prepare(context.Background(), c.input(t))
			if err == nil {
				t.Error("selected invalid sensitive overlay was ignored or admitted")
			}
			if _, err := os.Lstat(c.f.input.Destination); !os.IsNotExist(err) {
				t.Error("invalid overlay published a new generation")
			}
			if !reflect.DeepEqual(before, sensitiveOverlayObservation(t, c.directory)) {
				t.Error("rejected overlay source changed")
			}
			assertSources(t, c.f)
		})
	}
}
