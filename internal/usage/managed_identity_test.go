package usage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/settings"
	"otto/internal/usage/managedartifact"
)

type managedReplayTransport func(*http.Request) (*http.Response, error)

func (f managedReplayTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestManagedDefaultInstallCallsPinnedAcquireAndRejectsUnverifiedAsset(t *testing.T) {
	f := newAdoptionFailureFixture(t)
	var requests atomic.Int32
	client := &http.Client{Transport: managedReplayTransport(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		artifact, err := managedartifact.LatestStable(runtime.GOOS, runtime.GOARCH)
		if err != nil {
			t.Error("unsupported platform reached HTTP", err)
		}
		if r.Method != "GET" || r.URL.String() != artifact.URL {
			t.Error("default managed install bypassed exact official asset URL", r.Method, r.URL)
		}
		return &http.Response{StatusCode: 200, ContentLength: -1, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("unverified short asset; never execute")), Request: r}, nil
	})}
	f.engine.options.Installer = &InstallOptions{DownloadClient: client, Home: func() (string, error) { return t.TempDir(), nil }}
	path, err := f.engine.InstallClickHouse(context.Background())
	if err == nil || path != "" {
		t.Fatal("default installation accepted unverified downloaded bytes", path, err)
	}
	_, qualifiedErr := managedartifact.QualifiedRuntime(runtime.GOOS, runtime.GOARCH)
	if qualifiedErr == nil && requests.Load() != 1 {
		t.Fatal("default action did not call pinned Acquire with captured transport", requests.Load())
	}
	if qualifiedErr != nil && requests.Load() != 0 {
		t.Fatal("unqualified platform admitted artifact acquisition", requests.Load())
	}
	if !f.engine.Available() || f.engine.ClickHouse().bin != f.previous {
		t.Fatal("bad download changed previous runtime")
	}
	selected, e := f.engine.SelectedClickHouseArtifact(context.Background())
	if e != nil || selected != f.previous {
		t.Fatal("bad packed download became selected runtime", selected, e)
	}
	assertAdoptionSourcePreserved(t, f)
}

func smallManagedRuntime(t *testing.T) (string, managedartifact.RuntimeIdentity, []byte) {
	t.Helper()
	data := make([]byte, 32)
	binary.LittleEndian.PutUint32(data[0:4], 0xfeedfacf)
	binary.LittleEndian.PutUint32(data[4:8], 0x0100000c)
	binary.LittleEndian.PutUint32(data[12:16], 2)
	data = append(data, []byte("synthetic pure verifier payload; never executed")...)
	sum := sha256.Sum256(data)
	pin := managedartifact.RuntimeIdentity{Version: managedartifact.LatestStableVersion, OS: "darwin", Arch: "arm64", SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data))}
	path := filepath.Join(t.TempDir(), "clickhouse")
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0755); err != nil {
		t.Fatal(err)
	}
	return path, pin, data
}
func TestManagedRuntimePureVerificationChecksExactHashModeAndHeader(t *testing.T) {
	path, pin, data := smallManagedRuntime(t)
	if err := verifyAnalyticsRuntime(context.Background(), path, pin); err != nil {
		t.Fatal("exact owned runtime failed streaming verification", err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(path, data, 0755); err != nil {
		t.Fatal(err)
	}
	if err := verifyAnalyticsRuntime(context.Background(), path, pin); err == nil {
		t.Fatal("same-size changed runtime hash accepted")
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(path, data, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := verifyAnalyticsRuntime(context.Background(), path, pin); err == nil {
		t.Fatal("runtime mode drift accepted")
	}
	if err := os.Chmod(path, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "runtime-link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := verifyAnalyticsRuntime(context.Background(), link, pin); err == nil {
		t.Fatal("runtime symlink accepted")
	}
}
func TestManagedRestartRefusesChangedQualifiedRuntimeBeforeAnyStarter(t *testing.T) {
	_, store := hostSessions(t)
	repo := settings.New(store)
	state := NewSettingsManagedState(repo)
	root := t.TempDir()
	artifact, err := managedartifact.LatestStable("darwin", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	qualified, err := managedartifact.QualifiedRuntime("darwin", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "managed-artifacts", "clickhouse", artifact.Version, "darwin-arm64", "runtime", "clickhouse")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tampered managed runtime must never be executed"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0755); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "managed-analytics", "retained-clone")
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.ClickHousePath = &path
	selection := AnalyticsSelection{Binary: path, DataDir: data, RuntimeIdentity: qualified}
	if err := state.Commit(context.Background(), cfg, selection); err != nil {
		t.Fatal(err)
	}
	persisted, err := state.Load(context.Background())
	if err != nil || persisted.RuntimeIdentity != qualified {
		t.Fatal("qualified runtime identity was not durably bound", persisted, err)
	}
	var starts atomic.Int32
	start := adoptionStarterFunc(func(context.Context, string, string) (Process, string, error) {
		starts.Add(1)
		return &fixtureProcess{}, "http://synthetic-adoption.invalid", nil
	})
	engine := StartEngine(context.Background(), cfg, root, EngineOptions{ManagedState: state, Locate: func(*string) (string, error) { return path, nil }, ClickHouse: ClickHouseOptions{Starter: start, HTTP: &http.Client{Transport: actionTransportFixture{}}}})
	t.Cleanup(func() { _ = engine.Close() })
	wait, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := engine.WaitReady(wait); err == nil {
		t.Fatal("changed qualified runtime became available")
	}
	if starts.Load() != 0 {
		t.Fatal("managed boot invoked Starter before full runtime verification", starts.Load())
	}
	selected, e := engine.SelectedClickHouseArtifact(context.Background())
	if e == nil && selected == path {
		t.Fatal("changed runtime leaked into shared client selection")
	}
}
