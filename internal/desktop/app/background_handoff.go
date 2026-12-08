package app

import (
	"context"
	"errors"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

type primaryBackgroundAdopter interface {
	AdoptPrimaryBackground(context.Context, bridge.EventTarget, nativebridge.PrimaryBackgroundOwner) (bool, error)
}

// The callback belongs to this one owner. No mutable global logger/observer is
// needed to capture initial or later document-retry diagnostics in tests.
type diagnosticBackgroundOwner struct {
	nativebridge.PrimaryBackgroundOwner
	report func(error)
}

func (o diagnosticBackgroundOwner) ReportBackgroundError(err error) { o.report(err) }

func handoffPrimaryBackground(ctx context.Context, host primaryBackgroundAdopter, target bridge.EventTarget, owner nativebridge.PrimaryBackgroundOwner, diagnostic func(error)) error {
	retained := owner
	if diagnostic != nil {
		retained = diagnosticBackgroundOwner{PrimaryBackgroundOwner: owner, report: diagnostic}
	}
	accepted, err := host.AdoptPrimaryBackground(ctx, target, retained)
	if !accepted {
		// The contract guarantees this worker never entered Bind/Watch. Join
		// synchronously, independent of a canceled caller, without AppKit work.
		return errors.Join(err, owner.Close(context.Background()))
	}
	// Host owns an accepted worker on every error path. In particular, a
	// canceled parent must not turn caller cleanup into a second close owner.
	if ctx.Err() != nil {
		return errors.Join(err, ctx.Err())
	}
	if errors.Is(err, bridge.ErrUnauthorized) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if err != nil && diagnostic != nil {
		diagnostic(err)
	}
	return nil
}
