// Package hostreceipt is a dependency-neutral trusted-Go issuance boundary.
// It contains no Cocoa/WebKit, HTTP binding, PID-selected capture or JSON issuer.
// Go has no friend constructors: internal native code owns the issuer capability;
// its caller must first validate an actual live native host, never page metadata.
package hostreceipt

import (
	"context"
	"errors"
	"os"
	"otto/internal/processidentity"
	"path/filepath"
	"strings"
)

type Mode string

const (
	Development Mode = "development"
	Installed   Mode = "installed"
)

// NativeFacts are obtained only by the actual platform capture. They carry no
// selected PID. They are not a public wire DTO or a readiness/resource report.
type NativeFacts struct {
	Executable, Bundle string
	AppBundle          bool
}
type Issuer struct{ lifetime context.Context }

func NewIssuer(lifetime context.Context) *Issuer { return &Issuer{lifetime: lifetime} }

type Receipt struct {
	lifetime  context.Context
	inspector *processidentity.Inspector
	identity  processidentity.Basic
	mode      Mode
}

func owned(b processidentity.Basic) processidentity.Basic {
	if b.RealUID != nil {
		v := *b.RealUID
		b.RealUID = &v
	}
	if b.Executable != nil {
		v := *b.Executable
		b.Executable = &v
	}
	return b
}
func same(a, b processidentity.Basic) bool {
	return a.PID != 0 && a.PID == b.PID && a.Birth == b.Birth && !a.Zombie && !b.Zombie && a.RealUID != nil && b.RealUID != nil && *a.RealUID == *b.RealUID && a.Executable != nil && b.Executable != nil && *a.Executable == *b.Executable
}
func (i *Issuer) Issue(ctx context.Context, inspector *processidentity.Inspector, mode Mode, facts NativeFacts) (*Receipt, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if i == nil || i.lifetime == nil || i.lifetime.Err() != nil || inspector == nil || (mode != Development && mode != Installed) {
		return nil, errors.New("native host issuance requires actual inspector, owned lifetime and explicit mode")
	}
	before, e := inspector.InspectBasic(ctx, processidentity.PID(os.Getpid()))
	if e != nil {
		return nil, e
	}
	if before == nil || before.Zombie || before.RealUID == nil || *before.RealUID != uint32(os.Getuid()) || before.Executable == nil || !filepath.IsAbs(*before.Executable) {
		return nil, processidentity.ErrChanged
	}
	if facts.Executable != "" {
		a, e := filepath.EvalSymlinks(facts.Executable)
		if e != nil {
			return nil, e
		}
		b, e := filepath.EvalSymlinks(*before.Executable)
		if e != nil || a != b {
			return nil, processidentity.ErrChanged
		}
	}
	if mode == Installed {
		if !facts.AppBundle || !filepath.IsAbs(facts.Bundle) || !strings.HasSuffix(facts.Bundle, ".app") || facts.Executable == "" {
			return nil, errors.New("installed telemetry requires actual native application bundle")
		}
		bundle, e := filepath.EvalSymlinks(facts.Bundle)
		if e != nil {
			return nil, e
		}
		exe, e := filepath.EvalSymlinks(facts.Executable)
		if e != nil {
			return nil, e
		}
		if filepath.Dir(exe) != filepath.Join(bundle, "Contents", "MacOS") {
			return nil, errors.New("native executable is outside captured application bundle")
		}
	}
	after, e := inspector.InspectBasic(ctx, before.PID)
	if e != nil {
		return nil, e
	}
	if after == nil || !same(*before, *after) || i.lifetime.Err() != nil {
		return nil, processidentity.ErrChanged
	}
	return &Receipt{i.lifetime, inspector, owned(*after), mode}, nil
}
func (r *Receipt) Mode() Mode {
	if r == nil {
		return ""
	}
	return r.mode
}
func (r *Receipt) Identity(ctx context.Context, inspector *processidentity.Inspector) (processidentity.Basic, error) {
	if e := ctx.Err(); e != nil {
		return processidentity.Basic{}, e
	}
	if r == nil || r.lifetime == nil || r.lifetime.Err() != nil || inspector == nil || r.inspector != inspector {
		return processidentity.Basic{}, errors.New("native host receipt is revoked or belongs to another inspector")
	}
	b, e := inspector.InspectBasic(ctx, r.identity.PID)
	if e != nil {
		return processidentity.Basic{}, e
	}
	if b == nil || !same(*b, r.identity) || r.lifetime.Err() != nil {
		return processidentity.Basic{}, processidentity.ErrChanged
	}
	return owned(r.identity), nil
}
func (r *Receipt) Done() <-chan struct{} {
	if r == nil || r.lifetime == nil {
		c := make(chan struct{})
		close(c)
		return c
	}
	return r.lifetime.Done()
}
