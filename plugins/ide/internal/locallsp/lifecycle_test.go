package locallsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

const fixturePeer = "OTTO_TEST_LOCAL_LSP_PEER"

func TestMain(m *testing.M) {
	if os.Getenv(fixturePeer) == "1" {
		if err := serveFixturePeer(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestCancelRequestAndCloseRealChild(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	root := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	client, err := StartGo(ctx, GoLease{ProjectRoot: root, ModuleRoot: root,
		Executable: executable, Env: []string{fixturePeer + "=1"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := client.Close(closeCtx); err != nil {
			t.Error(err)
		}
	})

	path := filepath.Join(root, "unsaved.go")
	if err := client.Open(ctx, path, 1, "package fixture\n"); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	link := filepath.Join(root, "external")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{filepath.Join(outside, "other.go"), filepath.Join(link, "new.go")} {
		if err := client.Open(ctx, file, 1, "package external\n"); err == nil {
			t.Errorf("opened document outside the authorized project: %s", file)
		}
		if _, err := client.Query(ctx, "textDocument/hover", file, Position{}); err == nil {
			t.Errorf("queried document outside the authorized project: %s", file)
		}
	}
	if _, err := client.Query(ctx, "workspace/executeCommand", path, Position{}); err == nil {
		t.Fatal("a mutating LSP command was admitted by the read-only query path")
	}

	request, cancelRequest := context.WithCancel(ctx)
	defer cancelRequest()
	done := make(chan error, 1)
	go func() {
		_, err := client.Query(request, "textDocument/hover", path, Position{})
		done <- err
	}()
	first := nextFixtureNotice(t, ctx, client, "fixture/hover")
	cancelRequest()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled request returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	last := nextFixtureNotice(t, ctx, client, "fixture/canceled")
	if first.ID == 0 || first.ID != last.ID {
		t.Fatalf("original request %d, worker received cancel %d", first.ID, last.ID)
	}
	// The peer sent the canceled request's result before acknowledging cancel.
	// A later query must see only its own payload.
	result, err := client.Query(ctx, "textDocument/definition", path, Position{})
	if err != nil || string(result) != `[{"uri":"file:///fixture.go","range":{"start":{"line":2,"character":0},"end":{"line":2,"character":5}}}]` {
		t.Fatalf("definition after cancel = %s, error = %v", result, err)
	}
	if err := client.CloseDocument(ctx, path); err != nil {
		t.Fatal(err)
	}
	nextFixtureNotice(t, ctx, client, "fixture/closed")
	if err := client.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Query(ctx, "textDocument/hover", path, Position{}); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("closed session returned %v", err)
	}
	if runtime.GOOS != "windows" {
		peer, err := os.FindProcess(first.PID)
		if err != nil {
			t.Fatal(err)
		}
		if err := peer.Signal(syscall.Signal(0)); err == nil {
			t.Fatal("Close returned while the owned language server was still running")
		}
	}
}

type fixtureNotice struct {
	PID int
	ID  uint64
}

func nextFixtureNotice(t *testing.T, ctx context.Context, client *Session, method string) fixtureNotice {
	t.Helper()
	select {
	case event, ok := <-client.Notifications():
		var data fixtureNotice
		if !ok || event.Method != method || json.Unmarshal(event.Params, &data) != nil {
			t.Fatalf("expected %s, received %+v", method, event)
		}
		return data
	case <-ctx.Done():
		t.Fatalf("waiting for %s: %v", method, ctx.Err())
		return fixtureNotice{}
	}
}

func serveFixturePeer() error {
	input := bufio.NewReader(os.Stdin)
	send := func(fields map[string]any) error {
		fields["jsonrpc"] = "2.0"
		body, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		return WriteMessage(os.Stdout, body)
	}
	var pending json.RawMessage
	for {
		body, err := ReadMessage(input)
		if err != nil {
			return err
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			return err
		}
		switch msg.Method {
		case "initialize":
			pending = msg.ID
			err = send(map[string]any{"id": "fixture-config", "method": "workspace/configuration",
				"params": json.RawMessage(`{"items":[{"section":"gopls"},{"section":""},{"section":"unknown"}]}`)})
		case "":
			var items []json.RawMessage
			if string(msg.ID) != `"fixture-config"` || json.Unmarshal(msg.Result, &items) != nil || len(items) != 3 ||
				!bytes.Contains(items[0], []byte(`"buildFlags":["-mod=mod"]`)) || !bytes.Equal(items[0], items[1]) || string(items[2]) != "null" {
				return fmt.Errorf("unexpected server configuration reply: %s", body)
			}
			err = send(map[string]any{"id": pending, "result": json.RawMessage(`{"capabilities":{}}`)})
		case "initialized", "textDocument/didOpen":
		case "textDocument/hover":
			pending = msg.ID
			err = send(map[string]any{"method": "fixture/hover", "params": map[string]any{"pid": os.Getpid(), "id": pending}})
		case "$/cancelRequest":
			var requested struct{ ID json.RawMessage }
			if json.Unmarshal(msg.Params, &requested) != nil || !bytes.Equal(requested.ID, pending) {
				return errors.New("cancellation did not reference the pending request")
			}
			if err := send(map[string]any{"id": pending, "result": "late hover"}); err != nil {
				return err
			}
			err = send(map[string]any{"method": "fixture/canceled", "params": map[string]any{"pid": os.Getpid(), "id": pending}})
		case "textDocument/definition":
			err = send(map[string]any{"id": msg.ID, "result": json.RawMessage(`[{"uri":"file:///fixture.go","range":{"start":{"line":2,"character":0},"end":{"line":2,"character":5}}}]`)})
		case "textDocument/didClose":
			err = send(map[string]any{"method": "fixture/closed", "params": struct{}{}})
		default:
			return fmt.Errorf("unexpected client method %s", msg.Method)
		}
		if err != nil {
			return err
		}
	}
}
