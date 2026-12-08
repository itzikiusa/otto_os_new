package browserlive

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"
)

func runtimeWithFakeLaunch(t *testing.T, change func(*RuntimeOptions)) *LiveRuntime {
	t.Helper()
	return runtimeFixture(t, func(options *RuntimeOptions) {
		binary := options.DataDir + "/fixture-browser"
		if e := os.WriteFile(binary, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
		options.LookupEnv = func(key string) (string, bool) {
			if key == ChromeBinaryEnvironment {
				return binary, true
			}
			return "", false
		}
		options.StartProxy = func(ctx context.Context) (*GuardProxy, error) {
			return StartGuardProxyWithIO(ctx, nil, &runtimeListener{done: make(chan struct{})}, nil)
		}
		options.StartProcess = func(ctx context.Context, key ProcessKey, spec LaunchSpec, policy DownloadPolicy, dir string, processOptions ProcessOptions) (*ChromeProcess, error) {
			rig := newRuntimeCDPRig(t)
			processOptions.Launch = func(context.Context, LaunchSpec) (*Launched, error) {
				return &Launched{Child: rig.child, Conn: rig.conn, BrowserEvents: rig.events}, nil
			}
			return StartChromeProcess(ctx, key, spec, policy, dir, processOptions)
		}
		if change != nil {
			change(options)
		}
	})
}
func TestRuntimeProfilePoolCapEvictionAndReuse(t *testing.T) {
	runtime := runtimeWithFakeLaunch(t, nil)
	var sessions []*LiveSession
	for i := 0; i < 4; i++ {
		p := fixtureOpenParams()
		p.TabID = "tab" + strconv.Itoa(i)
		p.Profile = "profile" + strconv.Itoa(i)
		session, created, e := runtime.Open(context.Background(), p)
		if e != nil || !created {
			t.Fatal(i, e)
		}
		sessions = append(sessions, session)
	}
	extra := fixtureOpenParams()
	extra.TabID = "extra"
	extra.Profile = "extra"
	_, _, e := runtime.Open(context.Background(), extra)
	var live *LiveError
	if !errors.As(e, &live) || live.Kind != LiveConflict {
		t.Fatal(e)
	}
	if !runtime.Close(context.Background(), sessions[0].TabID, "closed") {
		t.Fatal("close missing")
	}
	replacement, created, e := runtime.Open(context.Background(), extra)
	if e != nil || !created || !replacement.IsLive() {
		t.Fatal(created, e)
	}
	if status := runtime.Status(); status.Processes != 4 || status.Sessions != 4 {
		t.Fatal(status)
	}
	shared := extra
	shared.TabID = "shared-profile"
	if _, created, e = runtime.Open(context.Background(), shared); e != nil || !created {
		t.Fatal(created, e)
	}
	if status := runtime.Status(); status.Processes != 4 || status.Sessions != 5 {
		t.Fatal(status)
	}
}
func TestRuntimeEphemeralPoolSharesProcessAndEnforcesSessionCap(t *testing.T) {
	runtime := runtimeWithFakeLaunch(t, func(options *RuntimeOptions) { options.Settings.MaxSessions = 2 })
	first, _, e := runtime.Open(context.Background(), fixtureOpenParams())
	if e != nil {
		t.Fatal(e)
	}
	other := fixtureOpenParams()
	other.TabID = "other"
	other.OwnerID = "other-owner"
	other.WorkspaceID = "other-workspace"
	if _, _, e = runtime.Open(context.Background(), other); e != nil {
		t.Fatal(e)
	}
	if status := runtime.Status(); status.Processes != 1 || status.Sessions != 2 {
		t.Fatal(status)
	}
	extra := other
	extra.TabID = "third"
	_, _, e = runtime.Open(context.Background(), extra)
	var live *LiveError
	if !errors.As(e, &live) || live.Kind != LiveTooMany || live.Limit != 2 {
		t.Fatal(e)
	}
	same, created, e := runtime.Open(context.Background(), fixtureOpenParams())
	if e != nil || created || same != first {
		t.Fatal("reattach incorrectly hit session limit", e)
	}
}
func TestRuntimeIdleSessionThenEmptyProcessSweep(t *testing.T) {
	var clockMu sync.Mutex
	clock := time.Now()
	now := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	advance := func(by time.Duration) { clockMu.Lock(); clock = clock.Add(by); clockMu.Unlock() }
	runtime := runtimeWithFakeLaunch(t, func(options *RuntimeOptions) {
		options.Now = now
		options.SessionOptions.Now = now
		options.ProcessOptions.Now = now
		options.Settings.IdleTimeoutSecs = 60
	})
	session, _, e := runtime.Open(context.Background(), fixtureOpenParams())
	if e != nil {
		t.Fatal(e)
	}
	advance(60 * time.Second)
	if e = runtime.Sweep(context.Background()); e != nil {
		t.Fatal(e)
	}
	if runtime.Session(session.TabID) != nil || session.IsLive() {
		t.Fatal("idle session survived")
	}
	if status := runtime.Status(); status.Processes != 1 || status.Sessions != 0 {
		t.Fatal("newly empty process reaped too early", status)
	}
	advance(60 * time.Second)
	if e = runtime.Sweep(context.Background()); e != nil {
		t.Fatal(e)
	}
	if status := runtime.Status(); status.Processes != 0 {
		t.Fatal("empty process survived idle bound", status)
	}
}
