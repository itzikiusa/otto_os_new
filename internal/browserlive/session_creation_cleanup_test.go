package browserlive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type creationCleanupChild struct {
	once sync.Once
	done chan struct{}
}

func (c *creationCleanupChild) Kill() error           { c.once.Do(func() { close(c.done) }); return nil }
func (c *creationCleanupChild) Done() <-chan struct{} { return c.done }
func (c *creationCleanupChild) Wait(ctx context.Context) error {
	select {
	case <-c.done:
		return nil
	default:
	}
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestSessionCreationCleanupDisposesKnownContextAfterCallerCancellationAndAwaitsReply(t *testing.T) {
	ours, peer := net.Pipe()
	conn, events := StartCDP(ours, ours)
	child := &creationCleanupChild{done: make(chan struct{})}
	targetBlocked := make(chan struct{})
	disposeSeen := make(chan map[string]any, 1)
	disposeReply := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(disposeReply) }) }
	peerDone := make(chan struct{})
	go func() {
		defer close(peerDone)
		reader := bufio.NewReader(peer)
		for {
			frame, e := ReadCDPMessage(reader, CDPMaxMessageBytes)
			if e != nil {
				return
			}
			var cmd map[string]any
			if json.Unmarshal(frame, &cmd) != nil {
				return
			}
			method, _ := cmd["method"].(string)
			params, _ := cmd["params"].(map[string]any)
			result := map[string]any{}
			switch method {
			case "Browser.getVersion":
				result["product"] = "Chrome/cleanup-fixture"
			case "Target.createBrowserContext":
				result["browserContextId"] = "known-ephemeral-context"
			case "Browser.setDownloadBehavior":
				if params["browserContextId"] == "known-ephemeral-context" {
					close(targetBlocked)
					continue
				}
			case "Target.disposeBrowserContext":
				disposeSeen <- params
				<-disposeReply
			}
			reply, _ := json.Marshal(map[string]any{"id": cmd["id"], "result": result})
			if _, e = peer.Write(append(reply, 0)); e != nil {
				return
			}
			if method == "Browser.close" {
				_ = child.Kill()
			}
		}
	}()
	t.Cleanup(func() {
		release()
		conn.Shutdown()
		_ = peer.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = conn.Close(ctx)
		select {
		case <-peerDone:
		case <-ctx.Done():
			t.Error("fake CDP peer did not join")
		}
	})
	spec := LaunchSpec{Build: Chrome, UserDataDir: filepath.Join(t.TempDir(), "udd"), Viewport: DefaultViewport()}
	process, e := StartChromeProcess(context.Background(), ProcessKey{Ephemeral: true}, spec, DownloadBlock, filepath.Join(t.TempDir(), "downloads"), ProcessOptions{Launch: func(context.Context, LaunchSpec) (*Launched, error) {
		return &Launched{Child: child, Conn: conn, BrowserEvents: events}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		release()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := process.Shutdown(ctx); e != nil {
			t.Error("process cleanup", e)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	created := make(chan error, 1)
	go func() {
		_, e := CreateLiveSession(ctx, process, OpenParams{TabID: "failed-tab", WorkspaceID: "w", OwnerID: "u", Profile: EphemeralProfile, Viewport: DefaultViewport()}, t.TempDir(), NoopHooks{}, SessionOptions{})
		created <- e
	}()
	select {
	case <-targetBlocked:
	case <-time.After(time.Second):
		t.Fatal("target setup never blocked after known context creation")
	}
	cancel()
	select {
	case params := <-disposeSeen:
		if params["browserContextId"] != "known-ephemeral-context" {
			t.Fatal("wrong context disposed", params)
		}
	case e := <-created:
		t.Fatalf("CreateLiveSession returned before disposing its known context: %v", e)
	case <-time.After(time.Second):
		t.Fatal("dispose command was not queued after request cancellation")
	}
	select {
	case e := <-created:
		t.Fatalf("creation did not await disposal reply: %v", e)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	select {
	case e := <-created:
		if !errors.Is(e, context.Canceled) {
			t.Fatalf("original cancellation error changed: %v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("creation did not finish after dispose reply")
	}
}
