package browserlive

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestInstallWireSourceDefaultsAndPins(t *testing.T) {
	p := Pin{Build: Chrome, Version: "fixture", Platform: "mac-arm64", SHA256: strings.Repeat("a", 64), Size: 3, Exe: "bundle/exe"}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	j := NewInstallJob(p, at)
	if j.Build != Chrome || j.Version != "fixture" || j.State != InstallDownloading || j.ReceivedBytes != 0 || j.TotalBytes == nil || *j.TotalBytes != 3 || j.Error != nil || j.FinishedAt != nil || j.StartedAt != "2026-01-02T03:04:05+00:00" {
		t.Fatal(j)
	}
	if !InstallInstalled.Terminal() || !InstallFailed.Terminal() || InstallDownloading.Terminal() {
		t.Fatal("state terminal")
	}
	if got := EffectiveSHA256(p, "bad"); got == nil || *got != p.SHA256 {
		t.Fatal(got)
	}
	p.SHA256 = ""
	if EffectiveSHA256(p, "bad") != nil {
		t.Fatal("bad pin")
	}
	if got := EffectiveSHA256(p, " "+strings.Repeat("A", 64)+" "); got == nil || *got != strings.Repeat("a", 64) {
		t.Fatal(got)
	}
}
func TestInstallResolveAuthoritativeAndCompleteMarker(t *testing.T) {
	root := t.TempDir()
	p := Pin{Build: Chrome, Version: "fixture", Exe: "bundle/exe"}
	bin := ManagedExecutable(root, p)
	if err := os.MkdirAll(BuildDirectory(root, p)+"/bundle", 0700); err != nil {
		t.Fatal(err)
	}
	if e := os.WriteFile(bin, []byte("ordinary"), 0600); e != nil {
		t.Fatal(e)
	}
	if IsInstalled(root, p) {
		t.Fatal("half extracted")
	}
	if e := os.WriteFile(BuildDirectory(root, p)+"/"+InstalledMarker, []byte("pin"), 0600); e != nil {
		t.Fatal(e)
	}
	if !IsInstalled(root, p) {
		t.Fatal("installed")
	}
	missing := root + "/missing"
	if got, _ := ResolveBinaryWith(root, p, &missing); got != nil {
		t.Fatal("override silently fell back")
	}
	empty := "  "
	if got, source := ResolveBinaryWith(root, p, &empty); got == nil || *got != bin || source != BinaryManaged {
		t.Fatal(got, source)
	}
	if got, source := ResolveBinaryWith(root, p, &bin); got == nil || *got != bin || source != BinaryEnvironment {
		t.Fatal(got, source)
	}
}
