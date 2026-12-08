package connectionruntime

import (
	"encoding/json"
	"os"
	"otto/internal/sshplan"
	"path/filepath"
	"runtime"
	"strings"
)

// KeyPermissionsWarning stats only the configured key, without reading it or
// restricting legitimate keys outside a workspace. Home is supplied explicitly.
func KeyPermissionsWarning(params json.RawMessage, home string) *string {
	if runtime.GOOS == "windows" {
		return nil
	}
	path := sshplan.SSHKeyPath(params)
	if path == nil {
		return nil
	}
	resolved := *path
	if home != "" {
		if resolved == "~" {
			resolved = home
		} else if strings.HasPrefix(resolved, "~/") {
			resolved = filepath.Join(home, resolved[2:])
		}
	}
	meta, e := os.Stat(resolved)
	if e != nil {
		return nil
	}
	return sshplan.KeyPermWarning(*path, uint32(meta.Mode().Perm()))
}
