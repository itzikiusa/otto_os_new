// Package processidentity inspects native process incarnations without reading
// unrelated command arguments. It contains no process-name ownership policy.
package processidentity

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"syscall"
)

type PID uint32

// Birth is an opaque native incarnation token: Darwin seconds/nanoseconds;
// Linux retains kernel start ticks in Seconds, without lossy clock conversion.
// Consumers compare tokens for identity and never interpret them as wall time.
type Birth struct {
	Seconds  uint64
	Fraction uint32
}
type Basic struct {
	PID, PPID  PID
	RealUID    *uint32
	Executable *string
	Birth      Birth
	Zombie     bool
}

var ErrChanged = errors.New("process incarnation changed")

type nativeReader interface {
	list(context.Context) ([]Basic, error)
	basic(context.Context, PID) (*Basic, error)
	args(context.Context, PID) ([]string, error)
	signal(PID, syscall.Signal) error
}
type Inspector struct{ reader nativeReader }

func NewInspector() (*Inspector, error) {
	r, err := newNativeReader()
	if err != nil {
		return nil, err
	}
	return &Inspector{reader: r}, nil
}
func (p *Inspector) ListBasic(ctx context.Context) ([]Basic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return p.reader.list(ctx)
}
func (p *Inspector) InspectBasic(ctx context.Context, pid PID) (*Basic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return p.reader.basic(ctx, pid)
}
func (p *Inspector) Arguments(ctx context.Context, pid PID, birth Birth) ([]string, error) {
	before, err := p.InspectBasic(ctx, pid)
	if err != nil {
		return nil, err
	}
	if before == nil || before.Birth != birth || before.Zombie {
		return nil, ErrChanged
	}
	args, err := p.reader.args(ctx, pid)
	if err != nil {
		return nil, err
	}
	after, err := p.InspectBasic(ctx, pid)
	if err != nil {
		return nil, err
	}
	if after == nil || after.Birth != birth || after.Zombie {
		return nil, ErrChanged
	}
	return args, nil
}

// Caller must enforce UID/executable/argv/parent policy immediately before this
// last incarnation check. Inspection→signal is not an atomic OS operation.
func (p *Inspector) Signal(ctx context.Context, pid PID, birth Birth, signal syscall.Signal) (bool, error) {
	b, err := p.InspectBasic(ctx, pid)
	if err != nil {
		return false, err
	}
	if b == nil || b.Birth != birth || b.Zombie {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	err = p.reader.signal(pid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	return err == nil, err
}
func parseDarwinArgs(raw []byte) ([]string, error) {
	bad := errors.New("native process arguments are incomplete")
	if len(raw) < 4 {
		return nil, bad
	}
	n := int(binary.LittleEndian.Uint32(raw[:4]))
	if n < 1 || n > len(raw)-4 {
		return nil, bad
	}
	rest := raw[4:]
	end := bytes.IndexByte(rest, 0)
	if end < 0 {
		return nil, bad
	}
	rest = rest[end+1:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	out := make([]string, 0, n)
	for range n {
		end = bytes.IndexByte(rest, 0)
		if end < 0 {
			return nil, bad
		}
		out = append(out, string(rest[:end]))
		rest = rest[end+1:]
	}
	return out, nil
}
