package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"otto/internal/state"
)

// The actual selected profile owns script job scratch. Do not validate raw
// ambient TMPDIR as a user-provided path: Darwin normally gives it a trailing
// slash. Explicit helper and ConfinedOptions validation remain unchanged.
func ownedAPIScriptDirectory(ctx context.Context, store *state.Store) (string, error) {
	return ownedStateScratchDirectory(ctx, store, "api-client-scripts", "API script")
}

// Names are fixed composition-root choices, never request-selected paths.
func ownedStateScratchDirectory(ctx context.Context, store *state.Store, name, label string) (string, error) {
	directory, err := ownedStateDirectory(ctx, store)
	if err != nil {
		return "", err
	}
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		return "", err
	}
	for _, component := range []string{"tmp", name} {
		directory = filepath.Join(directory, component)
		if err := os.Mkdir(directory, 0700); err != nil && !os.IsExist(err) {
			return "", err
		}
		// Inspect each component before descending: MkdirAll followed by canonical
		// validation could already create a directory beyond a profile symlink.
		info, err := os.Lstat(directory)
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return "", fmt.Errorf("%s scratch must be a private nonsymlink directory", label)
		}
	}
	return directory, nil
}
