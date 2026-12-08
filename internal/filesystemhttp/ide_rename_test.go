//go:build darwin || linux

package filesystemhttp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestIDERenamePrimitiveRefusesDestinationPublishedAfterParentOpen(t *testing.T) {
	path := t.TempDir()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	parent, err := root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	connection, err := parent.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	source, destination := filepath.Join(path, "source"), filepath.Join(path, "destination")
	if err := os.WriteFile(source, []byte("original source"), 0640); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lstat("destination"); !os.IsNotExist(err) {
		t.Fatalf("destination existed before independent writer: %v", err)
	}
	// This writer does not participate in IDE path locks.
	if err := os.WriteFile(destination, []byte("independent winner"), 0600); err != nil {
		t.Fatal(err)
	}
	var renameErr error
	if err := connection.Control(func(fd uintptr) {
		renameErr = renameIDEFileNoReplace(int(fd), "source", int(fd), "destination")
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(renameErr, os.ErrExist) {
		t.Fatalf("no-replace result = %v", renameErr)
	}
	for file, expected := range map[string]string{source: "original source", destination: "independent winner"} {
		data, err := os.ReadFile(file)
		if err != nil || string(data) != expected {
			t.Fatalf("%s: %q, %v", file, data, err)
		}
	}
}
