package daemon

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"otto/internal/auth"
	"otto/internal/identity"
)

func TestLocalDelveWorkerStartRefusalDoesNotReplay(t *testing.T) {
	launches := 0
	denied := &localDelveLaunch{
		start: func(context.Context) (localDelvePipes, error) {
			launches++
			return localDelvePipes{
				diagnostics: io.NopCloser(strings.NewReader("{\"ready\":false,\"error\":\"failed to listen\"}\n")),
			}, nil
		},
	}
	if _, err := denied.Start(context.Background()); err == nil || err.Error() != "failed to listen" {
		t.Fatalf("startup refusal was lost: %v", err)
	}
	if _, err := denied.Start(context.Background()); !errors.Is(err, errLocalDelveAlreadyStarted) {
		t.Fatalf("replay was admitted: %v", err)
	}
	if launches != 1 {
		t.Fatalf("worker started %d times, want one", launches)
	}
}

func TestLocalDelveWorkerReadinessKeepsDAPSeparateAndRetainsDiagnosticTail(t *testing.T) {
	wire := "Content-Length: 2\r\n\r\n{}"
	adapter := &localDelveLaunch{
		start: func(context.Context) (localDelvePipes, error) {
			return localDelvePipes{
				fromWorker:  strings.NewReader(wire),
				toWorker:    &bytes.Buffer{},
				diagnostics: io.NopCloser(strings.NewReader("{\"ready\":true,\"pid\":414}\nstdout\tfixture λ\n")),
			}, nil
		},
	}
	transport, err := adapter.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if transport.AdapterPID != 414 {
		t.Fatalf("adapter PID %d, want 414", transport.AdapterPID)
	}
	got, err := io.ReadAll(transport.FromWorker)
	if err != nil || string(got) != wire {
		t.Fatalf("DAP bytes %q, %v", got, err)
	}
	diag, err := io.ReadAll(transport.Diagnostics)
	if err != nil || string(diag) != "stdout\tfixture λ\n" {
		t.Fatalf("diagnostic tail %q, %v", diag, err)
	}
}

func TestLocalDelveWorkerStartupCancellationUnblocksReader(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	defer writer.Close()
	adapter := &localDelveLaunch{start: func(context.Context) (localDelvePipes, error) {
		cancel()
		return localDelvePipes{diagnostics: reader}, nil
	}}
	if _, err := adapter.Start(parent); !errors.Is(err, context.Canceled) {
		t.Fatalf("startup cancellation lost: %v", err)
	}
	if _, err := writer.Write([]byte("late startup\n")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("startup diagnostics reader remains open: %v", err)
	}
}

func TestLocalDelveWorkerRejectsNonRootAndAgentRootBeforePackage(t *testing.T) {
	root := identity.User{ID: "fixture-root", IsRoot: true}
	agent := "fixture-agent"
	for _, actor := range []auth.Context{
		{EffectiveUser: identity.User{ID: "fixture-member"}},
		{EffectiveUser: root, ManagedSessionID: &agent},
		{EffectiveUser: root, MCPSessionID: &agent},
	} {
		prepared, err := prepareLocalDelveWorker(context.Background(), context.Background(), actor, nil, "", localDelvePlan{})
		if prepared != nil || err == nil || !strings.Contains(err.Error(), "requires root") && !strings.Contains(err.Error(), "cannot use root authority") {
			t.Fatalf("root gate failed: %v, %v", prepared, err)
		}
	}
}
