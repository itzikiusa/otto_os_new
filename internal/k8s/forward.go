package k8s

import (
	"bufio"
	"context"
	"fmt"
	"otto/internal/core"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const ForwardReadyTimeout = 10 * time.Second

type ForwardTarget struct {
	Namespace, Pod string
	Port           uint16
}
type ForwardOptions struct{ Environment []string }
type Forward struct {
	Port       uint16
	process    *logProcess
	stdoutDone chan struct{}
	closeOnce  sync.Once
}

func ParseForwardPort(line string) *uint16 {
	rest, ok := strings.CutPrefix(trim(line), "Forwarding from ")
	if !ok {
		return nil
	}
	addr, _, _ := strings.Cut(rest, " -> ")
	parts := strings.Split(addr, ":")
	port := parts[len(parts)-1]
	if strings.HasPrefix(port, "+") {
		port = port[1:]
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil
	}
	return optional(uint16(p))
}
func ProxyPath(target ForwardTarget, path string) string {
	return fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:%d/proxy%s", target.Namespace, target.Pod, target.Port, path)
}

// The source error takes the first stderr line, including an empty first line;
// unlike CLI diagnostics it does not select the first meaningful line.
type forwardReason struct {
	mu             sync.Mutex
	partial, first string
	seen           bool
}

func (r *forwardReason) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.seen {
		r.partial += string(p)
		if first, _, ok := strings.Cut(r.partial, "\n"); ok {
			r.first = first
			r.seen = true
			r.partial = ""
		}
	}
	return len(p), nil
}
func (r *forwardReason) reason(eof bool) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	text := r.first
	if !r.seen {
		if !eof {
			return ""
		}
		text = r.partial
	}
	if !utf8.ValidString(text) {
		return ""
	}
	return trim(text)
}
func SpawnForward(ctx context.Context, k *Kubectl, target ForwardTarget, options ForwardOptions) (*Forward, error) {
	argv := k.ArgvStream("port-forward", "-n", target.Namespace, "pod/"+target.Pod, fmt.Sprintf("0:%d", target.Port), "--address", "127.0.0.1")
	reason := &forwardReason{}
	p, err := (LogRunner{Environment: options.Environment}).spawnWithStderrMapped(ctx, Invocation{Program: k.Program, Args: argv, Env: k.Env}, reason, func(err error) error {
		return core.Error{Kind: core.Upstream, Detail: "spawn kubectl port-forward: " + err.Error()}
	})
	if err != nil {
		return nil, err
	}
	f := &Forward{process: p, stdoutDone: make(chan struct{})}
	ready := make(chan *uint16, 1)
	go func() {
		defer close(f.stdoutDone)
		reader := bufio.NewReader(p.stdout)
		reported := false
		for {
			line, err := reader.ReadString('\n')
			if !utf8.ValidString(line) {
				if !reported {
					ready <- nil
				}
				return
			}
			if !reported {
				if port := ParseForwardPort(line); port != nil {
					ready <- port
					reported = true
				}
			}
			if err != nil {
				if !reported {
					ready <- nil
				}
				return
			}
		}
	}()
	timer := time.NewTimer(ForwardReadyTimeout)
	defer timer.Stop()
	select {
	case port := <-ready:
		if port != nil {
			f.Port = *port
			return f, nil
		}
	case <-timer.C:
		f.Close()
		return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("port-forward to %s/%s did not become ready within %ds", target.Namespace, target.Pod, uint64(ForwardReadyTimeout/time.Second))}
	case <-ctx.Done():
		f.Close()
		return nil, ctx.Err()
	}
	eof := false
	wait := time.NewTimer(500 * time.Millisecond)
	select {
	case <-p.errDone:
		eof = true
	case <-wait.C:
	case <-ctx.Done():
	}
	wait.Stop()
	detail := reason.reason(eof)
	f.Close()
	return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("port-forward to %s/%s exited: %s", target.Namespace, target.Pod, detail)}
}
func (f *Forward) Close() error {
	f.closeOnce.Do(func() { f.process.close(); <-f.stdoutDone })
	return nil
}

// Alive matches the source pool's nonblocking child.try_wait() check.
func (f *Forward) Alive() bool {
	select {
	case <-f.process.done:
		return false
	case <-f.process.ctx.Done():
		return false
	default:
		return true
	}
}
