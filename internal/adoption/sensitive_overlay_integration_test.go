package adoption

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"otto/internal/secrets"
)

type actualSensitiveProducerOutput struct {
	Base            string         `json:"base"`
	OtherBase       string         `json:"other_base"`
	Overlay         string         `json:"overlay"`
	Categories      []string       `json:"categories"`
	BaseReport      map[string]any `json:"base_report"`
	OtherBaseReport map[string]any `json:"other_base_report"`
	OverlayReport   map[string]any `json:"overlay_report"`
}

// Bind only hashes and selected locations to the independently produced base.
// Schema/ledger/authority/credential assertions come from the existing genuine
// historical196 fixture and must agree with the actual producer's SQLite output.
// No format2 overlay proof map is authored or rewritten by this Go test.
func actualSensitiveProducerInput(t *testing.T, f preparedFixture, base, destination string) Inputs {
	t.Helper()
	manifest := sensitiveOverlayJSON(t, filepath.Join(base, "migration-manifest.json"))
	database, ok := manifest["database"].(map[string]any)
	if !ok || manifest["validation_only"] != true || manifest["ready_for_adoption"] != false || database["sqlx_schema_version"] != float64(196) || database["integrity"] != "ok" {
		t.Fatal("actual synthetic base lost historical196/inactive integrity")
	}
	if database["sha256"] != fileSHA(t, filepath.Join(base, "otto.db")) {
		t.Fatal("actual base DB differs from its producer report")
	}
	in := f.input
	in.SourceProfile, in.Destination = base, destination
	in.Manifest = PinnedFile{Path: filepath.Join(base, "migration-manifest.json"), SHA256: fileSHA(t, filepath.Join(base, "migration-manifest.json"))}
	metadata := sensitiveOverlayJSON(t, f.input.Metadata.Path)
	metadata["manifest_sha256"], metadata["database_sha256"] = in.Manifest.SHA256, database["sha256"]
	in.Metadata = writeArtifact(t, filepath.Join(filepath.Dir(f.input.Metadata.Path), filepath.Base(base)+"-"+filepath.Base(filepath.Dir(base))+"-actual-metadata.json"), metadata)
	credentials := sensitiveOverlayJSON(t, f.input.Credentials.Path)
	credentials["database_sha256"], credentials["encrypted_sha256"] = database["sha256"], fileSHA(t, filepath.Join(base, secrets.EncryptedFile))
	in.Credentials = writeArtifact(t, filepath.Join(filepath.Dir(f.input.Credentials.Path), filepath.Base(filepath.Dir(base))+"-actual-credentials.json"), credentials)
	return in
}

