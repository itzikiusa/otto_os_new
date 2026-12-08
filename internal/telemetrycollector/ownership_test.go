package telemetrycollector

import (
	"context"
	"os"
	"otto/internal/processidentity"
	"path/filepath"
	"testing"
)

func identityFixture(t *testing.T) ([]managedIdentity, string) {
	t.Helper()
	dir := t.TempDir()
	for _, v := range []string{"0.162.0", "0.163.2"} {
		bin := filepath.Join(dir, "collector-"+v, "otelcol-contrib")
		if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin, []byte("fixture never executed"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := managedIdentities(dir, 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatal(ids)
	}
	return ids, dir
}
func TestSourceRelativeConfigArgumentsCannotClaimManagedOwnership(t *testing.T) {
	if _, ok := canonicalArgument("collector.json"); ok {
		t.Fatal("relative accepted")
	}
	if _, ok := canonicalArgument("../telemetry/collector.json"); ok {
		t.Fatal("parent relative accepted")
	}
}
func TestSourceOwnershipLockExcludesConcurrentStartsAndReleasesOnDrop(t *testing.T) {
	dir := t.TempDir()
	first, err := acquireOwnerLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := acquireOwnerLock(dir); err == nil {
		second.Close()
		t.Fatal("duplicate lock")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	last, err := acquireOwnerLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	last.Close()
}
func TestManagedOwnershipRequiresKnownExactExecutableUIDAndConfig(t *testing.T) {
	ids, dir := identityFixture(t)
	uid := uint32(42)
	b := processidentity.Basic{PID: 7, PPID: 1, RealUID: &uid, Executable: &ids[0].executable, Birth: processidentity.Birth{Seconds: 100, Fraction: 7}}
	args := []string{"different-argv0-spelling", "--config", ids[0].config}
	if got := classifyOwnership(b, args, ids[0]); got != ownershipManaged {
		t.Fatal(got)
	}
	other := filepath.Join(dir, "another-collector.json")
	if got := classifyOwnership(b, []string{"bin", "--config", other}, ids[0]); got != ownershipUnrelated {
		t.Fatal(got)
	}
	if got := classifyOwnership(b, []string{"bin", "--config", "collector.json"}, ids[0]); got != ownershipAmbiguous {
		t.Fatal(got)
	}
	if got := classifyOwnership(b, append(args, "extra"), ids[0]); got != ownershipAmbiguous {
		t.Fatal(got)
	}
	b.RealUID = nil
	if got := classifyOwnership(b, args, ids[0]); got != ownershipAmbiguous {
		t.Fatal(got)
	}
	otherUID := uint32(43)
	b.RealUID = &otherUID
	if got := classifyOwnership(b, args, ids[0]); got != ownershipUnrelated {
		t.Fatal(got)
	}
	b.RealUID = &uid
	b.Zombie = true
	if got := classifyOwnership(b, args, ids[0]); got != ownershipUnrelated {
		t.Fatal(got)
	}
	b.Zombie = false
	unknown := filepath.Join(dir, "collector-9.9.9", "otelcol-contrib")
	b.Executable = &unknown
	if got := classifyOwnership(b, args, ids[0]); got != ownershipUnrelated {
		t.Fatal(got)
	}
	if err := context.Background().Err(); err != nil {
		t.Fatal(err)
	}
}
func TestKnownRecoveryExecutableCannotEscapeOwnedTree(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	os.WriteFile(outside, []byte("never executed"), 0700)
	versionDir := filepath.Join(dir, "collector-0.162.0")
	os.MkdirAll(versionDir, 0700)
	os.Symlink(outside, filepath.Join(versionDir, "otelcol-contrib"))
	if _, err := managedIdentities(dir, 42); err == nil {
		t.Fatal("escaping managed binary accepted")
	}
}
