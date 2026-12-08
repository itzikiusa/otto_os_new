// Package localdap launches the host-authorized local Delve transport.
package localdap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxDiagnosticLine = 16 * 1024
const maxStartupDiagnostics = 4 * 1024
const maxPendingDiagnostics = 256 * 1024

// RunDelve keeps the adapter in the host-created process group. The first
// stderr line reports readiness, then stderr carries categorized diagnostics.
// Stdin and stdout carry only the unmodified DAP stream once ready.
func RunDelve(ctx context.Context, executable string, input io.Reader, output, diagnostic io.Writer) error {
	d := &diagnostics{out: diagnostic, port: make(chan uint16, 1)}
	cmd := exec.CommandContext(ctx, executable, "dap", "--listen=127.0.0.1:0")
	logs, logWriter, err := os.Pipe()
	if err != nil {
		return d.fail(err)
	}
	defer logs.Close()
	errorsPipe, errorWriter, err := os.Pipe()
	if err != nil {
		logWriter.Close()
		return d.fail(err)
	}
	defer errorsPipe.Close()
	cmd.Stdout, cmd.Stderr = logWriter, errorWriter
	err = cmd.Start()
	logWriter.Close()
	errorWriter.Close()
	if err != nil {
		return d.fail(fmt.Errorf("failed to spawn %q: %w", executable, err))
	}

	var readers sync.WaitGroup
	readers.Go(func() { drainLines(logs, func(line string) { d.record("stdout", line) }) })
	readers.Go(func() { drainLines(errorsPipe, func(line string) { d.record("stderr", line) }) })
	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waited)
	}()
	drained := make(chan struct{})
	go func() {
		readers.Wait()
		close(drained)
	}()
	defer func() {
		select {
		case <-waited:
		default:
			_ = cmd.Process.Kill()
			<-waited
		}
		// Close our read ends before joining if an adapter descendant kept
		// the diagnostic pipes open. The host owns the whole process group.
		_ = logs.Close()
		_ = errorsPipe.Close()
		<-drained
	}()

	deadline, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var port uint16
	select {
	case port = <-d.port:
	case <-drained:
		select {
		case port = <-d.port:
		default:
		}
	case <-deadline.Done():
	}
	if port == 0 {
		return d.fail(fmt.Errorf("DAP adapter 'dlv' failed to report listening port: %s", d.startupMessage()))
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port)))
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(deadline, "tcp4", address)
	if err != nil {
		return d.fail(fmt.Errorf("connect DAP %s: %w", address, err))
	}
	defer conn.Close()
	if err := d.ready(cmd.Process.Pid); err != nil {
		return err
	}
	tcp := conn.(*net.TCPConn)
	go func() {
		_, _ = io.Copy(tcp, input)
		_ = tcp.CloseWrite()
	}()
	outcome := make(chan error, 1)
	go func() {
		_, err := io.Copy(output, tcp)
		outcome <- err
	}()
	select {
	case err := <-outcome:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func announcedPort(line string) uint16 {
	const prefix = "DAP server listening at: "
	addr, ok := strings.CutPrefix(line, prefix)
	if !ok {
		return 0
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || host != "127.0.0.1" {
		return 0
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return 0
	}
	return uint16(n)
}

func drainLines(in io.Reader, emit func(string)) {
	r := bufio.NewReader(in)
	line := make([]byte, 0, 4096)
	truncated := false
	for {
		part, err := r.ReadSlice('\n')
		part = bytes.TrimSuffix(part, []byte("\n"))
		remaining := maxDiagnosticLine - len(line)
		truncated = truncated || len(part) > remaining
		line = append(line, part[:min(len(part), remaining)]...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err == nil || len(line) > 0 || truncated {
			if !truncated {
				line = bytes.TrimSuffix(line, []byte("\r"))
			}
			text := strings.ToValidUTF8(string(line), "\uFFFD")
			if truncated {
				text += "... [truncated]"
			}
			emit(text)
		}
		if err != nil {
			return
		}
		line = line[:0]
		truncated = false
	}
}

type diagnostics struct {
	mu      sync.Mutex
	out     io.Writer
	port    chan uint16
	found   bool
	started bool
	before  strings.Builder
	pending strings.Builder
}

func (d *diagnostics) record(category, line string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started {
		_, _ = fmt.Fprintf(d.out, "%s\t%s\n", category, line)
		return
	}
	if !d.found {
		if port := announcedPort(line); port != 0 {
			d.found = true
			d.port <- port
		} else if d.before.Len() < maxStartupDiagnostics {
			fmt.Fprintln(&d.before, line)
		}
		return
	}
	if d.pending.Len()+len(category)+len(line)+2 <= maxPendingDiagnostics {
		fmt.Fprintf(&d.pending, "%s\t%s\n", category, line)
	}
}

func (d *diagnostics) startupMessage() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.TrimSpace(d.before.String())
}

type startStatus struct {
	Ready bool   `json:"ready"`
	Error string `json:"error,omitempty"`
	PID   int    `json:"pid,omitempty"`
}

func (d *diagnostics) fail(err error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return errors.Join(err, json.NewEncoder(d.out).Encode(startStatus{Error: err.Error()}))
}

func (d *diagnostics) ready(pid int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := json.NewEncoder(d.out).Encode(startStatus{Ready: true, PID: pid}); err != nil {
		return err
	}
	d.started = true
	_, err := io.WriteString(d.out, d.pending.String())
	d.pending.Reset()
	return err
}
