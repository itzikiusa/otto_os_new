package idedap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestStartLocalDelveDefersLaunchReplyAndKeepsPrimaryRefusal(t *testing.T) {
	for _, scenario := range []string{"configured", "source-built", "launch-refused", "configuration-refused"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			p, adapter, finished := testLocalDelvePeer(t, ctx)
			defer adapter.Close()
			seen := make(chan error, 1)
			stoppedReduced := make(chan struct{})

			var events []string
			plan := DelveLaunchPlan{
				Root: "/fixture", Program: "/fixture/child", CWD: "/fixture", Args: []string{"hello"},
				Breakpoints: []DelveBreakpoint{{Path: "/fixture/z.go", Line: 7}, {Path: "/fixture/a.go", Line: 4}},
			}
			wantExecutable := plan.Program
			if scenario == "source-built" {
				plan.Program = "/fixture/main.go"
				plan.BuiltGoDirectory = "/private/tmp/otto-dlv-fixture"
				wantExecutable = filepath.Join(plan.BuiltGoDirectory, DelveGoBuildFilename)
			}
			go func() { seen <- testLocalDelveDialogue(ctx, adapter, scenario, wantExecutable, stoppedReduced) }()
			got, err := p.StartLocalDelve(ctx, plan, func(event Message) {
				events = append(events, event.Event)
				if event.Event == "stopped" {
					close(stoppedReduced)
				}
			})
			switch scenario {
			case "configured", "source-built":
				if err != nil || len(got.Breakpoints) != 2 || got.Breakpoints[0].Path != "/fixture/a.go" {
					t.Fatalf("successful configuration: %+v, %v", got, err)
				}
			case "launch-refused":
				if err == nil || err.Error() != "Debug target launch failed" {
					t.Fatalf("late launch refusal was masked: %v", err)
				}
			case "configuration-refused":
				if err == nil || err.Error() != "configurationDone failed: secondary refusal" {
					t.Fatalf("configuration refusal was lost: %v", err)
				}
			}
			if !slices.Equal(events, []string{"initialized", "output", "stopped"}) {
				t.Fatalf("startup notices out of order or lost: %v", events)
			}
			if _, err := p.StartLocalDelve(ctx, plan, func(Message) {}); !errors.Is(err, ErrDelveAlreadyStarted) {
				t.Fatalf("same peer admitted launch replay: %v", err)
			}
			if err := <-seen; err != nil {
				t.Fatal(err)
			}
			_ = adapter.Close()
			<-finished
		})
	}
}

