package ownedcommand

import (
	"errors"
	"time"
)

// AwaitGroupQuiescent runs before the sole Wait releases the original leader.
// Successful kill delivery alone is not proof that every group member stopped.
// Both callbacks must be nonblocking native observations; timeout retains the
// original owner and returns unproved, never permission to reap or release it.
func AwaitGroupQuiescent(observe, quiescent func() (bool, error), timeout time.Duration) error {
	if observe == nil || quiescent == nil || timeout <= 0 {
		return OwnershipError{errors.New("owned group cleanup observation is required")}
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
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
		select {
		case <-deadline.C:
			return OwnershipError{errors.New("owned group quiescence deadline exceeded")}
		case <-tick.C:
		}
	}
}
