package spa

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCachedMCPWorkerRejectsColdBusyStaleAndExecutableChanges(t *testing.T) {
	root := t.TempDir()
	const old = "v0.9.5-rc.19"
	const next = "v0.9.6-rc.1"
	writeVerifiedWorkerFixture(t, root, "mcp", old, map[string][]byte{"mcp.mjs": []byte("export default null")})
	selector := filepath.Join(root, "mcp", "active.json")
	oldMarker, err := os.ReadFile(selector)
	if err != nil {
		t.Fatal(err)
	}
	writeVerifiedWorkerFixture(t, root, "mcp", next, map[string][]byte{"mcp.mjs": []byte("export default null")})
	nextMarker, err := os.ReadFile(selector)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(marker []byte) {
		t.Helper()
		temp := selector + ".fixture-replace"
		if err := os.WriteFile(temp, marker, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(temp, selector); err != nil {
			t.Fatal(err)
		}
	}
	publish(oldMarker)
	digest := shaHex([]byte("verified-worker-mcp-" + old))
	packages := NewFirstPartyPluginUI(root)
	var hashes int
	packages.hashHook = func(string) { hashes++ }
	if _, ok := packages.TryCachedMCPWorker(digest); ok || hashes != 0 {
		t.Fatal("cold worker lookup verified or accepted a package")
	}
	if _, ok := packages.ResolveActive("mcp"); !ok || hashes != 1 {
		t.Fatal("ordinary active descriptor did not warm verifier")
	}
	if _, ok := packages.TryCachedMCPWorker(shaHex([]byte("different binary"))); ok {
		t.Fatal("an unqualified executable digest was accepted")
	}
	w, ok := packages.TryCachedMCPWorker(digest)
	if !ok || !w.RecheckForLaunch() || hashes != 1 {
		t.Fatal("warm attestation did not qualify without another byte hash")
	}

	packages.mu.Lock()
	_, busyAccepted := packages.TryCachedMCPWorker(digest)
	packages.mu.Unlock()
	if busyAccepted {
		t.Fatal("busy verifier accepted a lookup")
	}
	accepted := w.recheck(func(stamps []stampedFile) bool {
		// The original executable and manifest remain unchanged. Only the
		// selector advances between the first read and stamp validation.
		publish(nextMarker)
		return allStampsCurrent(stamps)
	})
	if accepted {
		t.Fatal("stale v1 proof survived selector advance")
	}
	publish(oldMarker)
	accepted = w.recheck(func(stamps []stampedFile) bool {
		publish(nextMarker)
		if _, ok := packages.ResolveActive("mcp"); !ok {
			t.Fatal("test could not verify the newer selection")
		}
		publish(oldMarker)
		if _, ok := packages.ResolveActive("mcp"); !ok {
			t.Fatal("test could not restore the older selection")
		}
		return allStampsCurrent(stamps)
	})
	if accepted {
		t.Fatal("unchanged selector bytes hid replacement of the cached attestation")
	}
	w, ok = packages.TryCachedMCPWorker(digest)
	if !ok || !w.RecheckForLaunch() {
		t.Fatal("restored independently verified selection must qualify")
	}
	if err := os.WriteFile(w.Executable()+".replace", []byte("different inert fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(w.Executable()+".replace", w.Executable()); err != nil {
		t.Fatal(err)
	}
	if w.RecheckForLaunch() {
		t.Fatal("executable replacement still qualified")
	}
}
