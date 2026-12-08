package ownedchild

import (
	"errors"
	"path/filepath"
)

// allocatePeerDirectory keeps the captured temporary parent when the actual
// newly allocated socket path fits. Only an empty, not-yet-used allocation may
// be removed before falling back; allocation and removal failures stay visible.
func allocatePeerDirectory(primary, fallback string, budget int, makeTemp func(string, string) (string, error), removeEmpty func(string) error) (string, error) {
	bases := []string{primary, fallback}
	for i, base := range bases {
		if !filepath.IsAbs(base) {
			if i == 0 {
				continue
			}
			return "", errors.New("absolute peer temporary parent required")
		}
		dir, err := makeTemp(base, "otto-owned-peer-")
		if err != nil {
			return "", err
		}
		if len([]byte(dir+string(filepath.Separator)+"host.sock")) < budget {
			return dir, nil
		}
		if err = removeEmpty(dir); err != nil {
			return "", err
		}
		if i == 1 || primary == fallback {
			break
		}
	}
	return "", errors.New("owned peer socket exceeds kernel path capacity")
}
