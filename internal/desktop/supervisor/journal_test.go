package supervisor

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func interruptedUpgrade(t *testing.T, phase string) (*fixtureSupervisor, *Service, string, []byte) {
	t.Helper()
	f := newFixtureSupervisor(t, "v1")
	if _, err := f.s.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(f.options.DataDir, "bin")
	oldCurrent, err := os.Readlink(filepath.Join(bin, "current"))
	if err != nil {
		t.Fatal(err)
	}
	oldPlist, err := os.ReadFile(plistPath(f.options))
	if err != nil {
		t.Fatal(err)
	}
	for i := range f.options.Artifacts {
		file := &f.options.Artifacts[i]
		raw := []byte("v2 " + file.Path)
		if err = os.WriteFile(file.Source, raw, file.Mode); err != nil {
			t.Fatal(err)
		}
		file.SHA256 = digest(raw)
	}
	next, err := New(context.Background(), f.options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close(context.Background()) })
	generation, err := next.stageGeneration(context.Background(), bin)
	if err != nil {
		t.Fatal(err)
	}
	newPlist, err := next.plist(generation)
	if err != nil {
		t.Fatal(err)
	}
	transaction := &deployment{s: next, bin: bin, j: deploymentJournal{Schema: 1, Label: f.options.Label, UID: f.options.UID, Plist: plistPath(f.options), OldCurrent: oldCurrent, OldAlias: "current/ottod", NewCurrent: "versions/" + next.set.id, OldPlist: oldPlist, NewPlist: newPlist, OldPlistPresent: true}}
	phases := []string{"prepared", "previous-updated", "plist-updated", "current-updated", "launchd-changing", "launchd-loaded"}
	index := -1
	for i, p := range phases {
		if p == phase {
			index = i
		}
	}
	if index < 0 {
		t.Fatal("bad phase fixture")
	}
	if index >= 1 {
		if err = atomicLink(bin, "ottod.prev", oldCurrent+"/ottod"); err != nil {
			t.Fatal(err)
		}
	}
	if index >= 2 {
		if err = atomicWrite(plistPath(f.options), newPlist, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if index >= 3 {
		if err = atomicLink(bin, "current", transaction.j.NewCurrent); err != nil {
			t.Fatal(err)
		}
	}
	if err = transaction.save(phase); err != nil {
		t.Fatal(err)
	}
	return f, next, oldCurrent, oldPlist
}
func TestEachJournalBoundaryRestoresFullPriorSetAndIsIdempotent(t *testing.T) {
	for _, phase := range []string{"prepared", "previous-updated", "plist-updated", "current-updated", "launchd-changing", "launchd-loaded"} {
		t.Run(phase, func(t *testing.T) {
			f, next, oldCurrent, oldPlist := interruptedUpgrade(t, phase)
			bin := filepath.Join(f.options.DataDir, "bin")
			if err := next.recoverPending(context.Background(), bin); err != nil {
				t.Fatal(err)
			}
			current, err := os.Readlink(filepath.Join(bin, "current"))
			if err != nil || current != oldCurrent {
				t.Fatal(current, err)
			}
			plist, err := os.ReadFile(plistPath(f.options))
			if err != nil || !bytes.Equal(plist, oldPlist) {
				t.Fatal("recovered wrong plist", err)
			}
			for _, relative := range []string{"ottod", "otto-sql-ast", "ui/index.html", "ui/assets/lazy.js"} {
				raw, err := os.ReadFile(filepath.Join(bin, "current", relative))
				if err != nil || strings.Contains(string(raw), "v2") {
					t.Fatal("mixed prior generation", relative, err)
				}
			}
			if _, err = os.Lstat(filepath.Join(bin, "ottod.prev")); !os.IsNotExist(err) {
				t.Fatal("previous state not restored", err)
			}
			if _, err = os.Stat(filepath.Join(bin, "versions", next.set.id)); err != nil {
				t.Fatal("new generation unexpectedly removed", err)
			}
			if err = next.recoverPending(context.Background(), bin); err != nil {
				t.Fatal("recovery not idempotent", err)
			}
		})
	}
}
func TestJournalRecoveryPreservesUnexpectedExternalEdits(t *testing.T) {
	for _, field := range []string{"current", "plist"} {
		t.Run(field, func(t *testing.T) {
			f, next, _, _ := interruptedUpgrade(t, "plist-updated")
			bin := filepath.Join(f.options.DataDir, "bin")
			if field == "current" {
				if err := atomicLink(bin, "current", "versions/"+strings.Repeat("f", 64)); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(plistPath(f.options), []byte("unrelated new plist"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			f.callsMu.Lock()
			before := len(f.calls)
			f.callsMu.Unlock()
			if err := next.recoverPending(context.Background(), bin); err == nil {
				t.Fatal("unexpected edit overwritten")
			}
			if _, err := os.Stat(filepath.Join(bin, "deployment.json")); err != nil {
				t.Fatal("diagnostic journal lost", err)
			}
			if field == "current" {
				target, _ := os.Readlink(filepath.Join(bin, "current"))
				if target != "versions/"+strings.Repeat("f", 64) {
					t.Fatal(target)
				}
			} else {
				raw, _ := os.ReadFile(plistPath(f.options))
				if string(raw) != "unrelated new plist" {
					t.Fatal(string(raw))
				}
			}
			f.callsMu.Lock()
			defer f.callsMu.Unlock()
			if len(f.calls) != before {
				t.Fatal("recovery changed job before resolving disk ownership")
			}
		})
	}
}
func TestJournalRecoveryRefusesDamagedPriorGeneration(t *testing.T) {
	f, next, oldCurrent, _ := interruptedUpgrade(t, "current-updated")
	bin := filepath.Join(f.options.DataDir, "bin")
	damaged := filepath.Join(bin, oldCurrent, "otto-sql-ast")
	if err := os.WriteFile(damaged, []byte("corrupted prior helper"), 0755); err != nil {
		t.Fatal(err)
	}
	current, _ := os.Readlink(filepath.Join(bin, "current"))
	if err := next.recoverPending(context.Background(), bin); err == nil {
		t.Fatal("corrupted prior helper activated during rollback")
	}
	after, _ := os.Readlink(filepath.Join(bin, "current"))
	if after != current {
		t.Fatal("active set changed before prior validation")
	}
	if _, err := os.Stat(filepath.Join(bin, "deployment.json")); err != nil {
		t.Fatal("unresolved journal discarded", err)
	}
}
