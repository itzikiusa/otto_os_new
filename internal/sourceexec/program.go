// Package sourceexec resolves source Unix command names from a captured child
// environment, without consulting or changing the host process environment.
package sourceexec

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// Rust Command's bare program names use execvp/PATH, including empty entries
// relative to the child's cwd. Never consult or mutate the Go host environment.
func ResolveProgram(program, cwd string, env []string) (string, error) {
	if strings.ContainsRune(program, os.PathSeparator) {
		return program, nil
	}
	if program == "" {
		return "", syscall.ENOENT
	}
	path := capturedSearchPath(env)
	denied := false
	for _, entry := range strings.Split(path, string(os.PathListSeparator)) {
		if entry == "" {
			entry = "."
		}
		if !filepath.IsAbs(entry) && cwd != "" {
			entry = cwd + string(os.PathSeparator) + entry
		}
		candidate := entry + string(os.PathSeparator) + program
		info, err := os.Stat(candidate)
		if err != nil {
			if errors.Is(err, syscall.EACCES) {
				denied = true
			}
			continue
		}
		if !info.Mode().IsRegular() {
			denied = true
			continue
		}
		if err = executable(candidate); err != nil {
			if errors.Is(err, syscall.EACCES) {
				denied = true
			}
			continue
		}
		return candidate, nil
	}
	if denied {
		return "", syscall.EACCES
	}
	return "", syscall.ENOENT
}

func capturedSearchPath(env []string) string {
	path := "/usr/bin:/bin" // Darwin libc _PATH_DEFPATH.
	if runtime.GOOS == "linux" {
		path = "/bin:/usr/bin"
	} // glibc CS_PATH.
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok && k == "PATH" {
			path = v
		}
	}
	return path
}
