package browserlive

import (
	"strings"
	"testing"
)

func TestInstallPinsCoverBothBuildsSource(t *testing.T) {
	for _, build := range []ChromeBuild{Chrome, ChromeHeadlessShell} {
		p, ok := PinFor(build, "mac-arm64")
		if !ok || p.Version != CFTVersion {
			t.Fatal(p, ok)
		}
		if !strings.HasPrefix(p.URL, "https://storage.googleapis.com/chrome-for-testing-public/") || !strings.Contains(p.URL, CFTVersion) {
			t.Fatal(p)
		}
		if p.Size <= 50000000 || p.Size >= MaxInstallDownloadBytes || !validSHA256(p.SHA256) {
			t.Fatal(p)
		}
	}
	if _, ok := PinFor(Chrome, "linux64"); ok {
		t.Fatal("unverified platform pin")
	}
	pins := VerifiedStablePins()
	pins[0].SHA256 = "mutated"
	if p, _ := PinFor(Chrome, "mac-arm64"); p.SHA256 == "mutated" {
		t.Fatal("mutable published pin catalog")
	}
}
func TestInstallPinCatalogMatchesRootVerifiedCurrentStableReceipt(t *testing.T) {
	chrome, _ := PinFor(Chrome, "mac-arm64")
	shell, _ := PinFor(ChromeHeadlessShell, "mac-arm64")
	if chrome.Version != "156.0.8078.47" || chrome.Size != 194932023 || chrome.SHA256 != "ad7f2b49a4dc679af286b1b1b386670d93ca7868079f69012d21ba0ac8293df3" {
		t.Fatal(chrome)
	}
	if shell.Version != "156.0.8078.47" || shell.Size != 103927850 || shell.SHA256 != "2fd1c09a3e1ebde9e69e6aba92f1dd3f21ad247b55d9bf66e39213ff4205436d" {
		t.Fatal(shell)
	}
}
