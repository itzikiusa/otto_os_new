package main

import (
	"context"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"

	"otto/internal/daemon"
	"otto/internal/desktop/ownedchild"
)

const headlessHolderPathFlag = "--pty-holder"
const headlessHolderHashFlag = "--pty-holder-sha256"

// Parse only this explicit pair, preserving unrelated existing argv exactly.
// An explicitly malformed pair must never become the omitted/legacy case.
func parseHeadlessHolderArgs(args []string) ([]string, ownedchild.Artifact, bool, error) {
	var selected ownedchild.Artifact
	seen := map[string]bool{}
	var remaining []string
	for i := 0; i < len(args); i++ {
		name, value, equal := strings.Cut(args[i], "=")
		if name != headlessHolderPathFlag && name != headlessHolderHashFlag {
			remaining = append(remaining, args[i])
			continue
		}
		if seen[name] {
			return nil, selected, true, errors.New("headless PTY holder options must not repeat")
		}
		seen[name] = true
		if !equal {
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
				return nil, selected, true, errors.New("headless PTY holder option requires a value")
			}
			i++
			value = args[i]
		}
		if value == "" {
			return nil, selected, true, errors.New("headless PTY holder options must not be empty")
		}
		if name == headlessHolderPathFlag {
			selected.Path = value
		} else {
			selected.SHA256 = value
		}
	}
	if len(seen) == 0 {
		return args, selected, false, nil
	}
	if !seen[headlessHolderPathFlag] || !seen[headlessHolderHashFlag] || !validHeadlessHolderArtifact(selected) {
		return nil, selected, true, errors.New("headless PTY holder requires an absolute path and paired lowercase SHA-256")
	}
	if len(remaining) != 0 && !(len(remaining) == 1 && remaining[0] == "e2e-disposable") {
		return nil, selected, true, errors.New("headless PTY holder options cannot be combined with helper, installed or inherited desktop modes")
	}
	return remaining, selected, true, nil
}

func validHeadlessHolderArtifact(a ownedchild.Artifact) bool {
	digest, err := hex.DecodeString(a.SHA256)
	return filepath.IsAbs(a.Path) && !strings.ContainsRune(a.Path, 0) && err == nil && len(digest) == 32 && strings.ToLower(a.SHA256) == a.SHA256
}

// Installed/inherited selectors keep their own authority. The explicit headless
// path names the canonical finished target, never a mutable sibling/current
// alias; the shared captured factory performs executable/hash verification.
func headlessSessionHolders(ctx context.Context, executable string, selected ownedchild.Artifact, peerDescriptor string) (daemon.SessionHolderFactory, error) {
	if ctx == nil {
		return nil, errors.New("headless PTY holder requires captured lifetime")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if peerDescriptor != "" {
		return nil, errors.New("headless PTY holder conflicts with installed desktop authority")
	}
	if !validHeadlessHolderArtifact(selected) {
		return nil, errors.New("headless PTY holder requires a complete captured artifact")
	}
	resolved, err := filepath.EvalSymlinks(selected.Path)
	if err != nil {
		return nil, err
	}
	if resolved != selected.Path {
		return nil, errors.New("headless PTY holder must name its canonical finished target, without symlink aliases")
	}
	return capturedSessionHolders(ctx, executable, selected)
}
