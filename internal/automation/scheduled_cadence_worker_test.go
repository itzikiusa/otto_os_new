package automation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"otto/internal/cadence"
	"otto/internal/chronotime"
)

func seedSyntheticCadencePackage(t *testing.T, dir, pluginSlug, execName string, workerProtocol int, binBytes []byte, manifestSHAOverride string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(dir, execName)
	if err := os.WriteFile(binPath, binBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(binBytes)
	shaHex := hex.EncodeToString(sum[:])
	if manifestSHAOverride != "" {
		shaHex = manifestSHAOverride
	}
	manifest, err := json.Marshal(map[string]any{
		"schema":          1,
		"plugin":          pluginSlug,
		"version":         "v0.9.6-rc.6",
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"host_abi":        1,
		"worker_protocol": workerProtocol,
		"executable": map[string]any{
			"file":   execName,
			"sha256": shaHex,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "otto-plugin.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCadenceWorkerProtocolBoundedSpecAndFallback(t *testing.T) {
	from, err := chronotime.ParseRFC3339("2026-03-07T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Toggle disabled returns nil without touching filesystem.
	if got := NewToggledCadencePreviewer(false, t.TempDir(), time.Second); got != nil {
		t.Fatal("expected nil previewer when toggle is disabled")
	}
	if got := NewToggledCadencePreviewer(true, filepath.Join(t.TempDir(), "missing"), time.Second); got != nil {
		t.Fatal("expected nil previewer when versionDir is missing")
	}

	// 2. boundedCadenceSpec strips extra/secret keys before crossing the pipe.
	const secretMarker = "syn-pa-schedule-secret-never-crosses-pipe"
	var capturedFrame []byte
	previewer := NewProtocolCadencePreviewer(func(_ context.Context, frame []byte) ([]byte, error) {
		capturedFrame = append([]byte(nil), frame...)
		return []byte(`{"version":1,"output":{"value":["2026-03-07T07:30:00Z","2026-03-08T07:00:00Z"]}}`), nil
	})
	rawSpec := json.RawMessage(`{"cadence":"daily","at":"02:30","secret_token":"` + secretMarker + `","prompt":"never-send"}`)
	fires, err := previewer(context.Background(), rawSpec, "America/New_York", from, 2)
	if err != nil {
		t.Fatalf("expected protocol preview success, got %v", err)
	}
	if bytes.Contains(capturedFrame, []byte(secretMarker)) || bytes.Contains(capturedFrame, []byte("never-send")) {
		t.Fatalf("extra non-schedule fields leaked across worker pipe: %s", string(capturedFrame))
	}
	wantFires := []string{"2026-03-07T07:30:00+00:00", "2026-03-08T07:00:00+00:00"}
	if !reflect.DeepEqual(fires, wantFires) {
		t.Fatalf("unexpected fires: got=%v want=%v", fires, wantFires)
	}

	// 3. Reject nested objects/arrays or >4096-byte strings in allowed fields.
	if _, err := previewer(context.Background(), json.RawMessage(`{"cadence":"daily","at":{"nested":true}}`), "UTC", from, 2); err == nil {
		t.Fatal("expected nested object field in spec to decline cleanly")
	}
	oversized := `{"cadence":"cron","expr":"` + strings.Repeat("a", maxCadenceFieldBytes+1) + `"}`
	if _, err := previewer(context.Background(), json.RawMessage(oversized), "UTC", from, 2); err == nil {
		t.Fatal("expected oversized string field in spec to decline cleanly")
	}

	// 4. Reject bad protocol version, worker error, non-monotonic fires, oversized list, and out-of-range year.
	badReplies := []string{
		`{"version":2,"output":{"value":["2026-03-07T07:30:00Z"]}}`,
		`{"version":1,"error":"unsupported cadence timezone database"}`,
		`{"version":1,"output":{"value":["2026-03-07T07:30:00Z","2026-03-07T07:30:00Z"]}}`,
		`{"version":1,"output":{"value":["2026-03-07T07:30:00Z","2026-03-08T07:00:00Z","2026-03-09T06:30:00Z"]}}`,
		`{"version":1,"output":{"value":["2105-01-01T00:00:00Z"]}}`,
		`not-json`,
	}
	for _, reply := range badReplies {
		p := NewProtocolCadencePreviewer(func(context.Context, []byte) ([]byte, error) {
			return []byte(reply), nil
		})
		if got, err := p(context.Background(), json.RawMessage(`{"cadence":"daily","at":"02:30"}`), "America/New_York", from, 2); err == nil || got != nil {
			t.Fatalf("expected clean decline for reply %q, got fires=%v err=%v", reply, got, err)
		}
	}
	if got, err := NewProtocolCadencePreviewer(func(context.Context, []byte) ([]byte, error) {
		return nil, errors.New("boom")
	})(context.Background(), json.RawMessage(`{"cadence":"daily","at":"02:30"}`), "UTC", from, 2); err == nil || got != nil {
		t.Fatalf("expected error propagation for native fallback, got fires=%v err=%v", got, err)
	}

	// 5. Package verifier refuses SHA-256 mismatch, wrong slug, wrong worker_protocol, and symlinks.
	badSHA := t.TempDir()
	seedSyntheticCadencePackage(t, badSHA, "personal-agents", "worker-bin", 1, []byte("#!/bin/sh\nexit 0\n"), strings.Repeat("0", 64))
	if _, err := NewValidatedPackageCadencePreviewer(badSHA, time.Second)(context.Background(), json.RawMessage(`{"cadence":"interval","every_min":15}`), "UTC", from, 2); err == nil {
		t.Fatal("expected sha256 mismatch refusal")
	}

	wrongSlug := t.TempDir()
	seedSyntheticCadencePackage(t, wrongSlug, "api", "worker-bin", 1, []byte("#!/bin/sh\nexit 0\n"), "")
	if _, err := NewValidatedPackageCadencePreviewer(wrongSlug, time.Second)(context.Background(), json.RawMessage(`{"cadence":"interval","every_min":15}`), "UTC", from, 2); err == nil {
		t.Fatal("expected wrong plugin slug refusal")
	}

	wrongProto := t.TempDir()
	seedSyntheticCadencePackage(t, wrongProto, "personal-agents", "worker-bin", 2, []byte("#!/bin/sh\nexit 0\n"), "")
	if _, err := NewValidatedPackageCadencePreviewer(wrongProto, time.Second)(context.Background(), json.RawMessage(`{"cadence":"interval","every_min":15}`), "UTC", from, 2); err == nil {
		t.Fatal("expected wrong worker_protocol refusal")
	}

	symDir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "escape-bin")
	if err := os.WriteFile(outside, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("#!/bin/sh\nexit 0\n"))
	if err := os.Symlink(outside, filepath.Join(symDir, "worker-bin")); err != nil {
		t.Fatal(err)
	}
	manifest, _ := json.Marshal(map[string]any{
		"schema":          1,
		"plugin":          "personal-agents",
		"version":         "v0.9.6-rc.6",
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"host_abi":        1,
		"worker_protocol": 1,
		"executable":      map[string]any{"file": "worker-bin", "sha256": hex.EncodeToString(sum[:])},
	})
	if err := os.WriteFile(filepath.Join(symDir, "otto-plugin.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewValidatedPackageCadencePreviewer(symDir, time.Second)(context.Background(), json.RawMessage(`{"cadence":"interval","every_min":15}`), "UTC", from, 2); err == nil {
		t.Fatal("expected symlink executable refusal")
	}
}

func TestCadenceWorkerRealRC6BinaryParityDSTAndEmptyEnv(t *testing.T) {
	versionDir := os.Getenv("OTTO_TEST_PA_VERSION_DIR")
	if versionDir == "" {
		versionDir = "/tmp/otto-agy-wails-pa-queue/personal-148/generated/active/personal-agents/versions/v0.9.6-rc.6"
	}
	if _, err := os.Stat(filepath.Join(versionDir, "otto-plugin.json")); err != nil {
		t.Fatalf("pinned installed personal-agents v0.9.6-rc.6 package missing: %v", err)
	}

	previewer := NewValidatedPackageCadencePreviewer(versionDir, 3*time.Second)
	cases := []struct {
		name  string
		spec  string
		tz    string
		from  string
		limit int
	}{
		{"interval-utc", `{"cadence":"interval","every_min":15}`, "UTC", "2026-03-07T00:00:00Z", 5},
		{"daily-dst-spring-forward", `{"cadence":"daily","at":"02:30"}`, "America/New_York", "2026-03-07T00:00:00Z", 5},
		{"weekly-jerusalem", `{"cadence":"weekly","weekday":2,"at":"08:45"}`, "Asia/Jerusalem", "2026-03-20T00:00:00Z", 4},
		{"cron-weekdays-ny", `{"cadence":"cron","expr":"30 9 * * 1-5"}`, "America/New_York", "2026-03-06T12:00:00Z", 5},
		{"once-future", `{"cadence":"once","run_at":"2026-06-26T09:00:00Z"}`, "UTC", "2026-06-26T08:00:00Z", 5},
		{"once-spent-empty", `{"cadence":"once","run_at":"2026-06-26T09:00:00Z"}`, "UTC", "2026-06-26T09:00:01Z", 5},
	}
	for _, tc := range cases {
		from, err := chronotime.ParseRFC3339(tc.from)
		if err != nil {
			t.Fatalf("%s: parse from: %v", tc.name, err)
		}
		gotWorker, err := previewer(context.Background(), json.RawMessage(tc.spec), tc.tz, from, tc.limit)
		if err != nil {
			t.Fatalf("%s: real rc.6 worker preview failed: %v", tc.name, err)
		}
		wantNative := PreviewTaskFireTimes(json.RawMessage(tc.spec), cadence.TaskTZ(tc.tz), from, tc.limit)
		if gotWorker == nil {
			t.Fatalf("%s: worker returned nil slice instead of non-nil slice", tc.name)
		}
		if !reflect.DeepEqual(gotWorker, wantNative) {
			t.Fatalf("%s: worker/native parity mismatch:\nworker=%v\nnative=%v", tc.name, gotWorker, wantNative)
		}
	}

	// Verify child process executes with empty environment (cmd.Env = []string{}).
	t.Setenv("OTTO_TEST_PA_SECRET_ENV", "syn-pa-daemon-env-never-leaks")
	envProbeDir := t.TempDir()
	probeScript := []byte("#!/bin/sh\nif [ -n \"$OTTO_TEST_PA_SECRET_ENV\" ]; then\n  printf '{\"version\":1,\"error\":\"env leaked\"}\\n'\n  exit 0\nfi\nprintf '{\"version\":1,\"output\":{\"value\":[\"2026-03-07T07:30:00Z\"]}}\\n'\n")
	seedSyntheticCadencePackage(t, envProbeDir, "personal-agents", "probe-worker", 1, probeScript, "")
	from, _ := chronotime.ParseRFC3339("2026-03-07T00:00:00Z")
	got, err := NewValidatedPackageCadencePreviewer(envProbeDir, 2*time.Second)(context.Background(), json.RawMessage(`{"cadence":"daily","at":"02:30"}`), "America/New_York", from, 1)
	if err != nil {
		t.Fatalf("empty-env probe worker failed (secret env may have leaked): %v", err)
	}
	if !reflect.DeepEqual(got, []string{"2026-03-07T07:30:00+00:00"}) {
		t.Fatalf("unexpected empty-env probe output: %v", got)
	}
}
