package usage

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"sync"
	"testing"
	"testing/synctest"

	"otto/internal/usage/ownedtool"
)

type installerJoinFixture struct {
	entered chan struct{}
	release <-chan struct{}
}

func (f installerJoinFixture) Join(ctx context.Context) error {
	close(f.entered)
	<-f.release
	return ctx.Err()
}

type installerLifetimeFixture struct {
	entered chan struct{}
	release <-chan struct{}
}

func (f installerLifetimeFixture) Install(ctx context.Context, dir string) (InstallOutput, error) {
	cmd := exec.Command("/nonexistent-private-installer-no-native-launch")
	cmd.Dir = dir
	return installOwned(ctx, cmd, func(cmd *exec.Cmd) error {
		_, err := io.WriteString(cmd.Stderr, "original installer output")
		return err
	}, func(*exec.Cmd) ownedtool.Waiter { return installerJoinFixture{f.entered, f.release} })
}

func TestActualInstallerCallHoldsEngineMutexUntilOwnedJoinAfterCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		entered, release := make(chan struct{}), make(chan struct{})
		var closeRelease sync.Once
		defer closeRelease.Do(func() { close(release) })
		e := &Engine{ctx: context.Background(), dir: t.TempDir(), options: EngineOptions{Installer: &InstallOptions{Runner: installerLifetimeFixture{entered, release}}}}
		done := make(chan error, 1)
		go func() { _, err := e.InstallClickHouse(ctx); done <- err }()
		<-entered
		cancel()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("installer returned before original join")
		default:
		}
		if e.install.TryLock() {
			e.install.Unlock()
			t.Fatal("installer mutex released before original join")
		}
		closeRelease.Do(func() { close(release) })
		synctest.Wait()
		if err := <-done; err == nil {
			t.Fatal("original cancellation lost")
		}
		if !e.install.TryLock() {
			t.Fatal("joined installer did not release its mutex")
		}
		e.install.Unlock()
	})
}

func TestActualInstallerCaptureRemainsBorrowedUntilJoinAndPreservesError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		entered, release := make(chan struct{}), make(chan struct{})
		var closeRelease sync.Once
		defer closeRelease.Do(func() { close(release) })
		cmd := exec.Command("/nonexistent-private-installer-no-native-launch")
		done := make(chan error, 1)
		go func() {
			_, err := installOwned(ctx, cmd, func(*exec.Cmd) error { return nil }, func(*exec.Cmd) ownedtool.Waiter { return installerJoinFixture{entered, release} })
			done <- err
		}()
		<-entered
		cancel()
		if _, err := io.WriteString(cmd.Stderr, "late borrowed output before positive join"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("installer released borrowed capture before join")
		default:
		}
		closeRelease.Do(func() { close(release) })
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}
