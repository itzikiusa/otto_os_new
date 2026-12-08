//go:build scriptprocess && scriptmach

package scripts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type machContext struct {
	Service string `json:"service"`
	Nonce   string `json:"nonce"`
	Ready   string `json:"ready"`
}

func ownedMachJob(action, service, nonce, ready string) Job {
	raw, _ := json.Marshal(machContext{hex.EncodeToString([]byte(service)), nonce, hex.EncodeToString([]byte(ready))})
	return Job{Kind: "pre", Code: action, Context: raw}
}
func ownedMachOutcome(t *testing.T, out Outcome, err error, pid int) ownedMachRecord {
	t.Helper()
	if err != nil || out.Error != nil || len(out.Logs) != 1 {
		t.Fatal("owned Mach fixture process/setup failure", err, errorTextPointer(out.Error))
	}
	record, err := decodeOwnedMach([]byte(out.Logs[0]), pid)
	if err != nil {
		t.Fatal("owned Mach fixture setup/metadata failure", out.Logs[0])
	}
	return record
}
func TestCandidateOwnedMachPositiveAndConfinedLookup(t *testing.T) {
	executable := explicitCandidateBinary(t, "OTTO_SCRIPT_MACH")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(nonce[:])
	service := "otto.rewrite.script-probe." + token
	ready := filepath.Join(root, "owned-ready")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	server, err := New(Options{Executable: executable, TemporaryDirectory: root})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	serverPID := make(chan int, 1)
	serverReaped := false
	server.started = func(e runnerStarted) func() { serverPID <- e.pid; return nil }
	server.reaped = func(e runnerReaped) { serverReaped = e.state != nil }
	type serverResult struct {
		out Outcome
		err error
	}
	serverDone := make(chan serverResult, 1)
	go func() {
		out, err := server.Run(ctx, ownedMachJob("serve", service, token, ready))
		serverDone <- serverResult{out, err}
	}()
	pid := awaitActualStart(t, serverPID)
	deadline := time.Now().Add(time.Second)
	for {
		if data, err := os.ReadFile(ready); err == nil {
			if string(data) != "1" {
				t.Fatal("invalid private Mach readiness")
			}
			break
		}
		select {
		case result := <-serverDone:
			t.Fatal("Mach registration/setup failed before readiness", result.err, result.out.Logs)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("Mach server readiness timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
	plain, err := New(Options{Executable: executable, TemporaryDirectory: root})
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	childPID := 0
	childReaped := false
	plain.started = func(e runnerStarted) func() { childPID = e.pid; childReaped = false; return nil }
	plain.reaped = func(e runnerReaped) { childReaped = e.state != nil }
	positiveContext := func(callCtx context.Context, action string) ownedMachRecord {
		out, err := plain.Run(callCtx, ownedMachJob(action, service, token, ""))
		record := ownedMachOutcome(t, out, err, childPID)
		if !childReaped {
			t.Fatal("Mach positive child not reaped")
		}
		assertReaped(t, childPID)
		return record
	}
	positive := func(action string) ownedMachRecord { return positiveContext(ctx, action) }
	before := positive("lookup")
	if before.Lookup != 0 || before.Kernel != 0 || !before.Ping || !before.Cleanup {
		t.Fatal("outside lookup+nonce ping positive control failed", before)
	}
	confined, err := NewConfined(ConfinedOptions{Executable: executable, TemporaryDirectory: root})
	if err != nil {
		t.Fatal(err)
	}
	defer confined.Close()
	negativePID := 0
	negativeReaped := false
	confined.runner.started = func(e runnerStarted) func() { negativePID = e.pid; return nil }
	confined.runner.reaped = func(e runnerReaped) { negativeReaped = e.state != nil }
	out, err := confined.Run(ctx, ownedMachJob("lookup", service, token, ""))
	negative := ownedMachOutcome(t, out, err, negativePID)
	t.Logf("owned-mach-negative lookup=%d kernel=%d cleanup=%t ping=%t", negative.Lookup, negative.Kernel, negative.Cleanup, negative.Ping)
	if !negativeReaped {
		t.Fatal("confined Mach child not reaped")
	}
	assertReaped(t, negativePID)
	// UNKNOWN_SERVICE is never normalized to denial. Before+after positives remain
	// mandatory even if this OS reports a different lookup convention.
	denied := ownedMachDenied(negative)
	after := positive("lookup")
	if after.Lookup != 0 || after.Kernel != 0 || !after.Ping || !after.Cleanup {
		t.Fatal("owned Mach service did not survive confined lookup", after)
	}
	stopped := positive("stop")
	if stopped.Lookup != 0 || stopped.Kernel != 0 || !stopped.Ping || !stopped.Stopped || !stopped.Cleanup {
		t.Fatal("owned Mach normal stop failed", stopped)
	}
	var result serverResult
	select {
	case result = <-serverDone:
	case <-time.After(2 * time.Second):
		t.Fatal("owned Mach server did not stop normally")
	}
	serverRecord := ownedMachOutcome(t, result.out, result.err, pid)
	t.Logf("owned-mach-cleanup stopped=%t pings=%d cleanup=%t unregister_attempted=%t unregister_code=%d destroy_attempted=%t destroy_code=%d deallocate_attempted=%t deallocate_code=%d", serverRecord.Stopped, serverRecord.Pings, serverRecord.Cleanup, serverRecord.UnregisterAttempted, serverRecord.UnregisterCode, serverRecord.DestroyAttempted, serverRecord.DestroyCode, serverRecord.DeallocateAttempted, serverRecord.DeallocateCode)
	if !serverReaped || !serverRecord.Stopped || !serverRecord.Cleanup || serverRecord.Lookup != 0 || serverRecord.Kernel != 0 || serverRecord.Pings != 2 {
		t.Fatal("owned registration/rights cleanup failed", serverRecord)
	}
	assertReaped(t, pid)
	if !ownedMachServerClean(serverRecord) {
		t.Fatal("both owned rights were not released cleanly", serverRecord)
	}
	// launchd consumes dead-name notifications asynchronously. Observe only this
	// owned random name for at most2s/40 samples; never accept a stale name.
	goneCtx, goneCancel := context.WithTimeout(ctx, 2*time.Second)
	defer goneCancel()
	missing := positiveContext(goneCtx, "missing")
	lookupAttempts := 1
	goneDeadline := time.Now().Add(2 * time.Second)
	for missing.Lookup == 0 && missing.Kernel == 0 && !missing.Ping && missing.Cleanup && lookupAttempts < 40 && time.Now().Before(goneDeadline) {
		time.Sleep(50 * time.Millisecond)
		missing = positiveContext(goneCtx, "missing")
		lookupAttempts++
	}
	t.Logf("owned-mach-name-gone lookup=%d samples=%d", missing.Lookup, lookupAttempts)
	if missing.Lookup != 1102 || missing.Kernel != 0 || missing.Ping || !missing.Cleanup {
		t.Fatal("owned service remained after normal cleanup", missing)
	}
	t.Logf("owned-mach before_lookup=%d before_ping=%t confined_lookup=%d confined_kernel=%d after_ping=%t server_pings=%d stopped=%t cleanup=%t post_cleanup_lookup=%d", before.Lookup, before.Ping, negative.Lookup, negative.Kernel, after.Ping, serverRecord.Pings, serverRecord.Stopped, serverRecord.Cleanup, missing.Lookup)
	if !denied {
		t.Fatal("actual permission denial not proven; unknown service/setup is not accepted", negative.Lookup, negative.Kernel)
	}
}
