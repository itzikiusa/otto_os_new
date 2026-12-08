package usage

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"otto/internal/usage/managedartifact"
)

// InstallClickHouse prepares the pinned runtime then adopts a separate analytics
// clone. The original runtime/data pair remains the rollback target on error.
func (e *Engine) InstallClickHouse(request context.Context) (string, error) {
	return e.installManaged(request, nil)
}

// InstallClickHouseWithState lets the normal host commit usage config and its
// private binary/data binding in the SAME settings transaction before selection.
func (e *Engine) InstallClickHouseWithState(request context.Context, state ManagedState) (string, error) {
	if state == nil {
		return "", errors.New("managed Install requires a captured state owner")
	}
	return e.installManaged(request, state)
}
func (e *Engine) prepareInstallRuntime(ctx context.Context) (string, error) {
	// Existing explicit host/test adapters remain injectable, but the production
	// nil-options path never uses shell, curl, PATH discovery or source binaries.
	if e.options.Installer != nil && e.options.Installer.Runner != nil {
		dir := filepath.Join(e.dir, "bin")
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return "", err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", errors.New("injected installer directory must be nonsymlink")
		}
		binary := filepath.Join(dir, "clickhouse")
		if _, err = os.Lstat(binary); err == nil {
			return "", errors.New("injected installer cannot overwrite an existing runtime")
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		output, err := e.options.Installer.Runner.Install(ctx, dir)
		if err != nil {
			return "", internal("run clickhouse installer: ", err)
		}
		if err = ctx.Err(); err != nil {
			return "", err
		}
		info, err = os.Lstat(binary)
		if err != nil || !info.Mode().IsRegular() {
			return "", internal("clickhouse install failed: "+strings.TrimSpace(string(output.Stderr)), err)
		}
		return binary, nil
	}
	if _, err := managedartifact.QualifiedRuntime(runtime.GOOS, runtime.GOARCH); err != nil {
		return "", err
	}
	var download managedartifact.Candidate
	var err error
	if e.options.Installer != nil && e.options.Installer.DownloadClient != nil {
		client := e.options.Installer.DownloadClient
		download, err = e.prepareManagedClickHouse(ctx, func(ctx context.Context, root string) (managedartifact.Candidate, error) {
			return managedartifact.Acquire(ctx, root, runtime.GOOS, runtime.GOARCH, client)
		})
	} else {
		download, err = e.PrepareLatestClickHouse(ctx)
	}
	if err != nil {
		return "", err
	}
	runtime, err := managedartifact.Materialize(ctx, filepath.Join(e.dir, "managed-artifacts"), download)
	if err != nil {
		return "", err
	}
	return runtime.Path, nil
}

type adoptionPrevious struct {
	config       Config
	binary, data string
	server       *ClickHouse
	writer       *legacyWriter
	lastError    error
}

