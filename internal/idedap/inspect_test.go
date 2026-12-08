package idedap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestLocalDelvePausedProjection(t *testing.T) {
	application, adapter := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	t.Cleanup(func() { _ = application.Close(); _ = adapter.Close() })
	deadline, _ := ctx.Deadline()
	_ = application.SetDeadline(deadline)
	_ = adapter.SetDeadline(deadline)
	peer := NewPeer(application, application)
	finished := make(chan error, 1)
	go func() { finished <- peer.Serve(ctx) }()
	served := make(chan error, 1)
	go func() {
		defer adapter.Close()
		reader := bufio.NewReader(adapter)
		for _, variant := range []struct {
			command, argument string
			argumentValue     int64
			reply             string
		}{
			{"threads", "", 0, `{"threads":[{"id":1,"name":"main"}]}`},
			{"stackTrace", "threadId", 1, `{"stackFrames":[{"id":1000,"name":"main.main","source":{"path":"/fixture/main.go"},"line":4,"column":2}]}`},
			{"scopes", "frameId", 1000, `{"scopes":[{"name":"Locals","variablesReference":1001}]}`},
			{"variables", "variablesReference", 1001, `{"variables":[{"name":"value","value":"40","type":"int","variablesReference":0}]}`},
		} {
			request, err := readTestRequest(reader, variant.command)
			if err != nil {
				served <- err
				return
			}
			if variant.argument != "" {
				var args map[string]int64
				if err := json.Unmarshal(request.Arguments, &args); err != nil || args[variant.argument] != variant.argumentValue {
					served <- fmt.Errorf("%s got %s instead of %s=%d", variant.command, request.Arguments, variant.argument, variant.argumentValue)
					return
				}
			}
			ok := true
			if err := writeTestMessage(adapter, Message{
				Type: "response", RequestSeq: request.Seq, Command: request.Command, Success: &ok, Body: json.RawMessage(variant.reply),
			}); err != nil {
				served <- err
				return
			}
		}
		served <- nil
	}()
	info, err := peer.InspectStop(ctx, Message{
		Type: "event", Event: "stopped", Body: json.RawMessage(`{"reason":"breakpoint","threadId":1}`),
	}, 1)
	if err != nil || info.StopSeq != 1 || info.PausedLine == nil || *info.PausedLine != 4 ||
		info.PausedFile == nil || *info.PausedFile != "/fixture/main.go" || len(info.Scopes) != 1 {
		t.Fatalf("paused projection: %+v (%v)", info, err)
	}
	values, err := peer.Variables(ctx, info.Scopes[0].VariablesReference)
	if err != nil || len(values) != 1 || values[0].Name != "value" || values[0].Value != "40" ||
		values[0].Type == nil || *values[0].Type != "int" {
		t.Fatalf("variable projection: %+v (%v)", values, err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	if err := <-finished; !errors.Is(err, io.EOF) {
		t.Fatalf("transport completion: %v", err)
	}
}
