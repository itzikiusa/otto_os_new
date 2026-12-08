package usage

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type actionInstallerFixture struct {
	entered chan context.Context
	release <-chan struct{}
	starts  *atomic.Int32
}

func (f actionInstallerFixture) Install(ctx context.Context, _ string) (InstallOutput, error) {
	f.starts.Add(1)
	f.entered <- ctx
	<-f.release
	return InstallOutput{}, ctx.Err()
}

type actionTransportFixture struct{}

func (actionTransportFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

func actionEngineFixture(t *testing.T) *Engine {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	return &Engine{ctx: ctx, cancel: cancel, dir: t.TempDir()}
}

func TestActualEngineCloseJoinsInstallerAndClosesAdmissionBeforeNewLaunch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := actionEngineFixture(t)
		entered, release := make(chan context.Context, 1), make(chan struct{})
		var once sync.Once
		defer once.Do(func() { close(release) })
		var starts atomic.Int32
		e.options.Installer = &InstallOptions{Runner: actionInstallerFixture{entered, release, &starts}}
		actionDone := make(chan error, 1)
		go func() { _, err := e.InstallClickHouse(context.Background()); actionDone <- err }()
		actionCtx := <-entered
		closeDone := make(chan error, 1)
		go func() { closeDone <- e.Close() }()
		<-actionCtx.Done()
		synctest.Wait()
		select {
		case <-closeDone:
			t.Fatal("Engine.Close returned while installer remained unjoined")
		default:
		}
		select {
		case <-actionDone:
			t.Fatal("installer returned before fixture join")
		default:
		}
		if !e.mu.TryLock() {
			t.Fatal("engine lock held while waiting for action")
		}
		e.mu.Unlock()
		if !e.reinit.TryLock() {
			t.Fatal("reinit lock held while waiting for action")
		}
		e.reinit.Unlock()
		if _, err := e.InstallClickHouse(context.Background()); err == nil || starts.Load() != 1 {
			t.Fatal("closed admission launched installer", err, starts.Load())
		}
		once.Do(func() { close(release) })
		synctest.Wait()
		if err := <-actionDone; err == nil {
			t.Fatal("engine cancellation lost")
		}
		if err := <-closeDone; err != nil {
			t.Fatal(err)
		}
	})
}

func TestActualEngineCloseJoinsCcusageAndRejectsFurtherDiscovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := actionEngineFixture(t)
		chctx, chcancel := context.WithCancel(e.ctx)
		e.ch = &ClickHouse{http: &http.Client{Transport: actionTransportFixture{}}, endpoint: "http://private.invalid", now: time.Now, lifetime: chctx, cancel: chcancel}
		entered, release := make(chan context.Context, 1), make(chan struct{})
		var once sync.Once
		defer once.Do(func() { close(release) })
		var finds, runs atomic.Int32
		e.options.CCUsage = &CCUsageOptions{FindNPX: func() string { finds.Add(1); return "no-native-private-fixture" }, Run: func(ctx context.Context, _ string, _ []string) (json.RawMessage, error) {
			runs.Add(1)
			entered <- ctx
			<-release
			return nil, ctx.Err()
		}}
		actionDone := make(chan CcusageCheck, 1)
		go func() { actionDone <- e.CcusageCheck(context.Background(), 1) }()
		actionCtx := <-entered
		closeDone := make(chan error, 1)
		go func() { closeDone <- e.Close() }()
		<-actionCtx.Done()
		synctest.Wait()
		select {
		case <-closeDone:
			t.Fatal("Engine.Close returned while ccusage remained unjoined")
		default:
		}
		if !e.mu.TryLock() {
			t.Fatal("engine lock held while waiting for ccusage")
		}
		e.mu.Unlock()
		out := e.CcusageCheck(context.Background(), 1)
		if out.Error == nil || out.Ran || finds.Load() != 1 || runs.Load() != 1 {
			t.Fatal("closed admission discovered/launched npx", out, finds.Load(), runs.Load())
		}
		once.Do(func() { close(release) })
		synctest.Wait()
		if out := <-actionDone; out.Error == nil {
			t.Fatal("engine cancellation lost", out)
		}
		if err := <-closeDone; err != nil {
			t.Fatal(err)
		}
	})
}
