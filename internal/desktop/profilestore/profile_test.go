package profilestore

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestOwnedProfileStoreIdentityIsStableAndExclusive(t *testing.T) {
	root := t.TempDir()
	first, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	id := first.Identifier()
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
		t.Fatalf("host did not allocate a canonical random nonzero UUIDv4: %q", id)
	}
	if duplicate, err := Open(root); err == nil {
		_ = duplicate.Close()
		t.Fatal("same profile acquired twice")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if second.Identifier() != id {
		t.Fatal("profile WebKit identity changed after reopening")
	}
	other, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if other.Identifier() == id {
		t.Fatal("independent profiles share WebKit store")
	}
}

func TestProfileStoreRequiresActualNativeIdentity(t *testing.T) {
	p, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, actual := range []string{"", "00000000-0000-0000-0000-000000000000", "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee", "not-a-uuid"} {
		if err := p.VerifyNativeIdentifier(actual); err == nil {
			t.Fatalf("missing/foreign native identity accepted: %q", actual)
		}
	}
	if err := p.VerifyNativeIdentifier(p.Identifier()); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.VerifyNativeIdentifier(p.Identifier()); err == nil {
		t.Fatal("closed profile retained native import authority")
	}
}

func TestProfileStoreCorruptRecordIsRetainedAndRefused(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, recordName)
	const corrupt = `{"version":1,"identifier":"not-a-uuid"}`
	if err := os.WriteFile(path, []byte(corrupt), 0600); err != nil {
		t.Fatal(err)
	}
	if p, err := Open(root); err == nil {
		_ = p.Close()
		t.Fatal("corrupt identity silently replaced")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != corrupt {
		t.Fatal("corrupt owned record was overwritten", err)
	}
}

func TestProfileStoreRefusesSymlinkRecordWithoutTouchingTarget(t *testing.T) {
	root, outside := t.TempDir(), filepath.Join(t.TempDir(), "outside")
	const sentinel = "not profile data"
	if err := os.WriteFile(outside, []byte(sentinel), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, recordName)); err != nil {
		t.Fatal(err)
	}
	if p, err := Open(root); err == nil {
		_ = p.Close()
		t.Fatal("foreign symlink accepted as profile identity")
	}
	got, err := os.ReadFile(outside)
	if err != nil || string(got) != sentinel {
		t.Fatal("foreign target changed", err)
	}
}

func TestProfileStoreRecordIsPrivateAndCanonicalAliasSharesLock(t *testing.T) {
	root := t.TempDir()
	p, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	info, err := os.Lstat(filepath.Join(root, recordName))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatal("identity record is not private regular0600", info, err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	if duplicate, err := Open(alias); err == nil {
		_ = duplicate.Close()
		t.Fatal("profile alias bypassed original lifetime lock")
	}
}

func TestProfileStoreCopiedRecordCannotSelectAnotherProfilesStore(t *testing.T) {
	root := t.TempDir()
	p, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, recordName))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, recordName), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if copied, err := Open(other); err == nil {
		_ = copied.Close()
		t.Fatal("copied record allowed independent data directories to share storage")
	}
}
