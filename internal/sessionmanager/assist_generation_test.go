package sessionmanager

import (
	"context"
	"errors"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

func TestOwnedRetirementNeverKillsReplacementOrMutatesItsStatus(t *testing.T) {
	for _, retireReplacement := range []bool{false, true} {
		t.Run(map[bool]string{false: "live-replacement", true: "replacement-already-retired"}[retireReplacement], func(t *testing.T) {
			m, repo, _, ws := fixture(t)
			row := shell(t, m, ws, "while IFS= read -r line; do :; done")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			original, err := m.CaptureSessionRetirement(ctx, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			_, err = m.Restart(ctx, row.ID, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{{"HOME", ws.RootPath}}})
			if err != nil {
				t.Fatal(err)
			}
			replacement := m.LiveHandle(row.ID)
			if replacement == nil || replacement == original.original {
				t.Fatal("no actual replacement")
			}
			if retireReplacement {
				if err = m.KillSession(ctx, row.ID); err != nil {
					t.Fatal(err)
				}
				if _, err = replacement.Wait(ctx); err != nil {
					t.Fatal(err)
				}
			}
			before, err := repo.Get(ctx, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			err = m.RetireOwnedSession(ctx, original, false)
			var domain core.Error
			if !errors.As(err, &domain) || domain.Kind != core.Conflict {
				t.Fatal("replacement generation accepted", err)
			}
			after, err := repo.Get(ctx, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.Status != before.Status {
				t.Fatal("stale owner changed replacement status", before.Status, after.Status)
			}
			if !retireReplacement && (m.LiveHandle(row.ID) != replacement || replacement.HasExited()) {
				t.Fatal("replacement was killed")
			}
		})
	}
}
func TestOriginalRetirementStatusRemainsIdempotentAndResumable(t *testing.T) {
	m, repo, _, ws := fixture(t)
	row := shell(t, m, ws, "while IFS= read -r line; do :; done")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cap, err := m.CaptureSessionRetirement(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.RetireOwnedSession(ctx, cap, true); err != nil {
		t.Fatal(err)
	}
	saved, err := repo.Get(ctx, row.ID)
	if err != nil || saved.Status != sessionmodel.Reconnectable {
		t.Fatal(saved.Status, err)
	}
	if err = m.RetireOwnedSession(ctx, cap, false); err != nil {
		t.Fatal(err)
	}
	if err = m.RetireOwnedSession(ctx, cap, false); err != nil {
		t.Fatal(err)
	}
	saved, err = repo.Get(ctx, row.ID)
	if err != nil || saved.Status != sessionmodel.Exited {
		t.Fatal(saved.Status, err)
	}
	if !cap.Joined() {
		t.Fatal("original wait receipt absent")
	}
}

func TestOwnedRetirementLeaseExcludesRestartUntilFilesystemOwnerReleases(t *testing.T) {
	m, _, _, ws := fixture(t)
	row := shell(t, m, ws, "while IFS= read -r line; do :; done")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cap, err := m.CaptureSessionRetirement(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := m.AcquireOwnedRetirement(ctx, cap)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	if err = lease.Retire(ctx, false); err != nil {
		t.Fatal(err)
	}
	entered, done := make(chan struct{}), make(chan error, 1)
	go func() {
		close(entered)
		_, err := m.Restart(ctx, row.ID, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{{"HOME", ws.RootPath}}})
		done <- err
	}()
	<-entered
	select {
	case err := <-done:
		t.Fatal("replacement entered private filesystem retirement lease", err)
	case <-time.After(30 * time.Millisecond):
	}
	lease.Release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("legacy restart after release changed", err)
		}
	case <-ctx.Done():
		t.Fatal("released lease stranded restart")
	}
	if err = lease.Retire(ctx, false); err == nil {
		t.Fatal("released lease mutated a replacement")
	}
}