func TestSensitiveOverlayActualPythonProducerPrepareLoadCustodyAndWrongLineage(t *testing.T) {
	python, driver, producer := os.Getenv("OTTO_TEST_SENSITIVE_PYTHON"), os.Getenv("OTTO_TEST_SENSITIVE_DRIVER"), os.Getenv("OTTO_TEST_SENSITIVE_PRODUCER")
	producerSHA := os.Getenv("OTTO_TEST_SENSITIVE_PRODUCER_SHA256")
	packageDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Clean(filepath.Join(packageDirectory, "..", ".."))
	if python == "" {
		python, err = exec.LookPath("python3")
		if err != nil {
			t.Fatal("Python3 is required for the real producer integration", err)
		}
	}
	if !filepath.IsAbs(python) {
		python, err = filepath.Abs(python)
		if err != nil {
			t.Fatal(err)
		}
	}
	if driver == "" {
		driver = filepath.Join(project, "scripts", "sensitive_overlay_fixture.py")
	}
	if producer == "" {
		producer = filepath.Join(project, "scripts", "migrate_profile.py")
	}
	if producerSHA == "" {
		producerSHA = fileSHA(t, producer)
	}
	if !filepath.IsAbs(python) || !filepath.IsAbs(driver) || !filepath.IsAbs(producer) || !digestPattern.MatchString(producerSHA) {
		t.Fatal("actual repository Python producer/driver/interpreter must resolve; no skipped integration")
	}
	if fileSHA(t, producer) != producerSHA {
		t.Fatal("actual selected producer changed")
	}
	// The owned Go runner may place TMPDIR inside a repository. Private copy
	// fixtures deliberately remain outside every repo, retaining the producer's
	// real repository prohibition rather than weakening it for the test.
	external, err := os.MkdirTemp("/tmp", "otto-sensitive-integration-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(external); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("TMPDIR", external)
	f := fixture(t) // Shared genuine source196 fixture + real synthetic encrypted Seal.
	root := filepath.Dir(f.input.SourceProfile)
	mustWrite(t, filepath.Join(root, "SYNTHETIC_OVERLAY_INTEGRATION_ONLY"), []byte("otto-sensitive-overlay-synthetic-integration-v1\n"))
	payloads := map[string]string{
		".claude/settings.local.json": `{"hooks":{},"permissions":{"additionalDirectories":["/outside-workspace/already-authorized"]}}`,
		".claude/hooks/on-start":      "#!/bin/sh\nexit 93\n",
		".mcp.json":                   `{"mcpServers":{}}`, "CLAUDE.md": "synthetic instructions\n", "AGENTS.md": "synthetic agent guidance\n",
		"tls/key.pem": "SYNTHETIC-PRIVATE-KEY\n", "tls/cert.pem": "SYNTHETIC-CERT\n",
		"kube/config.yaml":                      "apiVersion: v1\nclusters: []\nusers: []\ncontexts: []\n",
		"provider-accounts/account-a/auth.json": `{"token":"SYNTHETIC-PROVIDER-AUTH"}`,
	}
	for name, value := range payloads {
		mustWrite(t, filepath.Join(f.input.SourceProfile, filepath.FromSlash(name)), []byte(value))
	}
	if err := os.Chmod(filepath.Join(f.input.SourceProfile, ".claude/hooks/on-start"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(f.input.SourceProfile, ".claude/empty"), 0700); err != nil {
		t.Fatal(err)
	}
	logOwnedSyntheticSQLiteMetadata(t, "original-before-python", f.input.SourceProfile)
	beforeOriginal, err := snapshot(context.Background(), f.input.SourceProfile, f.input.OwnerUID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]string{"fixture_root": root, "producer": producer, "producer_sha256": producerSHA})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, python, "-B", driver)
	command.Stdin = bytes.NewReader(raw)
	var output, diagnostic bytes.Buffer
	command.Stdout, command.Stderr = &output, &diagnostic
	command.WaitDelay = 2 * time.Second
	if err := command.Run(); err != nil {
		t.Fatal("actual synthetic producer child failed or did not join", err, diagnostic.String())
	}
	if command.ProcessState == nil || !command.ProcessState.Exited() || !command.ProcessState.Success() {
		t.Fatal("actual producer child lacks joined successful exit")
	}
	t.Logf("actual Python producer child pid=%d exit=%d joined=true", command.ProcessState.Pid(), command.ProcessState.ExitCode())
	var captured actualSensitiveProducerOutput
	if err := json.Unmarshal(output.Bytes(), &captured); err != nil {
		t.Fatal(err)
	}
	if captured.Base != filepath.Join(root, "producer-base/profile") || captured.OtherBase != filepath.Join(root, "producer-other-base/profile") || captured.Overlay != filepath.Join(root, "producer-sensitive/profile") {
		t.Fatal("producer returned a path outside its exact synthetic destinations")
	}
	for _, report := range []map[string]any{captured.BaseReport, captured.OtherBaseReport, captured.OverlayReport} {
		if report["validation_only"] != true || report["ready_for_adoption"] != false || report["keychain_access_performed"] != false || report["plugin_execution_enabled"] != false || report["outbound_connections_enabled"] != false || report["schedulers_enabled"] != false || report["resume_enabled"] != false || report["session_adoption_enabled"] != false {
			t.Fatal("real producer report changed inert/no-Keychain contract")
		}
	}
	if captured.OverlayReport["format_version"] != float64(2) {
		t.Fatal("actual producer did not emit the new qualified format")
	}
	in := actualSensitiveProducerInput(t, f, captured.Base, filepath.Join(root, "composed-target"))
	in.SensitiveOverlay = &SensitiveOverlaySelection{Directory: captured.Overlay, Manifest: PinnedFile{Path: filepath.Join(captured.Overlay, "migration-manifest.json"), SHA256: fileSHA(t, filepath.Join(captured.Overlay, "migration-manifest.json"))}, Categories: captured.Categories}
	before := map[string]map[string]string{}
	for index, path := range []string{f.input.SourceProfile, captured.Base, captured.OtherBase, captured.Overlay, f.input.NativeDirectory} {
		label := []string{"original-after-python", "base-after-python", "other-base-after-python", "overlay-after-python", "native-after-python"}[index]
		logOwnedSyntheticSQLiteMetadata(t, label, path)
		before[path], err = snapshot(context.Background(), path, in.OwnerUID)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(beforeOriginal, before[f.input.SourceProfile]) {
		t.Fatal("actual producer changed its synthetic original")
	}
	p, err := Prepare(context.Background(), in)
	if err != nil {
		t.Fatal("actual Python overlay did not compose with actual Python base", err)
	}
	for name, expected := range payloads {
		path := filepath.Join(p.ProfileDirectory(), filepath.FromSlash(name))
		if string(mustRead(t, path)) != expected {
			t.Fatal("actual producer/consumer payload differs", name)
		}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0600)
		if name == ".claude/hooks/on-start" {
			mode = 0700
		}
		if !info.Mode().IsRegular() || info.Mode().Perm() != mode {
			t.Fatal("actual producer/consumer private mode differs", name)
		}
	}
	if info, err := os.Stat(filepath.Join(p.ProfileDirectory(), ".claude/empty")); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("actual producer empty private directory lost")
	}
	for _, name := range []string{"otto.db", secrets.EncryptedFile} {
		if fileSHA(t, filepath.Join(p.ProfileDirectory(), name)) != fileSHA(t, filepath.Join(captured.Base, name)) {
			t.Fatal("actual base bytes changed", name)
		}
	}
	if fileSHA(t, filepath.Join(p.ProfileDirectory(), validationMarker)) != fileSHA(t, filepath.Join(captured.Base, validationMarker)) {
		t.Fatal("actual base inert marker replaced")
	}
	for _, name := range []string{ActivationMarker, MarkerHistory, secrets.PlaintextFile} {
		if _, err := os.Lstat(filepath.Join(p.ProfileDirectory(), name)); !os.IsNotExist(err) {
			t.Fatal("composition introduced activation/plaintext", name)
		}
	}
	if p.receipt.Version != 2 || len(p.receipt.Archive) != 7 || p.receipt.Archive["sensitive-overlay.json"] != in.SensitiveOverlay.Manifest.SHA256 || p.journal.Phase != "prepared" || p.activation != nil {
		t.Fatal("actual composed receipt lost provenance/inactivity")
	}
	loaded, err := LoadPrepared(context.Background(), in.Destination, p.ReceiptSHA256())
	if err != nil {
		t.Fatal("actual composed target cannot recover", err)
	}
	owner, err := loaded.AcquireCapturedOwner(context.Background())
	if err != nil {
		t.Fatal("actual composed target lost private capture custody", err)
	}
	defer owner.Close()
	if err := owner.AssertPrepared(context.Background(), loaded); err != nil {
		t.Fatal(err)
	}
	release, err := owner.Retain(context.Background(), in.Generation)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := owner.Close(); err == nil {
		t.Fatal("capture owner closed while synthetic borrower retained it")
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal("capture custody did not release/join", err)
	}

	// The second base comes from another real producer invocation, not a
	// handcrafted format2 map. Prove its base-only qualifications first, then
	// reject replaying the first base's actual selected overlay against it.
	wrong := actualSensitiveProducerInput(t, f, captured.OtherBase, filepath.Join(root, "wrong-lineage-target"))
	control := wrong
	control.Destination = filepath.Join(root, "other-base-only-control")
	legacy, err := Prepare(context.Background(), control)
	if err != nil {
		t.Fatal("other real base's legacy control is invalid", err)
	}
	if legacy.receipt.Version != 1 || len(legacy.receipt.Archive) != 6 || legacy.journal.Phase != "prepared" || legacy.activation != nil {
		t.Fatal("nil-selector real producer base lost its exact legacy inactive contract")
	}
	wrong.SensitiveOverlay = in.SensitiveOverlay
	if _, err := Prepare(context.Background(), wrong); err == nil {
		t.Fatal("actual producer overlay admitted against a different actual base lineage")
	}
	if _, err := os.Lstat(wrong.Destination); !os.IsNotExist(err) {
		t.Fatal("wrong actual lineage published a destination")
	}
	for _, pin := range []PinnedFile{f.input.Manifest, f.input.Metadata, f.input.Credentials, f.input.NativeManifest, f.input.Envelope, f.input.Authority, in.Manifest, in.Metadata, in.Credentials, wrong.Manifest, wrong.Metadata, wrong.Credentials, in.SensitiveOverlay.Manifest} {
		if fileSHA(t, pin.Path) != pin.SHA256 {
			t.Fatal("producer/consumer flow changed a pinned input proof")
		}
	}
	for path, expected := range before {
		if err := verifySnapshot(context.Background(), path, expected, in.OwnerUID); err != nil {
			t.Fatal("actual producer/consumer/custody flow changed an input capture", err)
		}
	}
}