func TestStartLocalDelveCancellationAbandonsPendingLaunch(t *testing.T) {
	outer, cancelOuter := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelOuter()
	ctx, cancel := context.WithCancel(outer)
	defer cancel()
	p, adapter, finished := testLocalDelvePeer(t, outer)
	seen := make(chan error, 1)
	go func() {
		r := bufio.NewReader(adapter)
		init, err := readTestRequest(r, "initialize")
		if err == nil {
			err = replyLocalDelve(adapter, init, true, "", `{"supportsConfigurationDoneRequest":true}`)
		}
		if err == nil {
			_, err = readTestRequest(r, "launch")
		}
		cancel()
		seen <- err
	}()
	plan := DelveLaunchPlan{Root: "/fixture", Program: "/fixture/child", CWD: "/fixture"}
	if _, err := p.StartLocalDelve(ctx, plan, func(Message) {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation was lost: %v", err)
	}
	if err := <-seen; err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	pending := len(p.pending)
	p.mu.Unlock()
	if pending != 0 {
		t.Fatalf("canceled startup left %d pending requests", pending)
	}
	_ = adapter.Close()
	<-finished
}

func TestStartLocalDelveRejectsPathsOutsideRootBeforeSending(t *testing.T) {
	for _, bad := range []string{"/fixture-other/b.go", "/fixture/src/../../secret.go", "file:///fixture/b.go", "/fixture"} {
		p := NewPeer(nil, nil) // A send would panic.
		plan := DelveLaunchPlan{Root: "/fixture", Program: "/fixture/child", CWD: "/fixture",
			Breakpoints: []DelveBreakpoint{{Path: bad, Line: 4}}}
		if _, err := p.StartLocalDelve(context.Background(), plan, func(Message) {}); err == nil {
			t.Fatalf("accepted out-of-scope breakpoint: %q", bad)
		}
	}
}

func testLocalDelvePeer(t *testing.T, ctx context.Context) (*Peer, net.Conn, <-chan error) {
	t.Helper()
	host, adapter := net.Pipe()
	t.Cleanup(func() { _ = host.Close(); _ = adapter.Close() })
	deadline, _ := ctx.Deadline()
	_ = host.SetDeadline(deadline)
	_ = adapter.SetDeadline(deadline)
	p := NewPeer(host, host)
	finished := make(chan error, 1)
	go func() { finished <- p.Serve(ctx) }()
	return p, adapter, finished
}

func replyLocalDelve(w io.Writer, req Message, ok bool, message, body string) error {
	return writeTestMessage(w, Message{Type: "response", Command: req.Command, RequestSeq: req.Seq,
		Success: &ok, Error: message, Body: json.RawMessage(body)})
}

func testLocalDelveDialogue(ctx context.Context, adapter net.Conn, scenario, wantExecutable string, stoppedReduced <-chan struct{}) error {
	r := bufio.NewReader(adapter)
	init, err := readTestRequest(r, "initialize")
	if err != nil {
		return err
	}
	if err = replyLocalDelve(adapter, init, true, "", `{"supportsConfigurationDoneRequest":true}`); err != nil {
		return err
	}
	launch, err := readTestRequest(r, "launch")
	if err != nil {
		return err
	}
	var gotLaunch struct {
		Mode, Program, CWD string
		Args               []string
	}
	if json.Unmarshal(launch.Arguments, &gotLaunch) != nil || gotLaunch.Mode != "exec" ||
		gotLaunch.CWD != "/fixture" || gotLaunch.Program != wantExecutable || !slices.Equal(gotLaunch.Args, []string{"hello"}) {
		return fmt.Errorf("unexpected Delve launch: %s", launch.Arguments)
	}
	if err = writeTestMessage(adapter, Message{Type: "event", Event: "initialized"}); err != nil {
		return err
	}
	if err = writeTestMessage(adapter, Message{Type: "event", Event: "output"}); err != nil {
		return err
	}
	var files []string
	for _, wanted := range []int{4, 7} {
		request, err := readTestRequest(r, "setBreakpoints")
		if err != nil {
			return err
		}
		var got struct {
			Source      struct{ Path string }
			Breakpoints []struct{ Line int }
		}
		if json.Unmarshal(request.Arguments, &got) != nil || len(got.Breakpoints) != 1 || got.Breakpoints[0].Line != wanted {
			return fmt.Errorf("invalid breakpoint request: %s", request.Arguments)
		}
		files = append(files, got.Source.Path)
		if err := replyLocalDelve(adapter, request, true, "", `{"breakpoints":[]}`); err != nil {
			return err
		}
	}
	if !slices.Equal(files, []string{"/fixture/a.go", "/fixture/z.go"}) {
		return fmt.Errorf("incorrect source order: %v", files)
	}
	config, err := readTestRequest(r, "configurationDone")
	if err != nil {
		return err
	}
	if err := writeTestMessage(adapter, Message{Type: "event", Event: "stopped"}); err != nil {
		return err
	}
	select {
	case <-stoppedReduced:
	case <-ctx.Done():
		return ctx.Err()
	}
	switch scenario {
	case "configured", "source-built":
		if err := replyLocalDelve(adapter, config, true, "", ""); err != nil {
			return err
		}
		return replyLocalDelve(adapter, launch, true, "", "")
	case "launch-refused":
		if err := replyLocalDelve(adapter, launch, false, "", ""); err != nil {
			return err
		}
		// The primary refusal may already end startup while this is being read.
		return replyLocalDelve(adapter, config, false, "secondary refusal", "")
	default:
		err := replyLocalDelve(adapter, config, false, "secondary refusal", "")
		_ = adapter.Close()
		return err
	}
}
