package adoption

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/desktop/profilestore"
)

func TestPreparedRecoveryAdmitsActualOwnedProfileMetadataWithoutAcceptingExtras(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	receiptSHA := p.ReceiptSHA256()
	// This is the real host primitive, after Prepare sealed InitialProfile but
	// before any continuity writer, DATA_READY, child, or native WebKit borrower.
	profile, err := profilestore.Open(p.ProfileDirectory())
	if err != nil {
		t.Fatal(err)
	}
	identifier := profile.Identifier()
	if err = profile.Close(); err != nil {
		t.Fatal(err)
	}
	metadata := filepath.Join(p.ProfileDirectory(), "desktop-webkit-profile.json")
	lock := filepath.Join(p.ProfileDirectory(), "desktop-webkit-profile.lock")
	metadataSHA, lockSHA := fileSHA(t, metadata), fileSHA(t, lock)
	loaded, err := LoadPrepared(context.Background(), f.input.Destination, receiptSHA)
	if err != nil {
		t.Fatal("legitimate real host profile metadata prevented pre-DATA_READY recovery", err)
	}
	if loaded.ReceiptSHA256() != receiptSHA || fileSHA(t, metadata) != metadataSHA || fileSHA(t, lock) != lockSHA {
		t.Fatal("recovery rewrote selected receipt or actual host metadata")
	}
	reopened, err := profilestore.Open(loaded.ProfileDirectory())
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Identifier() != identifier {
		t.Fatal("recovery replaced original selected WebKit UUID")
	}
	if err = reopened.Close(); err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(p.ProfileDirectory(), "not-a-host-metadata-file")
	if err = os.WriteFile(unknown, []byte("unrelated fixture artifact"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadPrepared(context.Background(), f.input.Destination, receiptSHA); err == nil {
		t.Fatal("legitimate metadata admission became blanket extra-file acceptance")
	}
	if err = os.Remove(unknown); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(metadata)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(metadata, []byte("invalid selected host metadata"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadPrepared(context.Background(), f.input.Destination, receiptSHA); err == nil {
		t.Fatal("malformed host metadata accepted as recovery authority")
	}
	if err = os.WriteFile(metadata, raw, 0600); err != nil {
		t.Fatal(err)
	}
	assertSources(t, f)
}
