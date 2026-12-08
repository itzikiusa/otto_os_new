//go:build otto_owned_qualification

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// This is test-harness isolation, never a native/IPC authority capability.
func validatePreparedQualification(root string, marker []byte, mode os.FileMode, owner, want uint32) error {
	if filepath.Clean(root) != root || filepath.Dir(root) != "/private/tmp" || !strings.HasPrefix(filepath.Base(root), "oqn-") || len(filepath.Base(root)) <= len("oqn-") {
		return errors.New("new canonical /private/tmp/oqn-* qualification root required")
	}
	if !mode.IsRegular() || mode.Perm() != 0600 || owner != want || !bytes.Equal(marker, []byte("otto-owned-qualification-v1\n"+root+"\n")) {
		return errors.New("fresh owned preparation marker required")
	}
	return nil
}