func (e *Engine) installManaged(request context.Context, state ManagedState) (string, error) {
	ctx, finish, err := e.beginAction(request)
	if err != nil {
		return "", err
	}
	defer finish()
	e.install.Lock()
	defer e.install.Unlock()
	binary, err := e.prepareInstallRuntime(ctx)
	if err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	e.reinit.Lock()
	defer e.reinit.Unlock()
	e.mu.RLock()
	previous := adoptionPrevious{config: cloneConfig(e.config), binary: e.bin, server: e.ch, writer: e.writer, lastError: e.lastError}
	closed := e.closed || e.closing
	e.mu.RUnlock()
	if closed {
		return "", context.Canceled
	}
	if previous.binary == "" && previous.config.ClickHousePath != nil {
		previous.binary = *previous.config.ClickHousePath
	}
	if previous.server != nil {
		previous.data = previous.server.DataDir()
	} else {
		previous.data, err = e.analyticsDirectory(ctx, previous.binary)
		if err != nil {
			return "", err
		}
	}
	if state == nil {
		state = e.managedState
	}
	if state == nil {
		state = e.options.ManagedState
	}
	if state == nil {
		state = fileManagedState{root: e.dir}
	}
	config := cloneConfig(previous.config)
	config.Enabled = true
	config.ClickHousePath = &binary
	restore := func(cause error) (string, error) {
		rollbackErr := e.restoreInstall(previous)
		return "", errors.Join(cause, rollbackErr)
	}
	// Stop/join the source before snapshotting. Recorders see no writable server
	// during the transaction; journal-owned pending records remain recoverable.
	e.stopMaintenance()
	e.mu.Lock()
	e.ch = nil
	e.writer = nil
	e.mu.Unlock()
	if previous.writer != nil {
		previous.writer.stop(ctx)
	}
	if previous.server != nil {
		if err = closeInstallServer(previous.server); err != nil {
			return restore(err)
		}
	}
	if err = ctx.Err(); err != nil {
		return restore(err)
	}
	parent := filepath.Join(e.dir, "managed-analytics")
	if err = os.Mkdir(parent, 0700); err != nil && !os.IsExist(err) {
		return restore(err)
	}
	parentInfo, err := os.Lstat(parent)
	if err != nil {
		return restore(err)
	}
	if !parentInfo.IsDir() || parentInfo.Mode().Perm() != 0700 {
		return restore(errors.New("managed analytics parent must be private nonsymlink"))
	}
	var data string
	if _, statErr := os.Lstat(previous.data); statErr == nil {
		data, err = cloneAnalyticsState(ctx, previous.data, parent)
	} else if os.IsNotExist(statErr) && previous.server == nil {
		// A fresh install has no source analytics tree. Allocate an explicit empty
		// owned data directory; an existing source is ALWAYS really cloned.
		canonical, e2 := filepath.EvalSymlinks(parent)
		if e2 != nil {
			return restore(e2)
		}
		held, e2 := openCloneDirectory(parent)
		if e2 != nil {
			return restore(e2)
		}
		name, dir, e2 := newCloneDirectory(int(held.Fd()), canonical)
		if e2 == nil {
			data = filepath.Join(canonical, name)
			e2 = dir.Close()
		}
		_ = held.Close()
		err = e2
	} else {
		err = statErr
	}
	if err != nil {
		return restore(err)
	}
	candidate, err := e.startInstallServer(ctx, binary, data, config)
	if err != nil {
		return restore(err)
	}
	closeCandidate := func(cause error) (string, error) { return restore(errors.Join(cause, closeInstallServer(candidate))) }
	if err = ctx.Err(); err != nil {
		return closeCandidate(err)
	}
	selection := AnalyticsSelection{Binary: binary, DataDir: data}
	if e.options.Installer == nil || e.options.Installer.Runner == nil {
		selection.RuntimeIdentity, err = managedartifact.QualifiedRuntime(runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return closeCandidate(err)
		}
	}
	// Normal host commits both keys atomically. No selected artifact/config is
	// published before this transaction succeeds.
	if err = state.Commit(ctx, config, selection); err != nil {
		return closeCandidate(err)
	}
	e.publishInstallServer(candidate, config, binary, state, nil)
	e.installPathLink(binary)
	return binary, nil
}
func (e *Engine) startInstallServer(ctx context.Context, binary, data string, config Config) (*ClickHouse, error) {
	ch, err := StartClickHouse(ctx, binary, data, e.options.ClickHouse)
	if err != nil {
		return nil, err
	}
	for _, sql := range []string{SchemaSQL(config.RetentionDays), AddWorkrefColumnsSQL(), IngestionSchemaSQL(config.RetentionDays), PartsLifetimeSQL} {
		if err = ch.Exec(ctx, sql); err != nil {
			return nil, errors.Join(err, closeInstallServer(ch))
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, errors.Join(err, closeInstallServer(ch))
	}
	return ch, nil
}
func (e *Engine) restoreInstall(previous adoptionPrevious) error {
	e.mu.RLock()
	closing := e.closed || e.closing
	e.mu.RUnlock()
	var server *ClickHouse
	var err error
	if !closing && e.ctx.Err() == nil && previous.server != nil && previous.config.Enabled {
		// Caller cancellation cannot abandon rollback. This bounded work context
		// still relies on the Starter's positive original-owner return barrier.
		ctx, cancel := context.WithTimeout(e.ctx, 45*time.Second)
		server, err = e.startInstallServer(ctx, previous.binary, previous.data, previous.config)
		cancel()
	}
	e.publishInstallServer(server, previous.config, previous.binary, e.managedState, errors.Join(previous.lastError, err))
	return err
}
func (e *Engine) publishInstallServer(server *ClickHouse, config Config, binary string, state ManagedState, lastError error) {
	e.mu.Lock()
	e.config = cloneConfig(config)
	e.bin = binary
	e.ch = server
	e.writer = nil
	e.lastError = lastError
	if state != nil {
		e.managedState = state
	}
	if server != nil {
		writer := newLegacyWriter(server, &e.counters, e.raiseHeal, e.options.Writer, e.now)
		e.writer = writer
		server.SetWakeHook(func() { writer.poke(false); e.notifyWake() })
	}
	e.mu.Unlock()
	e.selectedArtifact.publish(binary, nil)
	if server != nil {
		e.startMaintenance(server, config.RetentionDays)
	}
}
func (e *Engine) installPathLink(binary string) {
	options := e.options.Installer
	home := os.UserHomeDir
	logger := slog.Default()
	if options != nil {
		if options.Home != nil {
			home = options.Home
		}
		if options.Logger != nil {
			logger = options.Logger
		}
	}
	root, err := home()
	if err != nil {
		return
	}
	local := filepath.Join(root, ".local", "bin")
	if err = os.MkdirAll(local, 0755); err != nil {
		return
	}
	link := filepath.Join(local, "clickhouse")
	if _, err = os.Lstat(link); err == nil {
		target, e2 := os.Readlink(link)
		if e2 != nil || target != binary {
			logger.Warn("usage: preserving existing PATH entry; clickhouse binary adopted by explicit path", "path", link)
		}
		return
	}
	if os.IsNotExist(err) {
		if err = os.Symlink(binary, link); err != nil {
			logger.Warn("usage: could not symlink clickhouse onto PATH", "error", err)
		}
	}
}

// No error kind, Alive bit or PID is authority to restart a competing server.
// Keep the original wrapper, borrowed directory and action on this stack until
// its explicit positive shutdown barrier completes, then propagate diagnostics.
func closeInstallServer(server *ClickHouse) error {
	if server == nil {
		return nil
	}
	var first error
	delay := 10 * time.Millisecond
	for {
		err := server.Close()
		if first == nil && err != nil {
			first = err
		}
		if server.ShutdownJoined() {
			if err != nil {
				return err
			}
			return first
		}
		time.Sleep(delay)
		delay = min(2*delay, time.Second)
	}
}
