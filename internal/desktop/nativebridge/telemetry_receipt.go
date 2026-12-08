package nativebridge

import (
	"context"
	"errors"
	"os"
	"otto/internal/desktop/bridge"
	"otto/internal/hostreceipt"
	"otto/internal/processidentity"
	"path/filepath"
)

// Aliases retain the native capture API while collector imports only neutral receipt.
type TelemetryHostMode = hostreceipt.Mode
type TelemetryHostReceipt = hostreceipt.Receipt

const (
	TelemetryDevelopment = hostreceipt.Development
	TelemetryInstalled   = hostreceipt.Installed
)

type nativeTelemetryFacts struct {
	executable, bundle string
	appBundle          bool
}

func (h *Host) telemetryLive() bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return !h.closed && h.ctx.Err() == nil && len(h.views) > 0
}
func telemetryIdentityEqual(a, b processidentity.Basic) bool {
	return a.PID != 0 && a.PID == b.PID && a.Birth == b.Birth && !a.Zombie && !b.Zombie && a.RealUID != nil && b.RealUID != nil && *a.RealUID == *b.RealUID && a.Executable != nil && b.Executable != nil && *a.Executable == *b.Executable
}
func (h *Host) CaptureTelemetryHost(ctx context.Context, inspector *processidentity.Inspector, mode TelemetryHostMode) (*TelemetryHostReceipt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if inspector == nil || (mode != TelemetryDevelopment && mode != TelemetryInstalled) {
		return nil, errors.New("telemetry capture requires actual inspector and explicit host mode")
	}
	if !h.telemetryLive() {
		return nil, bridge.ErrUnauthorized
	}
	h.mu.RLock()
	var target bridge.EventTarget
	for _, v := range h.views {
		if v.label == "main" {
			target = v.target
			break
		}
	}
	driver := h.driver
	h.mu.RUnlock()
	platform, ok := driver.(interface {
		captureTelemetry(context.Context, bridge.EventTarget) (nativeTelemetryFacts, error)
	})
	if !ok || target.ViewID == 0 {
		return nil, ErrPlatform
	}
	before, e := inspector.InspectBasic(ctx, processidentity.PID(os.Getpid()))
	if e != nil {
		return nil, e
	}
	if before == nil || before.Zombie || before.RealUID == nil || *before.RealUID != uint32(os.Getuid()) || before.Executable == nil || !filepath.IsAbs(*before.Executable) {
		return nil, processidentity.ErrChanged
	}
	facts, e := platform.captureTelemetry(ctx, target)
	if e != nil {
		return nil, e
	}
	if !h.telemetryLive() {
		return nil, bridge.ErrUnauthorized
	}
	receipt, e := hostreceipt.NewIssuer(h.ctx).Issue(ctx, inspector, mode, hostreceipt.NativeFacts{Executable: facts.executable, Bundle: facts.bundle, AppBundle: facts.appBundle})
	if e != nil {
		return nil, e
	}
	after, e := receipt.Identity(ctx, inspector)
	if e != nil {
		return nil, e
	}
	if !telemetryIdentityEqual(*before, after) || !h.telemetryLive() {
		return nil, processidentity.ErrChanged
	}
	return receipt, nil
}
