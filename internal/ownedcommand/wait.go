// Package ownedcommand contains the unreaped-child ownership fence shared by
// native tools. It never discovers a process by name or reconstructs an owner.
package ownedcommand

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

type OwnershipError struct{ Err error }

func (e OwnershipError) Error() string           { return "owned child ownership unproved: " + e.Err.Error() }
func (e OwnershipError) Unwrap() error           { return e.Err }
func (e OwnershipError) UnprovedChildOwnership() {}

type unproved interface{ UnprovedChildOwnership() }

func Signal(probe, signal func() error) error {
	if probe == nil || signal == nil {
		return OwnershipError{errors.New("required owned-child observation unavailable")}
	}
	if err := probe(); err != nil {
		return OwnershipError{err}
	}
	if err := signal(); err != nil {
		var existing unproved
		if errors.As(err, &existing) {
			return err
		}
		return OwnershipError{err}
	}
	return nil
}

// Retire fences group and direct-child signals independently; an absent group
// cannot authorize skipping its original child's cleanup.
func Retire(probe, group, direct func() error) error {
	if group == nil || direct == nil {
		return OwnershipError{errors.New("required owned-child cleanup unavailable")}
	}
	return Signal(probe, func() error {
		groupErr := group()
		if errors.Is(groupErr, syscall.ESRCH) {
			groupErr = nil
		}
		directErr := Signal(probe, func() error {
			e := direct()
			if errors.Is(e, syscall.ESRCH) || errors.Is(e, os.ErrProcessDone) {
				return nil
			}
			return e
		})
		return errors.Join(groupErr, directErr)
	})
}
func StopObservedGroup(observe func() (bool, error), quiescent func() (bool, error), retire func() error) error {
	exited, err := observe()
	if err != nil {
		return OwnershipError{err}
	}
	if exited {
		quiet, err := quiescent()
		if err != nil {
			return OwnershipError{err}
		}
		if quiet {
			return nil
		}
	}
	return retire()
}

// Wait is the sole-reaper protocol. Observation must be WNOWAIT|WNOHANG; a
// failed cleanup fence never reaches the caller's Wait callback.
func Wait(ctx context.Context, observe func() (bool, error), stop, wait func() error) error {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	stopped := false
	retire := func() error {
		if err := stop(); err != nil {
			return OwnershipError{errors.Join(ctx.Err(), err)}
		}
		stopped = true
		return nil
	}
	for {
		if ctx.Err() != nil && !stopped {
			if err := retire(); err != nil {
				return err
			}
		}
		exited, observedErr := observe()
		if errors.Is(observedErr, syscall.ECHILD) {
			return OwnershipError{errors.Join(ctx.Err(), observedErr)}
		}
		if observedErr != nil || exited {
			if !stopped {
				if err := retire(); err != nil {
					return OwnershipError{errors.Join(observedErr, err)}
				}
			}
			waitErr := wait()
			if ctx.Err() != nil || observedErr != nil {
				return errors.Join(ctx.Err(), observedErr, waitErr)
			}
			return waitErr
		}
		if stopped {
			<-tick.C
		} else {
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
		}
	}
}
