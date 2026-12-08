package ownedchild

import (
	"context"
	"errors"
	"os"
	"otto/internal/processidentity"
	"sync/atomic"
)

// StartupClaim is metadata, not permission. Only an actual inherited control
// capability plus matching durable qualified adoption state admits first boot.
type StartupClaim struct {
	Version          uint32        `json:"version"`
	Generation       string        `json:"generation"`
	PreparedSHA256   string        `json:"prepared_sha256"`
	ActivationID     string        `json:"activation_id"`
	ProfileDirectory string        `json:"profile_directory"`
	Device           uint64        `json:"device"`
	Inode            uint64        `json:"inode"`
	OwnerUID         uint32        `json:"owner_uid"`
	TargetAPIOrigin  string        `json:"target_api_origin"`
	Issuer           StartupIssuer `json:"issuer"`
}

type inheritedControl struct {
	*pipeControl
	closed atomic.Bool
}

func (c *inheritedControl) Close() error { c.closed.Store(true); return c.pipeControl.Close() }

type startupAuthorityKey struct{}

// ControlAuthority cannot be minted from a page/JSON/context callback. Serve
// creates it only for the actual FD3/4 wrapper; EOF invalidates its lifetime.
type ControlAuthority struct {
	ctx       context.Context
	control   *inheritedControl
	request   Start
	parent    processidentity.Basic
	inspector *processidentity.Inspector
}

func StartupAuthority(ctx context.Context) (*ControlAuthority, error) {
	if ctx == nil {
		return nil, errors.New("original inherited startup authority required")
	}
	a, _ := ctx.Value(startupAuthorityKey{}).(*ControlAuthority)
	if a == nil || a.request.Adoption == nil {
		return nil, errors.New("first activation requires original inherited control")
	}
	if err := a.Validate(ctx, *a.request.Adoption); err != nil {
		return nil, err
	}
	return a, nil
}
func (a *ControlAuthority) DataDirectory() string {
	if a == nil {
		return ""
	}
	return a.request.DataDir
}
func (a *ControlAuthority) Validate(ctx context.Context, claim StartupClaim) error {
	if a == nil || ctx == nil || a.ctx == nil || a.control == nil || a.inspector == nil || a.request.Adoption == nil {
		return errors.New("invalid original startup control capability")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := a.ctx.Err(); err != nil {
		return err
	}
	if a.control.closed.Load() || *a.request.Adoption != claim || processidentity.PID(os.Getppid()) != a.parent.PID {
		return errors.New("startup control owner or selection changed")
	}
	// Request.Desktop is not an anchor: the same JSON sender can replace it.
	// This binding was issued by the ORIGINAL Activation and is independently
	// checked against its persisted qualified journal by AdmitOwnedStartup.
	issuer := claim.Issuer
	if !ValidStartupIssuer(issuer) || uint32(a.parent.PID) != issuer.PID || a.parent.Birth.Seconds != issuer.BirthSeconds || a.parent.Birth.Fraction != issuer.BirthFraction || issuer.UID != claim.OwnerUID {
		return errors.New("startup parent is not original activation issuer")
	}
	current, err := a.inspector.InspectBasic(ctx, a.parent.PID)
	if err != nil {
		return err
	}
	if current == nil || current.Zombie || current.Birth != a.parent.Birth || current.RealUID == nil || *current.RealUID != claim.OwnerUID || current.Executable == nil {
		return errors.New("original startup parent incarnation ended")
	}
	actual, err := CaptureArtifact(ctx, *current.Executable)
	if err != nil {
		return err
	}
	selected, e := os.Stat(a.request.Desktop.Path)
	if e != nil {
		return e
	}
	present, e := os.Stat(actual.Path)
	if e != nil {
		return e
	}
	issuedImage, e := os.Stat(issuer.Executable.Path)
	if e != nil {
		return e
	}
	if !os.SameFile(issuedImage, present) || actual.SHA256 != issuer.Executable.SHA256 || !os.SameFile(selected, present) || actual.SHA256 != a.request.Desktop.SHA256 {
		return errors.New("startup parent differs from selected finished desktop")
	}
	return nil
}
func bindStartupAuthority(ctx context.Context, control *inheritedControl, request Start) (context.Context, error) {
	if control == nil || request.Adoption == nil {
		return ctx, errors.New("first startup has no original inherited control")
	}
	inspector, err := processidentity.NewInspector()
	if err != nil {
		return ctx, err
	}
	parent, err := inspector.InspectBasic(ctx, processidentity.PID(os.Getppid()))
	if err != nil {
		return ctx, err
	}
	if parent == nil {
		return ctx, errors.New("original startup parent unavailable")
	}
	claim := *request.Adoption
	request.Adoption = &claim
	a := &ControlAuthority{ctx: ctx, control: control, request: request, parent: *parent, inspector: inspector}
	if err := a.Validate(ctx, claim); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, startupAuthorityKey{}, a), nil
}
