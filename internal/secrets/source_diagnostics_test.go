package secrets

import (
	"errors"
	"testing"
	"time"
)

func TestSourceMasterKeyLockedDiagnostic(t *testing.T) {
	backend := fake()
	backend.wait = make(chan struct{})
	key := NewMasterKeyCell(KeychainMasterKey{Backend: backend}, 5*time.Millisecond, time.Minute)
	defer func() {
		close(backend.wait)
		key.mu.Lock()
		done := key.done
		key.mu.Unlock()
		if done != nil {
			<-done
		}
	}()
	_, e := key.Fetch(false)
	want := "secret store locked: the macOS Keychain did not answer (locked, or an access prompt is waiting) — unlock it / approve the prompt and retry"
	if !errors.Is(e, ErrLocked) || e.Error() != want {
		t.Fatalf("source locked diagnostic: %v", e)
	}
}
func TestSourceMasterKeyMissingDiagnostic(t *testing.T) {
	key := NewMasterKeyCell(KeychainMasterKey{Backend: fake()}, time.Second, time.Minute)
	_, e := key.Fetch(false)
	want := "secret store: secrets.enc exists but its master key is missing from the Keychain — restore the \"Otto\" Keychain item (picked up within a minute), or use Settings → Secrets → Reset secret store (the unreadable file is moved aside, not deleted)"
	if !errors.Is(e, ErrMissing) || e.Error() != want {
		t.Fatalf("source missing diagnostic: %v", e)
	}
}
