//go:build linux

package processidentity

import (
	"bytes"
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type platformReader struct{}

func newNativeReader() (nativeReader, error) { return platformReader{}, nil }
func (r platformReader) list(ctx context.Context) ([]Basic, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	rows := []Basic{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil || n == 0 {
			continue
		}
		b, err := r.basic(ctx, PID(n))
		if err == nil && b != nil {
			rows = append(rows, *b)
		}
	}
	return rows, nil
}
func (r platformReader) basic(ctx context.Context, pid PID) (*Basic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	base := filepath.Join("/proc", strconv.FormatUint(uint64(pid), 10))
	raw, err := os.ReadFile(filepath.Join(base, "stat"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	end := bytes.LastIndexByte(raw, ')')
	if end < 0 {
		return nil, errors.New("incomplete native process stat")
	}
	f := strings.Fields(string(raw[end+1:]))
	if len(f) < 20 {
		return nil, errors.New("incomplete native process stat")
	}
	parent, err := strconv.ParseUint(f[1], 10, 32)
	if err != nil {
		return nil, err
	}
	ticks, err := strconv.ParseUint(f[19], 10, 64)
	if err != nil {
		return nil, err
	}
	b := &Basic{PID: pid, PPID: PID(parent), Birth: Birth{Seconds: ticks}, Zombie: f[0] == "Z"}
	status, err := os.ReadFile(filepath.Join(base, "status"))
	if err == nil {
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "Uid:") {
				values := strings.Fields(line)
				if len(values) > 1 {
					n, err := strconv.ParseUint(values[1], 10, 32)
					if err == nil {
						u := uint32(n)
						b.RealUID = &u
					}
				}
				break
			}
		}
	}
	if path, err := os.Readlink(filepath.Join(base, "exe")); err == nil {
		b.Executable = &path
	}
	return b, nil
}
func (r platformReader) args(ctx context.Context, pid PID) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.FormatUint(uint64(pid), 10), "cmdline"))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || raw[len(raw)-1] != 0 {
		return nil, errors.New("native process arguments are incomplete")
	}
	fields := bytes.Split(raw[:len(raw)-1], []byte{0})
	args := make([]string, len(fields))
	for i, b := range fields {
		args[i] = string(b)
	}
	return args, nil
}
func (r platformReader) signal(pid PID, s syscall.Signal) error { return syscall.Kill(int(pid), s) }

func WaitChildUnreaped(pid PID) error {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, int(pid), &info, unix.WEXITED|unix.WNOWAIT, nil)
		if err == syscall.EINTR {
			continue
		}
		return err
	}
}
