package browser

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

const MaxPresentationBegins = 4096

var ErrPresentationCapacity = errors.New("native browser presentation registry capacity reached")

// A backend's original joined resolver validates its owning Transport before
// this key is used. Labels, routes and page-provided metadata are not owners.
type presentationKey struct {
	document  bridge.EventTarget
	requestID string
}

type joinedCallerResolver interface {
	WithNativeCallerJoined(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error
}

func (b *Backend) BrowserSurfaceBegin(ctx context.Context, caller bridge.Caller, args bridge.BrowserSurfaceBeginArgs) (bridge.BrowserSurfaceBeginReceipt, error) {
	empty := bridge.BrowserSurfaceBeginReceipt{}
	if err := b.ready(ctx); err != nil {
		return empty, err
	}
	if len(args.RequestID) < 1 || len(args.RequestID) > bridge.MaxBrowserSurfaceRequestIDBytes {
		return empty, bridge.ErrArguments
	}
	resolver, ok := b.options.Resolver.(joinedCallerResolver)
	if !ok {
		return empty, nativebridge.ErrPlatform
	}
	var receipt bridge.BrowserSurfaceBeginReceipt
	err := resolver.WithNativeCallerJoined(ctx, caller, func(nativebridge.NativeView) error {
		if err := b.ready(ctx); err != nil {
			return err
		}
		if !caller.Valid() {
			return bridge.ErrUnauthorized
		}
		b.presentationMu.Lock()
		defer b.presentationMu.Unlock()
		if b.closed.Load() {
			return bridge.ErrUnavailable
		}
		if !caller.Valid() {
			return bridge.ErrUnauthorized
		}
		key := presentationKey{document: caller.NativeTarget(), requestID: args.RequestID}
		if existing, ok := b.presentations[key]; ok {
			receipt = existing.begin
			return nil
		}
		// Reserve and allocate under one lock. Never evict an original receipt
		// to make a new request fit, including after its document retires.
		if len(b.presentations) >= MaxPresentationBegins {
			return ErrPresentationCapacity
		}
		var token [32]byte
		if _, err := rand.Read(token[:]); err != nil {
			return fmt.Errorf("create native browser presentation lifetime: %w", err)
		}
		receipt = bridge.BrowserSurfaceBeginReceipt{RequestID: args.RequestID, Lifetime: base64.RawURLEncoding.EncodeToString(token[:]), State: "parked", Epoch: nil}
		if b.presentations == nil {
			b.presentations = make(map[presentationKey]*presentationRecord)
		}
		record := &presentationRecord{begin: receipt, owner: caller, state: "parked", native: make(map[chan struct{}]struct{}), evals: make(map[*surfaceDataOperation]struct{})}
		b.presentations[key] = record
		if b.surfaces.lifetimes == nil {
			b.surfaces.lifetimes = make(map[string]*presentationRecord)
		}
		b.surfaces.lifetimes[receipt.Lifetime] = record
		return nil
	})
	if err != nil {
		return empty, err
	}
	if err := b.ready(ctx); err != nil {
		return empty, err
	}
	return receipt, nil
}

var _ bridge.BrowserPresentationService = (*Backend)(nil)
