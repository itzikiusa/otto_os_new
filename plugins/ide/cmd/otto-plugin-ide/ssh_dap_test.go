//go:build unix

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSHDebugDAPValidatesHostArguments(t *testing.T) {
	good := `["-T","--","fixture@127.0.0.1","sh -lc test"]`
	if _, err := decodeSSHDebugDAPArgs(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", `["-T","--","","sh -lc stub"]`, `["-tt","--","peer","sh -lc stub"]`,
		`["-T","--","peer","cmd"]`, good + strings.Repeat(" ", maxSSHDebugDAPArgs)} {
		if _, err := decodeSSHDebugDAPArgs(bad); err == nil {
			t.Fatalf("accepted invalid launch of length %d", len(bad))
		}
	}
}

func TestSSHDebugDAPRelaysPreambleAndBinaryWithoutFraming(t *testing.T) {
	root := t.TempDir()
	ssh := filepath.Join(root, "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nexec /bin/cat\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	input := append([]byte("export DUMMY='fixture'\n__OTTO_ENV_test__\nContent-Length: 3\r\n\r\n"), 0, 0xff, 0x01)
	var output bytes.Buffer
	if err := serveSSHDebugDAP(context.Background(), []string{"-T", "--", "fixture", "sh -lc stub"}, bytes.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	if expected := append([]byte("1\n"), input...); !bytes.Equal(output.Bytes(), expected) {
		t.Fatalf("changed binary stream: got %x want %x", output.Bytes(), expected)
	}
}

func TestSSHDebugDAPStartupFailureDoesNotEmitReady(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var output bytes.Buffer
	err := serveSSHDebugDAP(context.Background(), []string{"-T", "--", "fixture", "sh -lc stub"}, strings.NewReader(""), &output)
	if err == nil || output.Len() != 0 {
		t.Fatalf("missing SSH executable: got err=%v output=%q", err, output.String())
	}
}