// Metadata only for this test's explicitly owned synthetic tree. Opening raw
// bytes avoids the SQLite connection whose lifecycle is under investigation.
func logOwnedSyntheticSQLiteMetadata(t *testing.T, label, directory string) {
	t.Helper()
	database := filepath.Join(directory, "otto.db")
	file, err := os.Open(database)
	if os.IsNotExist(err) {
		t.Logf("synthetic tree=%s sqlite=absent", label)
		return
	}
	if err != nil {
		t.Fatal("owned synthetic header observation failed", err)
	}
	var header [20]byte
	n, readErr := file.ReadAt(header[:], 0)
	closeErr := file.Close()
	if readErr != nil || closeErr != nil || n != len(header) {
		t.Fatal("owned synthetic header observation incomplete", readErr, closeErr)
	}
	t.Logf("synthetic tree=%s sqlite-write-version=%d sqlite-read-version=%d", label, header[18], header[19])
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		info, err := os.Lstat(database + suffix)
		if os.IsNotExist(err) {
			t.Logf("synthetic tree=%s sidecar=%s absent", label, suffix)
			continue
		}
		if err != nil {
			t.Fatal("owned synthetic sidecar metadata observation failed", err)
		}
		t.Logf("synthetic tree=%s sidecar=%s exists size=%d mode=%v", label, suffix, info.Size(), info.Mode())
	}
}
