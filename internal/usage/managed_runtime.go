package usage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
	"otto/internal/usage/managedartifact"
)

func isManagedRuntimePath(root, binary string) bool {
	return binary != "" && confinedAnalyticsPath(filepath.Join(root, "managed-artifacts"), binary)
}

// The internal verifier accepts a caller-supplied pin for deterministic pure
// tests. Production must first match it to the hardcoded QualifiedRuntime pin.
func verifyAnalyticsRuntime(ctx context.Context, path string, pin managedartifact.RuntimeIdentity) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	if err = verifyAnalyticsRuntimeFile(ctx, file, pin); err != nil {
		return err
	}
	before, err := file.Stat()
	if err != nil {
		return err
	}
	present, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(before, present) {
		return errors.New("verified runtime pathname incarnation changed")
	}
	return nil
}
func verifyAnalyticsRuntimeFile(ctx context.Context, file *os.File, pin managedartifact.RuntimeIdentity) error {
	if ctx == nil {
		return errors.New("managed runtime verification requires a lifetime")
	}
	if pin.Version == "" || pin.OS != "darwin" || pin.Arch != "arm64" || pin.Bytes <= 0 || pin.Bytes > 2<<30 || len(pin.SHA256) != 64 {
		return errors.New("invalid managed runtime identity")
	}
	if _, err := hex.DecodeString(pin.SHA256); err != nil {
		return err
	}
	before, err := file.Stat()
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() || before.Mode().Perm() != 0755 || before.Size() != pin.Bytes {
		return errors.New("managed runtime has unexpected regular-file type, size or0755 mode")
	}
	hash := sha256.New()
	reader := io.LimitReader(cloneReader{ctx, file}, pin.Bytes+1)
	count, err := io.CopyBuffer(hash, reader, make([]byte, 32<<10))
	if err != nil {
		return err
	}
	if count != pin.Bytes || hex.EncodeToString(hash.Sum(nil)) != pin.SHA256 {
		return errors.New("managed runtime failed exact qualified SHA256 verification")
	}
	if err = managedartifact.VerifyRuntimeHeader(file); err != nil {
		return err
	}
	after, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		return errors.New("managed runtime changed during verification")
	}
	return ctx.Err()
}
func (e *Engine) verifyManagedSelectionRuntime(ctx context.Context, binary string, selection AnalyticsSelection) error {
	if selection.Binary != binary {
		return errors.New("managed runtime has no matching committed analytics selection")
	}
	expected, err := managedartifact.QualifiedRuntime(selection.RuntimeIdentity.OS, selection.RuntimeIdentity.Arch)
	if err != nil {
		return err
	}
	if expected != selection.RuntimeIdentity {
		return errors.New("stored runtime identity is not a hardcoded qualified artifact")
	}
	if runtime.GOOS != expected.OS || runtime.GOARCH != expected.Arch {
		return errors.New("qualified runtime does not match this host architecture")
	}
	want := filepath.Join(e.dir, "managed-artifacts", "clickhouse", expected.Version, expected.OS+"-"+expected.Arch, "runtime", "clickhouse")
	if binary != want {
		return errors.New("qualified runtime escaped its owned version/architecture namespace")
	}
	root, err := openCloneDirectory(e.dir)
	if err != nil {
		return err
	}
	held := []*os.File{root}
	defer func() {
		for i := len(held) - 1; i >= 0; i-- {
			_ = held[i].Close()
		}
	}()
	rootInfo, err := root.Stat()
	if err != nil {
		return err
	}
	if rootInfo.Mode().Perm()&0077 != 0 {
		return errors.New("managed runtime root must remain private")
	}
	relative, err := filepath.Rel(e.dir, binary)
	if err != nil {
		return err
	}
	parts := strings.Split(relative, string(os.PathSeparator))
	infos := []os.FileInfo{rootInfo}
	for _, name := range parts[:len(parts)-1] {
		fd, e2 := unix.Openat(int(held[len(held)-1].Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if e2 != nil {
			return e2
		}
		file := os.NewFile(uintptr(fd), name)
		held = append(held, file)
		info, e2 := file.Stat()
		if e2 != nil {
			return e2
		}
		if info.Mode().Perm() != 0700 {
			return errors.New("qualified runtime namespace must retain private0700 directories")
		}
		infos = append(infos, info)
	}
	parent := held[len(held)-1]
	name := parts[len(parts)-1]
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), binary)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if err = verifyAnalyticsRuntimeFile(ctx, file, expected); err != nil {
		return err
	}
	if err = checkCloneEntry(int(parent.Fd()), name, info, false); err != nil {
		return err
	}
	current, err := os.Lstat(e.dir)
	if err != nil {
		return err
	}
	if !os.SameFile(rootInfo, current) {
		return errors.New("managed runtime root incarnation changed")
	}
	for i, name := range parts[:len(parts)-1] {
		if err = checkCloneEntry(int(held[i].Fd()), name, infos[i+1], true); err != nil {
			return err
		}
	}
	return ctx.Err()
}
