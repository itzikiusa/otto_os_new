package ccusage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"otto/internal/ownedcommand"
	"otto/internal/serdejson"
	"otto/internal/usage/ownedtool"
)

func findNPX(dirs []string) string {
	for _, dir := range dirs {
		path := dir
		if path != "" && !os.IsPathSeparator(path[len(path)-1]) {
			path += string(os.PathSeparator)
		}
		path += "npx"
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

// FindNPX follows the source's is_file discovery, including non-executable
// candidates. Execution errors remain explicit Run failures.
func FindNPX() string {
	var dirs []string
	if path, set := os.LookupEnv("PATH"); set {
		dirs = filepath.SplitList(path)
		if path == "" {
			dirs = []string{""}
		}
	}
	dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin")
	return findNPX(dirs)
}
func Run(ctx context.Context, npx string, args []string) (json.RawMessage, error) {
	return run(ctx, npx, args, Timeout)
}
func run(parent context.Context, npx string, args []string, timeout time.Duration) (json.RawMessage, error) {
	return runOwned(parent, npx, args, timeout, (*exec.Cmd).Start, func(cmd *exec.Cmd) ownedtool.Waiter { return ownedtool.Started(cmd) })
}
func runOwned(parent context.Context, npx string, args []string, timeout time.Duration, start func(*exec.Cmd) error, own func(*exec.Cmd) ownedtool.Waiter) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("could not run npx: %w", err)
	}
	cmd := exec.Command(npx, args...)
	// The source permits PATH-relative files found in the current directory.
	if errors.Is(cmd.Err, exec.ErrDot) {
		cmd.Err = nil
	}
	prepareProcess(cmd)
	cmd.Env = os.Environ()
	// Path::parent/join retain symlink-sensitive '..' components. filepath.Dir
	// cleans those components and can point node discovery at another directory.
	path := "."
	for i := len(npx) - 1; i >= 0; i-- {
		if os.IsPathSeparator(npx[i]) {
			path = npx[:i]
			if path == "" {
				path = npx[:1]
			}
			break
		}
	}
	if previous, set := os.LookupEnv("PATH"); set {
		path += string(os.PathListSeparator) + previous
	}
	for i := len(cmd.Env) - 1; i >= 0; i-- {
		if strings.HasPrefix(cmd.Env[i], "PATH=") {
			cmd.Env = append(cmd.Env[:i], cmd.Env[i+1:]...)
		}
	}
	cmd.Env = append(cmd.Env, "PATH="+path)
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("could not run npx: %w", err)
	}
	defer outRead.Close()
	defer outWrite.Close()
	errRead, errWrite, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("could not run npx: %w", err)
	}
	defer errRead.Close()
	defer errWrite.Close()
	cmd.Stdout, cmd.Stderr = outWrite, errWrite
	if err = start(cmd); err != nil {
		return nil, fmt.Errorf("could not run npx: %w", err)
	}
	child := own(cmd)
	outWrite.Close()
	errWrite.Close()
	var stdout, stderr bytes.Buffer
	var readErrors [2]error
	var copies sync.WaitGroup
	copies.Add(2)
	go func() { defer copies.Done(); _, readErrors[0] = io.Copy(&stdout, outRead) }()
	go func() { defer copies.Done(); _, readErrors[1] = io.Copy(&stderr, errRead) }()
	copied := make(chan struct{})
	go func() { copies.Wait(); close(copied) }()
	// Keep the original child unreaped while the source waits for inherited
	// output descriptors. Direct-child exit alone must not bypass that timeout.
	select {
	case <-copied:
	case <-ctx.Done():
		// Closing our read ends joins capture even when a descendant inherited
		// writers. This never grants process signal authority.
		outRead.Close()
		errRead.Close()
		<-copied
	}
	waitErr := child.Join(ctx)
	if ctx.Err() != nil {
		if parent.Err() != nil {
			return nil, fmt.Errorf("could not run npx: %w", parent.Err())
		}
		return nil, fmt.Errorf("ccusage timed out after %ds", int64(timeout/time.Second))
	}
	var unknown ownedcommand.OwnershipError
	if errors.As(waitErr, &unknown) {
		return nil, fmt.Errorf("could not run npx: %w", waitErr)
	}
	if waitErr != nil {
		var exited *exec.ExitError
		if !errors.As(waitErr, &exited) {
			return nil, fmt.Errorf("could not run npx: %w", waitErr)
		}
		return nil, fmt.Errorf("ccusage exited with %s: %s", sourceExitStatus(cmd), stderrTail(stderr.Bytes()))
	}
	for _, err := range readErrors {
		if err != nil {
			return nil, fmt.Errorf("could not run npx: %w", err)
		}
	}
	value, err := serdejson.ParseValue(stdout.Bytes())
	if err != nil {
		return nil, fmt.Errorf("ccusage output is not JSON: %w", err)
	}
	return value, nil
}
func stderrTail(raw []byte) string {
	text := lossyUTF8(raw)
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines)-1; i++ {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	tail := []string{}
	for i := len(lines) - 1; i >= 0 && len(tail) < 5; i-- {
		tail = append(tail, lines[i])
	}
	return strings.Join(tail, " | ")
}
func lossyUTF8(b []byte) string {
	var out strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			expected := 0
			switch {
			case b[0] >= 0xc2 && b[0] <= 0xdf:
				expected = 2
			case b[0] >= 0xe0 && b[0] <= 0xef:
				expected = 3
			case b[0] >= 0xf0 && b[0] <= 0xf4:
				expected = 4
			}
			for n < expected && n < len(b) {
				v := b[n]
				if v < 0x80 || v > 0xbf {
					break
				}
				if n == 1 && ((b[0] == 0xe0 && v < 0xa0) || (b[0] == 0xed && v > 0x9f) || (b[0] == 0xf0 && v < 0x90) || (b[0] == 0xf4 && v > 0x8f)) {
					break
				}
				n++
			}
		}
		out.WriteRune(r)
		b = b[n:]
	}
	return out.String()
}
