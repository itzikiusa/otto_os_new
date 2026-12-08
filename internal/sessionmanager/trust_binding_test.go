package sessionmanager

import (
	"testing"
)

func TestTrustStoreUsesHomeIsRawCapturedIdentityWithoutFilesystemProbes(t *testing.T) {
	home := t.TempDir()
	r := NewTrustStore(home)
	var absent *TrustStore
	if !r.UsesHome(home) || r.UsesHome(home+"/.") || r.UsesHome(home+"/") || r.UsesHome("") || absent.UsesHome(home) || !NewTrustStore("").UsesHome("") {
		t.Fatal("incorrect captured-home identity")
	}
}
