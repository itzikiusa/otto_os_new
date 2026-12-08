//go:build unix

package mutation

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMutationUnknownAfterUnverifiedCommit(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "calls")
	script := `#!/bin/sh
echo "$1" >> "$OTTO_TEST_GIT_CALLS"
case "$1" in
commit) exit 0 ;;
rev-parse) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OTTO_TEST_GIT_CALLS", log)
	t.Setenv("PATH", bin)
	req := request{Operation: "commit", Path: t.TempDir(), Message: "fixture"}
	cmd, err := mutationCommand(req)
	if err != nil {
		t.Fatal(err)
	}
	if got := runMutation(context.Background(), req, cmd); got.Outcome != "unknown" || got.SHA != "" {
		t.Fatalf("unverified commit outcome: %+v", got)
	}
	if calls, err := os.ReadFile(log); err != nil || string(calls) != "commit\nrev-parse\n" {
		t.Fatalf("expected one write followed by one verification, got %q: %v", calls, err)
	}
}

func TestMutationUnknownAfterDeadline(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec /bin/sleep 5\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	req := request{Operation: "stage", Path: t.TempDir(), Paths: []string{"fixture"}}
	cmd, err := mutationCommand(req)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if got := runMutation(ctx, req, cmd); got.Outcome != "unknown" || time.Since(start) > 2*time.Second {
		t.Fatalf("deadline outcome after %s: %+v", time.Since(start), got)
	}
}
