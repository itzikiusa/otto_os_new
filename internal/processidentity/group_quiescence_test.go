package processidentity

import (
	"errors"
	"syscall"
	"testing"
)

func TestOwnedGroupQuiescenceRequiresOriginalZombieLeaderAndEveryMember(t *testing.T) {
	for _, v := range []struct {
		name string
		rows []ownedGroupMember
		want bool
	}{
		{"leader", []ownedGroupMember{{71, 71, true}}, true},
		{"zombie-descendant", []ownedGroupMember{{71, 71, true}, {72, 71, true}}, true},
		{"empty", nil, false},
		{"missing-leader", []ownedGroupMember{{72, 71, true}}, false},
		{"live-leader", []ownedGroupMember{{71, 71, false}}, false},
		{"live-descendant", []ownedGroupMember{{71, 71, true}, {72, 71, false}}, false},
		{"foreign-group", []ownedGroupMember{{71, 73, true}}, false},
		{"invalid-member", []ownedGroupMember{{71, 71, true}, {0, 71, true}}, false},
		{"duplicate-member", []ownedGroupMember{{71, 71, true}, {71, 71, true}}, false},
	} {
		t.Run(v.name, func(t *testing.T) {
			if got := ownedZombieGroupMatches(v.rows, 71); got != v.want {
				t.Fatal(v.name, got, v.want)
			}
		})
	}
}
func TestOwnedGroupQuiescenceFencesSnapshotWithUnreapedObservations(t *testing.T) {
	for _, mode := range []string{"quiet", "running", "lost-before", "snapshot-error", "lost-after", "changed-after"} {
		t.Run(mode, func(t *testing.T) {
			observes, snapshots := 0, 0
			observe := func(PID) (bool, error) {
				observes++
				if mode == "lost-before" || mode == "lost-after" && observes == 2 {
					return false, syscall.ECHILD
				}
				if mode == "running" || mode == "changed-after" && observes == 2 {
					return false, nil
				}
				return true, nil
			}
			snapshot := func(PID) ([]ownedGroupMember, error) {
				snapshots++
				if mode == "snapshot-error" {
					return nil, syscall.EACCES
				}
				return []ownedGroupMember{{71, 71, true}, {72, 71, true}}, nil
			}
			quiet, err := ownedGroupQuiescent(71, observe, snapshot)
			switch mode {
			case "quiet":
				if !quiet || err != nil || observes != 2 || snapshots != 2 {
					t.Fatal(quiet, err, observes, snapshots)
				}
			case "running":
				if quiet || err != nil || snapshots != 0 {
					t.Fatal(quiet, err, snapshots)
				}
			case "lost-before":
				if quiet || !errors.Is(err, syscall.ECHILD) || snapshots != 0 {
					t.Fatal(quiet, err, snapshots)
				}
			case "snapshot-error":
				if quiet || !errors.Is(err, syscall.EACCES) {
					t.Fatal(quiet, err)
				}
			case "lost-after":
				if quiet || !errors.Is(err, syscall.ECHILD) || observes != 2 {
					t.Fatal(quiet, err, observes)
				}
			case "changed-after":
				if quiet || !errors.Is(err, ErrChanged) {
					t.Fatal(quiet, err)
				}
			}
		})
	}
}
