package app

import (
	"context"
	"errors"
	"io"
	"otto/internal/adoption"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/ownedchild"
	"otto/internal/desktop/profilestore"
	"otto/internal/desktop/reservedendpoint"
	"otto/internal/processidentity"
	"otto/internal/spa"
	"path/filepath"
	"strconv"
	"strings"
)

// SelectedOwnedBoot transfers the NEW profile and original reserved listener to
// this outer application owner. CapturedOwner protects only the immutable copy;
// the original application and its separate profile/port remain independent.
// Profile acquisition happens first; if it fails, the caller still owns the
// endpoint. Successful acquisition consumes the endpoint through final cleanup.
// Committed restarts do not require or reacquire the historical capture owner.
type SelectedOwnedBoot struct {
	Version        string
	Prepared       *adoption.Prepared
	Profile        *profilestore.Profile
	CapturedOwner  *adoption.CapturedOwner
	Endpoint       *reservedendpoint.Lease
	Request        ownedchild.Start
	Assets         spa.AssetLoader
	StateDir       string
	Environment    []string
	Stdout, Stderr io.Writer
}
type SelectedOwnedShell interface {
	RunSelected(context.Context, SelectedOwnedBoot) error
}
type selectedOwnedNativeShell struct {
	run    func(context.Context, Boot, nativeRunCapabilities) error
	driver func(processidentity.Basic) (installedPeerDriver, error)
}

func NewSelectedOwnedNativeShell() (SelectedOwnedShell, error) {
	shell, err := NewNativeShell()
	if err != nil {
		return nil, err
	}
	common, ok := shell.(interface {
		run(context.Context, Boot, nativeRunCapabilities) error
	})
	if !ok {
		return nil, errors.New("shared selected native runner unavailable")
	}
	return &selectedOwnedNativeShell{run: common.run, driver: platformOwnedPeerDriver}, nil
}
func (s *selectedOwnedNativeShell) RunSelected(ctx context.Context, b SelectedOwnedBoot) (result error) {
	selected := &ContinuityBoot{Profile: b.Profile}
	ctx, lease, leaseOwner, err := enterContinuityProfile(ctx, selected)
	if err != nil {
		return err
	}
	var runtime *selectedOwnedRuntime
	var releaseCapture func() error
	// All fallback drains precede the ONE outer profile release. Never release
	// borrowed capture/listener descriptors while original borrowers are unjoined.
	defer func() {
		complete := true
		if runtime != nil {
			drain := runtime.Close(context.Background())
			complete = runtime.ShutdownComplete()
			result = errors.Join(result, drain)
			if !complete {
				retainContinuityProfile(lease, errors.New("selected original child retirement unproved"))
				retainedSelectedOwnedRuns.Store(runtime, runtime)
			}
		}
		if lease != nil && (lease.unproved.Load() || lease.started.Load() && !lease.retired.Load()) {
			complete = false
			if runtime != nil {
				retainedSelectedOwnedRuns.Store(runtime, runtime)
			}
		}
		result = finishContinuityProfile(lease, leaseOwner, result)
		if complete {
			if releaseCapture != nil {
				result = errors.Join(result, releaseCapture())
			}
			if b.Endpoint != nil {
				result = errors.Join(result, b.Endpoint.Close())
			}
		}
	}()
	if ctx == nil || s == nil || s.run == nil || s.driver == nil || b.Prepared == nil || b.Endpoint == nil || b.Assets == nil {
		return errors.New("selected native startup requires prepared generation, held profile, reserved listener and finished assets")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	selection, err := b.Prepared.ContinuitySelection()
	if err != nil {
		return err
	}
	if err := b.Profile.Validate(); err != nil {
		return err
	}
	identity, err := b.Profile.Identity()
	if err != nil {
		return err
	}
	if identity.Device != selection.ProfileIdentity.Device || identity.Inode != selection.ProfileIdentity.Inode || identity.UID != selection.OwnerUID {
		return errors.New("selected native profile identity differs from prepared generation")
	}
	phase, err := b.Prepared.Journal().Status(ctx, selection.Generation, selection.EnvelopeSHA256, selection.TypedPlanSHA256)
	if err != nil {
		return err
	}
	if phase != "pending" && phase != "data_ready" && phase != "committed" {
		return errors.New("selected native generation requires Recovery")
	}
	origin := b.Endpoint.Origin()
	if !strings.HasPrefix(origin, "http://127.0.0.1:") {
		return errors.New("selected listener is not original loopback endpoint")
	}
	// Reserve returns an exact loopback origin; the Start must name that very
	// original listening socket, never select a replacement port on child boot.
	portString := strings.TrimPrefix(origin, "http://127.0.0.1:")
	port, portErr := strconv.ParseUint(portString, 10, 16)
	if portErr != nil || port == 0 || b.Request.Port != uint32(port) || b.Request.DataDir != b.Prepared.ProfileDirectory() || b.Request.Adoption != nil {
		return errors.New("selected original child selectors differ from held prepared endpoint/profile")
	}
	if err := b.Request.Validate(); err != nil {
		return err
	}
	if phase != "committed" {
		if origin != selection.TargetAPIOrigin || b.CapturedOwner == nil {
			return errors.New("selected first activation requires matching copy owner and reserved endpoint")
		}
		if err := b.CapturedOwner.AssertPrepared(ctx, b.Prepared); err != nil {
			return err
		}
		releaseCapture, err = b.CapturedOwner.Retain(ctx, selection.Generation)
		if err != nil {
			return err
		}
	}
	handler, err := spa.NewNativeWithFirstPartyPlugins(b.Assets, origin, spa.ResolveFirstPartyPluginDir(lookupEnvFromSlice(b.Environment), b.Prepared.ProfileDirectory()))
	if err != nil {
		return err
	}
	coordinator, err := nativebridge.NewContinuityCoordinator(b.Prepared, b.Prepared.Journal())
	if err != nil {
		return err
	}
	selected.Coordinator = coordinator
	runtime = newSelectedOwnedRuntime(ctx, b, selection, origin, phase == "committed", s.driver)
	if err := coordinator.BindNormalOwner(runtime); err != nil {
		return err
	}
	stateDir := b.StateDir
	if stateDir == "" {
		stateDir = filepath.Join(b.Prepared.ProfileDirectory(), "desktop")
	}
	windowState := newSelectedOwnedWindowState(b.Prepared, b.Profile, selection, stateDir, phase == "committed")
	return s.run(runtime.ctx, Boot{Version: b.Version, APIOrigin: origin, AssetHandler: handler, StateDir: stateDir, WindowState: windowState, Continuity: selected}, nativeRunCapabilities{selected: runtime})
}

func lookupEnvFromSlice(env []string) func(string) (string, bool) {
	if len(env) == 0 {
		return nil
	}
	return func(key string) (string, bool) {
		prefix := key + "="
		for i := len(env) - 1; i >= 0; i-- {
			if strings.HasPrefix(env[i], prefix) {
				return strings.TrimPrefix(env[i], prefix), true
			}
		}
		return "", false
	}
}
