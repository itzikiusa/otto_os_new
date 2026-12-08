package usage

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"otto/internal/settings"
	"otto/internal/usage/managedartifact"
)

// Alive deliberately reports false even before join. Only ShutdownJoined is
// this fake original owner's explicit native/group/readers/observer barrier.
type dispositionProcess struct {
	joined     atomic.Bool
	calls      atomic.Int32
	entered    chan struct{}
	release    chan struct{}
	once       sync.Once
	finalError error
}

func newDispositionProcess() *dispositionProcess {
	return &dispositionProcess{entered: make(chan struct{}), release: make(chan struct{})}
}
func (p *dispositionProcess) PID() int             { return 424242 }
func (p *dispositionProcess) Alive() bool          { return false }
func (p *dispositionProcess) ShutdownJoined() bool { return p.joined.Load() }
func (p *dispositionProcess) Stop(context.Context) error {
	call := p.calls.Add(1)
	p.once.Do(func() { close(p.entered) })
	if p.joined.Load() {
		return p.finalError
	}
	if call == 1 {
		return errors.New("synthetic original owner join still unproved")
	}
	<-p.release
	p.joined.Store(true)
	return p.finalError
}
func TestManagedInstallJoinedOldCloseErrorRestoresPreviousPair(t *testing.T) {
	f := newAdoptionFailureFixture(t)
	p := newDispositionProcess()
	p.joined.Store(true)
	p.finalError = errors.New("synthetic scratch cleanup failed after positive original join")
	f.engine.ch.child = p
	var restored, newStarted atomic.Int32
	f.engine.options.ClickHouse.Starter = adoptionStarterFunc(func(ctx context.Context, binary, data string) (Process, string, error) {
		if binary == f.previous {
			restored.Add(1)
			if data != f.data {
				t.Error("old runtime restored on wrong data")
			}
		} else {
			newStarted.Add(1)
		}
		return &fixtureProcess{}, "http://synthetic-adoption.invalid", nil
	})
	binary, err := f.engine.InstallClickHouse(context.Background())
	if err == nil || binary != "" {
		t.Error("joined cleanup diagnostic was lost", binary, err)
	}
	if restored.Load() != 1 || newStarted.Load() != 0 || !f.engine.Available() || f.engine.ClickHouse().bin != f.previous {
		t.Error("positively joined old-close error left previous pair offline", restored.Load(), newStarted.Load())
	}
	assertAdoptionSourcePreserved(t, f)
}
func TestClickHouseCloseRetainsAndRetriesOriginalUnjoinedOwner(t *testing.T) {
	f := newAdoptionFailureFixture(t)
	ch := f.engine.ch
	p := newDispositionProcess()
	ch.child = p
	if err := ch.Close(); err == nil {
		t.Fatal("unproved original close reported success")
	}
	ch.mu.Lock()
	retained := ch.child == p
	ch.mu.Unlock()
	if !retained {
		t.Error("ClickHouse discarded original unjoined process")
	}
	close(p.release)
	_ = ch.Close()
	if p.calls.Load() != 2 || !p.ShutdownJoined() {
		t.Error("retry did not stop/join same original process", p.calls.Load(), p.ShutdownJoined())
	}
	proof, ok := any(ch).(interface{ ShutdownJoined() bool })
	if !ok || !proof.ShutdownJoined() {
		t.Error("ClickHouse did not expose positive complete original shutdown disposition")
	}
}
func TestManagedInstallUnknownCandidateCloseNeverRestartsOldBeforePositiveJoin(t *testing.T) {
	for _, failure := range []string{"commit", "schema"} {
		t.Run(failure, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newAdoptionFailureFixture(t)
				p := newDispositionProcess()
				var oldRestarts atomic.Int32
				// Ensure fake owner is positively released before fixture Engine.Close,
				// regardless of an assertion. No real child/PID/controller exists.
				var release sync.Once
				t.Cleanup(func() { release.Do(func() { close(p.release) }); _ = p.Stop(context.Background()) })
				f.engine.options.ClickHouse.Starter = adoptionStarterFunc(func(ctx context.Context, binary, data string) (Process, string, error) {
					if binary == f.previous {
						if !p.ShutdownJoined() {
							t.Error("old server restarted while candidate original owner was unjoined")
						}
						oldRestarts.Add(1)
						return &fixtureProcess{}, "http://previous.invalid", nil
					}
					return p, "http://candidate.invalid", nil
				})
				f.engine.options.ClickHouse.HTTP = &http.Client{Transport: managedReplayTransport(func(r *http.Request) (*http.Response, error) {
					code := 200
					if failure == "schema" && r.URL.Host == "candidate.invalid" {
						code = 500
					}
					return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(&emptyDispositionReader{}), Request: r}, nil
				})}
				_, store := hostSessions(t)
				state := NewSettingsManagedState(settings.New(store))
				if failure == "commit" {
					if err := store.WithWrite(context.Background(), func(tx *sql.Tx) error {
						_, e := tx.Exec("CREATE TRIGGER reject_disposition_binding BEFORE INSERT ON settings WHEN NEW.key='usage_managed_selection' BEGIN SELECT RAISE(ABORT, 'synthetic binding failure'); END")
						return e
					}); err != nil {
						t.Fatal(err)
					}
				}
				done := make(chan error, 1)
				go func() { _, err := f.engine.InstallClickHouseWithState(context.Background(), state); done <- err }()
				<-p.entered
				synctest.Wait()
				if oldRestarts.Load() != 0 {
					t.Error("rollback was authorized by Alive=false/error rather than original positive join", oldRestarts.Load())
				}
				release.Do(func() { close(p.release) })
				synctest.Wait()
				if err := <-done; err == nil {
					t.Error("candidate failure/close diagnostic lost")
				}
				assertAdoptionSourcePreserved(t, f)
			})
		})
	}
}

