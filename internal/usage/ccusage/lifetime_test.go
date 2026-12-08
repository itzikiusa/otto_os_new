package ccusage

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"otto/internal/usage/ownedtool"
)

type ccusageJoinFixture struct {
	entered chan struct{}
	release <-chan struct{}
}

func (f ccusageJoinFixture) Join(ctx context.Context) error {
	close(f.entered)
	<-f.release
	return ctx.Err()
}

func TestActualCcusageCallerRetainsStackUntilJoinAndPreservesParentCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		entered, release := make(chan struct{}), make(chan struct{})
		var closeRelease sync.Once
		defer closeRelease.Do(func() { close(release) })
		done := make(chan error, 1)
		go func() {
			_, err := runOwned(parent, "/nonexistent-private-npx-no-native-launch", nil, time.Hour, func(cmd *exec.Cmd) error { _, err := io.WriteString(cmd.Stdout, "{}"); return err }, func(*exec.Cmd) ownedtool.Waiter { return ccusageJoinFixture{entered, release} })
			done <- err
		}()
		<-entered
		cancel()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("ccusage returned before original join")
		default:
		}
		closeRelease.Do(func() { close(release) })
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.Canceled) || err.Error() != "could not run npx: context canceled" {
			t.Fatal(err)
		}
	})
}

func TestActualCcusageTimeoutCannotReleaseStackBeforeJoin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var closeRelease sync.Once
		defer closeRelease.Do(func() { close(release) })
		done := make(chan error, 1)
		go func() {
			_, err := runOwned(context.Background(), "/nonexistent-private-npx-no-native-launch", nil, time.Second, func(cmd *exec.Cmd) error { _, err := io.WriteString(cmd.Stdout, "{}"); return err }, func(*exec.Cmd) ownedtool.Waiter { return ccusageJoinFixture{entered, release} })
			done <- err
		}()
		<-entered
		time.Sleep(2 * time.Second)
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("ccusage timeout released unjoined original child")
		default:
		}
		closeRelease.Do(func() { close(release) })
		synctest.Wait()
		if err := <-done; err == nil || err.Error() != "ccusage timed out after 1s" {
			t.Fatal(err)
		}
	})
}
