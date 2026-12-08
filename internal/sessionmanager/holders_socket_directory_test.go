//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"errors"
	"fmt"
)

// Test fixtures must exercise actual held sessions even when the Go runner's
// private TMPDIR is too long for Darwin's sockaddr_un. Match the production
// holder's conservative 100-byte socket budget (16 hex bytes + ".sock" + slash),
// but keep this nonce-directory fallback strictly inside test code.
func managerHolderSocketDirectory(mkdirTemp func(string, string) (string, error), removeEmpty func(string) error) (string, error) {
	dir, err := mkdirTemp("", "osm-")
	if err != nil {
		return "", err
	}
	if len(dir)+22 <= 100 {
		return dir, nil
	}
	// Only remove the just-created empty nonce. Never recursively erase the
	// inherited temp root or fall back after an unexpected removal failure.
	if err = removeEmpty(dir); err != nil {
		return "", err
	}
	dir, err = mkdirTemp("/tmp", "osm-")
	if err != nil {
		return "", err
	}
	if len(dir)+22 > 100 {
		return "", errors.Join(fmt.Errorf("test holder socket path exceeds 100-byte budget"), removeEmpty(dir))
	}
	return dir, nil
}
