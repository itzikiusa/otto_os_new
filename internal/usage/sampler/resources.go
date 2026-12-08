package sampler

import (
	"context"
	"errors"
	"otto/internal/processidentity"
	"path/filepath"
	"time"
)

// ProcessResourceSnapshot preserves existing native Process/Clock counter units.
// It is a readonly observation, not CPU normalization or ownership authorization.
// Consumers select only positively owned targets; no argv/signals are read here.
type ProcessResourceSnapshot struct {
	Identity   processidentity.Basic
	Process    Process
	Clock      Clock
	ClockValid bool
	ObservedAt time.Time
}
type resourceIdentityReader interface {
	InspectBasic(context.Context, processidentity.PID) (*processidentity.Basic, error)
}
type resourceNativeReader interface {
	ProcessForPID(processidentity.PID) (Process, error)
	Clock() (Clock, error)
	Coalition(processidentity.PID) (uint64, bool, error)
	LoadAverage() (float64, error)
}
type ProcessResources struct {
	identity resourceIdentityReader
	native   resourceNativeReader
	now      func() time.Time
}

func NewProcessResources(inspector *processidentity.Inspector) (*ProcessResources, error) {
	if inspector == nil {
		return nil, errors.New("process resources require identity inspector")
	}
	native, err := newNativeResourceReader()
	if err != nil {
		return nil, err
	}
	return newProcessResources(inspector, native, time.Now), nil
}
func newProcessResources(identity resourceIdentityReader, native resourceNativeReader, now func() time.Time) *ProcessResources {
	return &ProcessResources{identity: identity, native: native, now: now}
}
func resourceIdentityMatches(actual *processidentity.Basic, expected processidentity.Basic) bool {
	return actual != nil && expected.PID != 0 && actual.PID == expected.PID && !expected.Zombie && !actual.Zombie && actual.Birth == expected.Birth && expected.RealUID != nil && actual.RealUID != nil && *actual.RealUID == *expected.RealUID && expected.Executable != nil && actual.Executable != nil && filepath.IsAbs(*expected.Executable) && *actual.Executable == *expected.Executable
}
func ownedResourceIdentity(b processidentity.Basic) processidentity.Basic {
	out := b
	if b.RealUID != nil {
		u := *b.RealUID
		out.RealUID = &u
	}
	if b.Executable != nil {
		e := *b.Executable
		out.Executable = &e
	}
	return out
}
func (r *ProcessResources) checked(ctx context.Context, expected processidentity.Basic) (*processidentity.Basic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := r.identity.InspectBasic(ctx, expected.PID)
	if err != nil {
		return nil, err
	}
	if !resourceIdentityMatches(b, expected) {
		return nil, nil
	}
	return b, nil
}
func (r *ProcessResources) Snapshot(ctx context.Context, expected processidentity.Basic) (ProcessResourceSnapshot, bool, error) {
	empty := ProcessResourceSnapshot{}
	expected = ownedResourceIdentity(expected)
	before, err := r.checked(ctx, expected)
	if err != nil || before == nil {
		return empty, false, err
	}
	process, err := r.native.ProcessForPID(expected.PID)
	if err != nil || !process.Present {
		return empty, false, err
	}
	clock, clockErr := r.native.Clock()
	observed := r.now()
	after, err := r.checked(ctx, expected)
	if err != nil || after == nil {
		return empty, false, err
	}
	return ProcessResourceSnapshot{Identity: ownedResourceIdentity(*after), Process: process, Clock: clock, ClockValid: clockErr == nil && clock.TicksPerSecond > 0 && clock.TimebaseNumer > 0 && clock.TimebaseDenom > 0, ObservedAt: observed}, true, nil
}
func (r *ProcessResources) ResourceCoalition(ctx context.Context, expected processidentity.Basic) (uint64, bool, error) {
	expected = ownedResourceIdentity(expected)
	before, err := r.checked(ctx, expected)
	if err != nil || before == nil {
		return 0, false, err
	}
	id, present, err := r.native.Coalition(expected.PID)
	if err != nil {
		return 0, false, err
	}
	after, err := r.checked(ctx, expected)
	if err != nil || after == nil || !present || id == 0 {
		return 0, false, err
	}
	return id, true, nil
}
func (r *ProcessResources) LoadAverage(ctx context.Context) (float64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	v, err := r.native.LoadAverage()
	if e := ctx.Err(); e != nil {
		return 0, e
	}
	return v, err
}
