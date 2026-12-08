package telemetrycollector

import (
	"context"
	"errors"
	"otto/internal/processidentity"
	"path/filepath"
	"syscall"
	"time"
)

type processReader interface {
	ListBasic(context.Context) ([]processidentity.Basic, error)
	InspectBasic(context.Context, processidentity.PID) (*processidentity.Basic, error)
	Arguments(context.Context, processidentity.PID, processidentity.Birth) ([]string, error)
	Signal(context.Context, processidentity.PID, processidentity.Birth, syscall.Signal) (bool, error)
}
type candidate struct {
	pid      processidentity.PID
	birth    processidentity.Birth
	identity managedIdentity
}

var termSignal = syscall.SIGTERM

func matchingIdentity(b processidentity.Basic, ids []managedIdentity) *managedIdentity {
	if b.Executable == nil || b.Zombie {
		return nil
	}
	exe, err := filepath.EvalSymlinks(*b.Executable)
	if err != nil {
		return nil
	}
	for _, id := range ids {
		if exe == id.executable {
			return &id
		}
	}
	return nil
}
func snapshotManaged(ctx context.Context, p processReader, ids []managedIdentity) ([]candidate, error) {
	rows, err := p.ListBasic(ctx)
	if err != nil {
		return nil, err
	}
	result := []candidate{}
	for _, b := range rows {
		id := matchingIdentity(b, ids)
		if id == nil {
			continue
		}
		if b.RealUID == nil {
			return nil, errors.New("managed collector ownership is ambiguous; refusing automatic recovery")
		}
		if *b.RealUID != id.uid {
			continue
		}
		args, err := p.Arguments(ctx, b.PID, b.Birth)
		if errors.Is(err, processidentity.ErrChanged) {
			continue
		}
		if err != nil {
			return nil, errors.New("managed collector ownership is ambiguous; refusing automatic recovery")
		}
		current, err := p.InspectBasic(ctx, b.PID)
		if err != nil {
			return nil, err
		}
		if current == nil || current.Birth != b.Birth {
			continue
		}
		switch classifyOwnership(*current, args, *id) {
		case ownershipUnrelated:
			continue
		case ownershipAmbiguous:
			return nil, errors.New("managed collector ownership is ambiguous; refusing automatic recovery")
		}
		if current.PPID != 1 {
			return nil, errors.New("managed collector belongs to a live owner; refusing duplicate startup")
		}
		if len(result) >= 8 {
			return nil, errors.New("too many orphaned collectors for bounded automatic recovery")
		}
		result = append(result, candidate{current.PID, current.Birth, *id})
	}
	return result, nil
}
func revalidateAndSignal(ctx context.Context, p processReader, c candidate, signal *syscall.Signal) (bool, error) {
	b, err := p.InspectBasic(ctx, c.pid)
	if err != nil {
		return false, err
	}
	if b == nil || b.Birth != c.birth || b.Zombie {
		return false, nil
	}
	id := matchingIdentity(*b, []managedIdentity{c.identity})
	if id == nil || b.RealUID == nil || *b.RealUID != id.uid {
		return false, nil
	}
	args, err := p.Arguments(ctx, c.pid, c.birth)
	if errors.Is(err, processidentity.ErrChanged) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	fresh, err := p.InspectBasic(ctx, c.pid)
	if err != nil {
		return false, err
	}
	if fresh == nil || fresh.Birth != c.birth || classifyOwnership(*fresh, args, c.identity) != ownershipManaged {
		return false, nil
	}
	if fresh.PPID != 1 {
		return false, errors.New("collector ownership changed during recovery; no signal sent")
	}
	if signal != nil {
		ok, err := p.Signal(ctx, c.pid, c.birth, *signal)
		if err != nil {
			return false, errors.New("could not stop orphaned managed collector")
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}
func waitCandidate(ctx context.Context, p processReader, c candidate, limit time.Duration) (bool, error) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		alive, err := revalidateAndSignal(ctx, p, c, nil)
		if err != nil || !alive {
			return alive, err
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false, ctx.Err()
		case <-timer.C:
		}
	}
	return revalidateAndSignal(ctx, p, c, nil)
}
func recoverCandidates(ctx context.Context, p processReader, ids []managedIdentity) error {
	all, err := snapshotManaged(ctx, p, ids)
	if err != nil {
		return err
	}
	for _, c := range all {
		alive, err := revalidateAndSignal(ctx, p, c, &termSignal)
		if err != nil {
			return err
		}
		if !alive {
			continue
		}
		alive, err = waitCandidate(ctx, p, c, 2*time.Second)
		if err != nil {
			return err
		}
		if alive {
			kill := syscall.SIGKILL
			alive, err = revalidateAndSignal(ctx, p, c, &kill)
			if err != nil {
				return err
			}
			if alive {
				alive, err = waitCandidate(ctx, p, c, time.Second)
				if err != nil {
					return err
				}
				if alive {
					return errors.New("orphaned collector did not exit within recovery deadline")
				}
			}
		}
	}
	final, err := snapshotManaged(ctx, p, ids)
	if err != nil {
		return err
	}
	if len(final) > 0 {
		return errors.New("collector appeared during recovery; retry startup")
	}
	return nil
}
