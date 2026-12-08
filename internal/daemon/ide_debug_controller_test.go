package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/filesystemhttp"
	"otto/internal/idedap"
	"otto/internal/identity"
	"otto/internal/lsp"
)

type fixtureLocalDebugAuthority struct{}

func (fixtureLocalDebugAuthority) AuthorizeLocalDebug(_ context.Context, _ identity.User, root, program, cwd string, paths []string) (filesystemhttp.IDELocalDebugGrant, error) {
	return filesystemhttp.IDELocalDebugGrant{Root: root, Program: program, CWD: cwd, BreakpointPaths: paths}, nil
}

func TestLocalDebugControllerOwnsStopIndependentOfHTTPAndAppCancellation(t *testing.T) {
	limit, cancelLimit := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelLimit()
	app, cancelApp := context.WithCancel(context.Background())
	defer cancelApp()
	req, cancelReq := context.WithCancel(limit)
	defer cancelReq()

	host, adapter := net.Pipe()
	t.Cleanup(func() { host.Close(); adapter.Close() })
	deadline, _ := limit.Deadline()
	_ = host.SetDeadline(deadline)
	_ = adapter.SetDeadline(deadline)
	done := make(chan error, 1)
	go func() { done <- scriptedLocalControllerAdapter(adapter) }()
	var launches, cleanup atomic.Int32
	c := &localDebugController{life: app, authority: fixtureLocalDebugAuthority{}, delve: "/tools/dlv", environment: []string{},
		prepare: func(_ context.Context, _ context.Context, _ auth.Context, _ localDelvePlan) (*localDelveLaunch, error) {
			return &localDelveLaunch{
				start: func(context.Context) (localDelvePipes, error) {
					launches.Add(1)
					return localDelvePipes{host, host, io.NopCloser(strings.NewReader("{\"ready\":true,\"pid\":42}\n"))}, nil
				},
				close: func(context.Context) error { cleanup.Add(1); return host.Close() },
			}, nil
		},
	}
	root := auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}}
	start, err := c.Start(req, root, localDebugStart{Root: "/fixture", Program: "/fixture/bin", CWD: "/fixture"})
	if err != nil || start.State != "starting" {
		t.Fatalf("initial response: %+v %v", start, err)
	}
	cancelReq()
	snap := start
	for snap.State == "starting" {
		snap, err = c.NextSnapshot(limit, root, start.ID, snap.Revision)
		if err != nil {
			t.Fatal(err)
		}
	}
	if snap.State != "running" {
		t.Fatalf("HTTP cancellation affected launch: %+v", snap)
	}
	withheld := auth.WithRequestCredential(limit, auth.RequestCredential{RootWithheld: true})
	if _, err := c.Stop(withheld, root, start.ID); err == nil {
		t.Fatal("restricted root credential stopped debugger")
	}
	wait, cancelWait := context.WithCancel(limit)
	cancelWait()
	if _, err := c.NextSnapshot(wait, root, start.ID, snap.Revision); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := c.Start(limit, root, localDebugStart{Root: "/fixture", Program: "/fixture/bin", CWD: "/fixture"}); err == nil {
		t.Fatal("second process admitted while first owns the session")
	}
	cancelApp()
	terminal, err := c.NextSnapshot(limit, root, start.ID, snap.Revision)
	if err != nil || terminal.State != "terminated" {
		t.Fatalf("terminal response: %+v %v", terminal, err)
	}
	if _, err := c.NextSnapshot(limit, root, start.ID, terminal.Revision); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if err := c.Close(limit); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if launches.Load() != 1 || cleanup.Load() != 1 {
		t.Fatalf("launches=%d cleanup=%d", launches.Load(), cleanup.Load())
	}
}

func scriptedLocalControllerAdapter(conn net.Conn) error {
	read := bufio.NewReader(conn)
	take := func(command string) (idedap.Message, error) {
		data, err := lsp.ReadMessage(read)
		if err != nil {
			return idedap.Message{}, err
		}
		var msg idedap.Message
		if json.Unmarshal(data, &msg) != nil || msg.Command != command {
			return idedap.Message{}, fmt.Errorf("expected %q, got %s", command, data)
		}
		return msg, nil
	}
	send := func(msg idedap.Message) error {
		b, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		return lsp.WriteMessage(conn, b)
	}
	respond := func(m idedap.Message, body string) error {
		ok := true
		return send(idedap.Message{Type: "response", RequestSeq: m.Seq, Command: m.Command, Success: &ok, Body: json.RawMessage(body)})
	}

	init, err := take("initialize")
	if err != nil {
		return err
	}
	if err = respond(init, `{"supportsConfigurationDoneRequest":true}`); err != nil {
		return err
	}
	launch, err := take("launch")
	if err != nil {
		return err
	}
	if err = send(idedap.Message{Type: "event", Event: "initialized"}); err != nil {
		return err
	}
	config, err := take("configurationDone")
	if err != nil {
		return err
	}
	if err = respond(config, ""); err != nil {
		return err
	}
	if err = respond(launch, ""); err != nil {
		return err
	}
	stop, err := take("disconnect")
	if err != nil {
		return err
	}
	var args struct {
		TerminateDebuggee bool `json:"terminateDebuggee"`
	}
	if json.Unmarshal(stop.Arguments, &args) != nil || !args.TerminateDebuggee {
		return errors.New("Stop did not ask Delve to kill the debuggee")
	}
	return respond(stop, "")
}
