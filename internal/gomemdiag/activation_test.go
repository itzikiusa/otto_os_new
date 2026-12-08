package gomemdiag

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestAbsentMarkerDoesNotActivateEvenInTaggedHost(t *testing.T) {
	root := t.TempDir()
	owner, err := StartIfEnabled(context.Background(), "daemon", filepath.Join(root, "data"), func(context.Context) Extra { t.Error("disabled observer ran"); return Extra{} })
	if err != nil || owner != nil {
		t.Fatalf("disabled marker activated: %v %v", owner, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("disabled observer wrote: %v %v", entries, err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPresentUnboundMarkerFailsWithoutObservationOutput(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".go-memdiag-enabled"), []byte("wrong marker"), 0600); err != nil {
		t.Fatal(err)
	}
	owner, err := StartIfEnabled(context.Background(), "daemon", filepath.Join(root, "data"), nil)
	if err == nil || owner != nil {
		t.Fatal("unbound marker activated")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("invalid marker produced output: %v %v", entries, err)
	}
}