type emptyDispositionReader struct{}

func (*emptyDispositionReader) Read([]byte) (int, error) { return 0, io.EOF }

func TestManagedExplicitMissingRuntimeCannotUseDefaultUnmanagedDiscovery(t *testing.T) {
	_, store := hostSessions(t)
	state := NewSettingsManagedState(settings.New(store))
	root := t.TempDir()
	ownedPATH, home := t.TempDir(), t.TempDir()
	t.Setenv("PATH", ownedPATH)
	t.Setenv("HOME", home)
	// PATH has no `which`, so default Locate cannot launch that helper. Its
	// normal HOME/installed-binary fallback still has an owned regular candidate.
	fallback := filepath.Join(home, "clickhouse")
	if err := os.WriteFile(fallback, []byte("owned fallback, never execute"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedPATH, "clickhouse"), []byte("owned fake PATH candidate, never execute"), 0700); err != nil {
		t.Fatal(err)
	}
	pin, err := managedartifact.QualifiedRuntime("darwin", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(root, "managed-artifacts", "clickhouse", pin.Version, "darwin-arm64", "runtime", "clickhouse")
	if err := os.MkdirAll(filepath.Dir(missing), 0700); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "managed-analytics", "kept-clone")
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.ClickHousePath = &missing
	if err := state.Commit(context.Background(), cfg, AnalyticsSelection{Binary: missing, DataDir: data, RuntimeIdentity: pin}); err != nil {
		t.Fatal(err)
	}
	var starts atomic.Int32
	start := adoptionStarterFunc(func(context.Context, string, string) (Process, string, error) {
		starts.Add(1)
		return &fixtureProcess{}, "http://synthetic-adoption.invalid", nil
	})
	// Locate deliberately NIL: exercise the ACTUAL default LocateClickHouse.
	engine := StartEngine(context.Background(), cfg, root, EngineOptions{ManagedState: state, ClickHouse: ClickHouseOptions{Starter: start, HTTP: &http.Client{Transport: actionTransportFixture{}}}})
	t.Cleanup(func() { _ = engine.Close() })
	wait, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := engine.WaitReady(wait); err == nil {
		t.Error("missing explicit managed runtime silently used unmanaged fallback")
	}
	if starts.Load() != 0 {
		t.Error("default fallback started on legacy data despite explicit managed binding", starts.Load())
	}
	if binary, e := engine.SelectedClickHouseArtifact(context.Background()); e == nil {
		t.Error("unmanaged fallback leaked into managed shared selection", binary)
	}
}
func TestManagedAbsoluteLinkPreservesSymlinkThenParentTraversal(t *testing.T) {
	source, parent := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(source, "sub", "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "table.sql"), []byte("lexical trap metadata"), 0600); err != nil {
		t.Fatal(err)
	}
	actual := filepath.Join(source, "sub", "table.sql")
	if err := os.WriteFile(actual, []byte("actual symlink-parent metadata"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sub/nested", filepath.Join(source, "shortcut")); err != nil {
		t.Fatal(err)
	}
	// Do NOT filepath.Join this string: preserving raw '..' is the regression.
	if err := os.Symlink(source+"/shortcut/../table.sql", filepath.Join(source, "metadata-link")); err != nil {
		t.Fatal(err)
	}
	clone, err := cloneAnalyticsState(context.Background(), source, parent)
	if err != nil {
		t.Fatal(err)
	}
	target, err := filepath.EvalSymlinks(filepath.Join(clone, "metadata-link"))
	if err != nil {
		t.Fatal(err)
	}
	if target != filepath.Join(clone, "sub", "table.sql") {
		t.Error("absolute link suffix cleaned before symlink expansion", target)
	}
	raw, err := os.ReadFile(filepath.Join(clone, "metadata-link"))
	if err != nil || string(raw) != "actual symlink-parent metadata" {
		t.Error("clone bound metadata link to lexical trap", string(raw), err)
	}
	if err := os.WriteFile(filepath.Join(clone, "metadata-link"), []byte("candidate rewrite"), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(actual)
	if err != nil || string(raw) != "actual symlink-parent metadata" {
		t.Error("candidate mutated original metadata", err)
	}
}
