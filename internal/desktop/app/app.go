// Package app composes the real development desktop with its own Go daemon.
// Installed launchd persistence is a separate lifecycle: this development mode
// cancels and joins only the daemon it started when its native shell exits.
package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"

	"otto/internal/spa"
)

type Daemon interface {
	Run(context.Context) error
	Ready() <-chan struct{}
	Address() string
}
type Shell interface {
	Run(context.Context, Boot) error
}
type Boot struct {
	Continuity   *ContinuityBoot
	Version      string
	APIOrigin    string
	AssetHandler http.Handler
	StateDir     string
	WindowState  *InstalledWindowState
	Telemetry    *TelemetryLifecycle
}
type Options struct {
	Continuity      *ContinuityBoot
	Version         string
	Daemon          Daemon
	Shell           Shell
	Assets          spa.AssetLoader
	StateDir        string
	NativeTelemetry bool
}

func exitedBeforeReady(err error) error {
	if err != nil {
		return err
	}
	return errors.New("owned daemon exited before readiness")
}
func ownedOrigin(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("owned daemon did not advertise a listener: %w", err)
	}
	ip := net.ParseIP(host)
	number, e := strconv.ParseUint(port, 10, 16)
	if ip == nil || !ip.IsLoopback() || e != nil || number == 0 {
		return "", errors.New("development-owned daemon must advertise its bound loopback address")
	}
	return (&url.URL{Scheme: "http", Host: address}).String(), nil
}

// Run is called on the process main thread. Daemon work runs independently;
// the native Shell.Run remains on that thread to satisfy AppKit ownership.
func Run(ctx context.Context, options Options) (observedRunErr error) {
	entryCtx, profileLease, profileOwner, entryErr := enterContinuityProfile(ctx, options.Continuity)
	if entryErr != nil {
		return entryErr
	}
	ctx = entryCtx
	defer func() { observedRunErr = finishContinuityProfile(profileLease, profileOwner, observedRunErr) }()

	if ctx == nil {
		return errors.New("desktop requires an owning context")
	}
	if options.Daemon == nil || options.Shell == nil {
		return errors.New("desktop requires its actual daemon and native shell")
	}
	if options.Assets == nil {
		return errors.New("desktop requires built UI assets")
	}
	if index, found := options.Assets("index.html"); !found || len(index) == 0 {
		return errors.New("desktop UI index.html is missing or empty")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	daemonCtx, cancelDaemon := context.WithCancel(ctx)
	defer cancelDaemon()
	daemonResult := make(chan error, 1)
	go func() { daemonResult <- options.Daemon.Run(daemonCtx) }()
	select {
	case err := <-daemonResult:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return exitedBeforeReady(err)
	case <-ctx.Done():
		cancelDaemon()
		<-daemonResult
		return ctx.Err()
	case <-options.Daemon.Ready():
	}
	stopBeforeShell := func(err error) error { cancelDaemon(); cleanup := <-daemonResult; return errors.Join(err, cleanup) }
	if err := ctx.Err(); err != nil {
		return stopBeforeShell(err)
	}
	origin, err := ownedOrigin(options.Daemon.Address())
	if err != nil {
		return stopBeforeShell(err)
	}
	pluginDataDir := ""
	if options.StateDir != "" {
		pluginDataDir = filepath.Dir(options.StateDir)
	}
	assets, err := spa.NewNativeWithFirstPartyPlugins(options.Assets, origin, spa.ResolveFirstPartyPluginDir(os.LookupEnv, pluginDataDir))
	if err != nil {
		return stopBeforeShell(err)
	}
	shellCtx, cancelShell := context.WithCancel(ctx)
	defer cancelShell()
	var telemetry *TelemetryLifecycle
	if options.NativeTelemetry {
		telemetryDaemon, ok := options.Daemon.(TelemetryDaemon)
		if !ok {
			return stopBeforeShell(errors.New("native telemetry requires the actual owned daemon bridge"))
		}
		telemetry, err = NewTelemetryLifecycle(shellCtx, telemetryDaemon)
		if err != nil {
			return stopBeforeShell(err)
		}
	}
	type outcome struct {
		err        error
		unexpected bool
	}
	completed := make(chan outcome, 1)
	var closing atomic.Bool
	go func() {
		err := <-daemonResult
		unexpected := !closing.Load() && ctx.Err() == nil
		if unexpected {
			if err == nil {
				err = errors.New("owned daemon exited while native shell was active")
			}
			cancelShell()
		}
		completed <- outcome{err: err, unexpected: unexpected}
	}()
	shellErr := options.Shell.Run(shellCtx, Boot{Version: options.Version, APIOrigin: origin, AssetHandler: assets, StateDir: options.StateDir, Telemetry: telemetry, Continuity: options.Continuity})
	var telemetryErr error
	if telemetry != nil {
		// Retain the owner until its registration really joins, including when
		// a prior cleanup attempt returned an unjoined diagnostic.
		telemetryErr = telemetry.Drain(context.Background())
		retainContinuityProfile(profileLease, telemetryErr)
	}
	closing.Store(true)
	cancelDaemon()
	result := <-completed
	joinedErr := observeDaemonJoined(options.Daemon.Address(), result.err)
	retainContinuityProfile(profileLease, joinedErr)
	result.err = errors.Join(result.err, joinedErr)
	if result.unexpected {
		if shellErr == context.Canceled {
			shellErr = nil
		}
		return errors.Join(result.err, shellErr, telemetryErr)
	}
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), result.err, shellErr, telemetryErr)
	}
	return errors.Join(shellErr, telemetryErr, result.err)
}
