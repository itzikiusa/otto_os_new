package supervisor

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRollbackDeploymentOldPlistPresentTrueRestoresPlistAndRebootstraps(t *testing.T) {
	f, next, oldCurrent, oldPlist := interruptedUpgrade(t, "launchd-changing")
	bin := filepath.Join(f.options.DataDir, "bin")

	tx, err := next.loadJournal(bin)
	if err != nil || tx == nil {
		t.Fatalf("loadJournal: tx=%v err=%v", tx, err)
	}
	if !tx.j.OldPlistPresent {
		t.Fatal("expected OldPlistPresent=true in upgrade fixture")
	}

	f.callsMu.Lock()
	beforeCalls := len(f.calls)
	f.callsMu.Unlock()

	if err := next.rollbackDeployment(context.Background(), tx); err != nil {
		t.Fatalf("rollbackDeployment(OldPlistPresent=true): %v", err)
	}

	gotPlist, err := os.ReadFile(plistPath(f.options))
	if err != nil || !bytes.Equal(gotPlist, oldPlist) {
		t.Fatalf("plist not atomically restored to prior bytes: err=%v equal=%v", err, bytes.Equal(gotPlist, oldPlist))
	}
	gotCurrent, err := os.Readlink(filepath.Join(bin, "current"))
	if err != nil || gotCurrent != oldCurrent {
		t.Fatalf("current symlink not restored: got=%q want=%q err=%v", gotCurrent, oldCurrent, err)
	}
	if _, err := os.Lstat(filepath.Join(bin, "ottod.prev")); !os.IsNotExist(err) {
		t.Fatalf("ottod.prev should be removed when OldPrevious was empty: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(bin, "deployment.json")); !os.IsNotExist(err) {
		t.Fatalf("deployment.json must be removed after rollback: err=%v", err)
	}

	f.callsMu.Lock()
	added := f.calls[beforeCalls:]
	f.callsMu.Unlock()
	sawBootout, sawBootstrap := false, false
	for _, call := range added {
		if len(call) > 0 && call[0] == "bootout" {
			sawBootout = true
		}
		if len(call) > 0 && call[0] == "bootstrap" {
			sawBootstrap = true
		}
	}
	if !sawBootout || !sawBootstrap {
		t.Fatalf("expected both bootout and re-bootstrap for OldPlistPresent=true, got calls=%v", added)
	}
}

func TestRollbackDeploymentOldPlistPresentFalseRemovesAllResidueWithoutRebootstrap(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	bin := filepath.Join(f.options.DataDir, "bin")
	generation, err := f.s.stageGeneration(context.Background(), bin)
	if err != nil {
		t.Fatalf("stageGeneration: %v", err)
	}
	newPlist, err := f.s.plist(generation)
	if err != nil {
		t.Fatalf("plist: %v", err)
	}
	plistFile := plistPath(f.options)
	if err := ensureDir(filepath.Dir(plistFile), 0700); err != nil {
		t.Fatalf("ensureDir plist dir: %v", err)
	}
	if err := atomicWrite(plistFile, newPlist, 0600); err != nil {
		t.Fatalf("atomicWrite plist: %v", err)
	}
	newCurrent := "versions/" + f.s.set.id
	if err := atomicLink(bin, "current", newCurrent); err != nil {
		t.Fatalf("atomicLink current: %v", err)
	}
	if err := atomicLink(bin, "ottod", "current/ottod"); err != nil {
		t.Fatalf("atomicLink ottod: %v", err)
	}

	tx := &deployment{
		s:   f.s,
		bin: bin,
		j: deploymentJournal{
			Schema:          1,
			Label:           f.options.Label,
			UID:             f.options.UID,
			Plist:           plistFile,
			OldCurrent:      "",
			OldPrevious:     "",
			OldAlias:        "",
			NewCurrent:      newCurrent,
			OldPlist:        nil,
			NewPlist:        newPlist,
			OldPlistPresent: false,
		},
	}
	if err := tx.save("launchd-changing"); err != nil {
		t.Fatalf("save journal: %v", err)
	}

	f.callsMu.Lock()
	beforeCalls := len(f.calls)
	f.callsMu.Unlock()

	if err := f.s.rollbackDeployment(context.Background(), tx); err != nil {
		t.Fatalf("rollbackDeployment(OldPlistPresent=false): %v", err)
	}

	for _, removed := range []string{
		plistFile,
		filepath.Join(bin, "current"),
		filepath.Join(bin, "ottod.prev"),
		filepath.Join(bin, "ottod"),
		filepath.Join(bin, "deployment.json"),
	} {
		if _, err := os.Lstat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected zero residue at %s, got err=%v", removed, err)
		}
	}

	f.callsMu.Lock()
	added := f.calls[beforeCalls:]
	f.callsMu.Unlock()
	sawBootout, sawBootstrap := false, false
	for _, call := range added {
		if len(call) > 0 && call[0] == "bootout" {
			sawBootout = true
		}
		if len(call) > 0 && call[0] == "bootstrap" {
			sawBootstrap = true
		}
	}
	if !sawBootout || sawBootstrap {
		t.Fatalf("expected bootout only (no re-bootstrap) for OldPlistPresent=false, got calls=%v", added)
	}
}
