package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/itzikiusa/otto-plugin-ide/internal/locallsp"
)

func TestRustProfileRetainsArchivedRefreshAndReferenceMessages(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("requires a POSIX shell for the controlled server executable")
	}
	worker := filepath.Join(t.TempDir(), "otto-plugin-ide")
	buildProfileWorker(t, worker)
	peer := filepath.Join(t.TempDir(), "rust-analyzer")
	if err := os.WriteFile(peer, []byte("#!/bin/sh\nexec \"$OTTO_RUST_TEST_PEER\" -test.run '^TestRustProfilePeer$'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OTTO_IDE_TEST_RUST_PEER", peer)
	root := fixtureRoot(t, map[string]string{"sample.rs": "fn square(area: i32) -> i32 { area * area }\nfn main() { square(6); }\n"})
	wire := startProfileWire(t, worker, "rust", root, "OTTO_IDE_TEST_RUST_PEER", []string{"OTTO_RUST_TEST_PEER=" + testBinary})
	wire.initialize(root, nil, true)
	wire.open(root, "sample.rs", "rust", "fn square(area: i32) -> i32 { area * area }\nfn main() { square(6); }\n")
	if lenses := wire.request("textDocument/codeLens", json.RawMessage(`{}`)); !bytes.Contains(lenses, []byte(`"rust-analyzer.showReferences"`)) {
		t.Fatalf("Rust raw stream lost the CodeLens command: %s", lenses)
	}
	wire.shutdown("null")
}

func TestRustProfilePeer(t *testing.T) {
	if os.Getenv("OTTO_RUST_TEST_PEER") == "" {
		return
	}
	if err := rustProfilePeer(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func rustProfilePeer() error {
	if value := os.Getenv("RA_LRU_CAP"); value != "128" {
		return fmt.Errorf("RA_LRU_CAP = %q, want inherited default", value)
	}
	reader := bufio.NewReader(os.Stdin)
	receive := func() (wireMessage, error) {
		var msg wireMessage
		raw, err := locallsp.ReadMessage(reader)
		if err == nil {
			err = json.Unmarshal(raw, &msg)
		}
		return msg, err
	}
	send := func(raw string) error { return locallsp.WriteMessage(os.Stdout, []byte(raw)) }
	init, err := receive()
	if err != nil || init.Method != "initialize" || !bytes.Contains(init.Params, []byte(`"rust-analyzer.showReferences"`)) ||
		!bytes.Contains(init.Params, []byte(`"codeLens":{"refreshSupport":true}`)) || !bytes.Contains(init.Params, []byte(`"inlayHint":{"refreshSupport":true}`)) {
		return fmt.Errorf("missing archived Rust editor capabilities in %s: %v", init.Params, err)
	}
	if err := send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"capabilities":{"codeLensProvider":{"resolveProvider":true}}}}`, init.ID)); err != nil {
		return err
	}
	for _, want := range []string{"initialized", "textDocument/didOpen", "textDocument/codeLens"} {
		if msg, err := receive(); err != nil || msg.Method != want {
			return fmt.Errorf("Rust peer expected %s, got %s: %v", want, msg.Method, err)
		} else if want == "textDocument/codeLens" {
			if err := send(`{"jsonrpc":"2.0","id":"refresh-from-server","method":"workspace/codeLens/refresh"}`); err != nil {
				return err
			}
			if reply, err := receive(); err != nil || string(reply.ID) != `"refresh-from-server"` || string(reply.Result) != "null" {
				return fmt.Errorf("unacknowledged CodeLens refresh: %+v %v", reply, err)
			}
			if err := send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":[{"range":{"start":{"line":0,"character":3},"end":{"line":0,"character":9}},"command":{"title":"1 reference","command":"rust-analyzer.showReferences"}}]}`, msg.ID)); err != nil {
				return err
			}
		}
	}
	shutdown, err := receive()
	if err != nil || shutdown.Method != "shutdown" {
		return errors.New("Rust peer did not receive LSP shutdown")
	}
	if err := send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":null}`, shutdown.ID)); err != nil {
		return err
	}
	if exit, err := receive(); err != nil || exit.Method != "exit" {
		return errors.New("Rust peer did not receive LSP exit")
	}
	return nil
}
