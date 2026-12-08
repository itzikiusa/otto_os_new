package processidentity

import "syscall"

const maxOwnedGroupMembers = 65536 / 4

type ownedGroupMember struct {
	PID, Group PID
	Zombie     bool
}

// OwnedChildGroupQuiescent is restricted to the caller's original, unreaped
// process-group leader. It never signals or reaps and reads no command arguments.
// A successful result requires an exited owned leader before and after a complete
// native group snapshot containing that leader and exclusively zombie members.
func OwnedChildGroupQuiescent(pid PID) (bool, error) {
	return ownedGroupQuiescent(pid, ObserveChildUnreaped, nativeOwnedGroupSnapshot)
}
func ownedGroupQuiescent(pid PID, observe func(PID) (bool, error), snapshot func(PID) ([]ownedGroupMember, error)) (bool, error) {
	if pid == 0 || pid > 1<<31-1 {
		return false, syscall.EINVAL
	}
	exited, err := observe(pid)
	if err != nil || !exited {
		return false, err
	}
	rows, err := snapshot(pid)
	if err != nil {
		return false, err
	}
	if !ownedZombieGroupMatches(rows, pid) {
		return false, nil
	}
	// A member could fork after the first PID list but before becoming a
	// zombie. Require a second complete, unchanged all-zombie membership set;
	// the first observed zombies cannot create any later group descendants.
	second, err := snapshot(pid)
	if err != nil {
		return false, err
	}
	if len(second) != len(rows) || !ownedZombieGroupMatches(second, pid) {
		return false, nil
	}
	members := make(map[PID]bool, len(rows))
	for _, row := range rows {
		members[row.PID] = true
	}
	for _, row := range second {
		if !members[row.PID] {
			return false, nil
		}
	}
	exited, err = observe(pid)
	if err != nil {
		return false, err
	}
	if !exited {
		return false, ErrChanged
	}
	return true, nil
}
func ownedZombieGroupMatches(rows []ownedGroupMember, leader PID) bool {
	if leader == 0 || len(rows) == 0 || len(rows) > maxOwnedGroupMembers {
		return false
	}
	found := false
	seen := make(map[PID]bool, len(rows))
	for _, row := range rows {
		if row.PID == 0 || row.Group != leader || !row.Zombie || seen[row.PID] {
			return false
		}
		seen[row.PID] = true
		found = found || row.PID == leader
	}
	return found
}
