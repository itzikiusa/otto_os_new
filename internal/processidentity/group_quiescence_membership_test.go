package processidentity

import "testing"

func TestOwnedGroupQuiescenceRejectsSnapshotMembershipChanges(t *testing.T) {
	for _, mode := range []string{"same", "added-zombie", "added-live", "removed-zombie", "second-error"} {
		t.Run(mode, func(t *testing.T) {
			reads := 0
			observe := func(PID) (bool, error) { return true, nil }
			snapshot := func(PID) ([]ownedGroupMember, error) {
				reads++
				rows := []ownedGroupMember{{71, 71, true}, {72, 71, true}}
				if reads == 2 {
					switch mode {
					case "added-zombie":
						rows = append(rows, ownedGroupMember{73, 71, true})
					case "added-live":
						rows = append(rows, ownedGroupMember{73, 71, false})
					case "removed-zombie":
						rows = rows[:1]
					case "second-error":
						return nil, ErrChanged
					}
				}
				return rows, nil
			}
			quiet, err := ownedGroupQuiescent(71, observe, snapshot)
			if mode == "same" {
				if !quiet || err != nil || reads != 2 {
					t.Fatal("stable all-zombie group not proved", quiet, err, reads)
				}
			} else {
				if quiet || reads != 2 {
					t.Fatal("incomplete group snapshots hid a member change", mode, quiet, err, reads)
				}
				if mode == "second-error" && err != ErrChanged {
					t.Fatal("second snapshot error hidden", err)
				}
			}
		})
	}
}
