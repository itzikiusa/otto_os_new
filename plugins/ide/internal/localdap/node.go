package localdap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type inspectorStartup struct {
	Ready bool   `json:"ready"`
	Error string `json:"error,omitempty"`
	PID   int    `json:"pid,omitempty"`
	Port  uint16 `json:"port,omitempty"`
	Path  string `json:"path,omitempty"`
}

type inspectorOutput struct {
	mu        sync.Mutex
	writer    io.Writer
	ready     chan inspectorStartup
	announced bool
	reported  bool
	boot      strings.Builder
	pending   strings.Builder
}

// RunNodeInspector supervises an ordinary local Node console until the host
// drops the control pipe. The host owns the process group and speaks CDP to the
// returned loopback endpoint. The Node process gets an open, unused stdin, as
// on the native route. Its stdout and stderr become categorized host messages.
func RunNodeInspector(ctx context.Context, executable string, args []string, control io.Reader, diagnostic io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, control)
		cancel()
	}()

	logs := &inspectorOutput{writer: diagnostic, ready: make(chan inspectorStartup, 1)}
	cmd := exec.CommandContext(ctx, executable, append([]string{"--inspect-brk=127.0.0.1:0"}, args...)...)
	nodeInput, err := cmd.StdinPipe()
	if err != nil {
		return logs.fail(err)
	}
	defer nodeInput.Close()
	stdout, stdoutWriter, err := os.Pipe()
	if err != nil {
		return logs.fail(err)
	}
	defer stdout.Close()
	stderr, stderrWriter, err := os.Pipe()
	if err != nil {
		stdoutWriter.Close()
		return logs.fail(err)
	}
	defer stderr.Close()
	cmd.Stdout, cmd.Stderr = stdoutWriter, stderrWriter
	err = cmd.Start()
	stdoutWriter.Close()
	stderrWriter.Close()
	if err != nil {
		return logs.fail(fmt.Errorf("failed to spawn %q: %w", executable, err))
	}

	var readers sync.WaitGroup
	readers.Go(func() { drainLines(stdout, func(line string) { logs.line("stdout", line) }) })
	readers.Go(func() { drainLines(stderr, func(line string) { logs.line("stderr", line) }) })
	waited := make(chan struct{})
	go func() {
		// Node's exit status is observed through the established DAP stream.
		_ = cmd.Wait()
		close(waited)
	}()
	drained := make(chan struct{})
	go func() {
		readers.Wait()
		close(drained)
	}()
	defer func() {
		cancel()
		<-waited
		// A descendant can inherit the pipes. Close our ends before waiting
		// on the readers, then let the host finish its process group cleanup.
		_ = stdout.Close()
		_ = stderr.Close()
		<-drained
	}()

	deadline, stopTimer := context.WithTimeout(ctx, 15*time.Second)
	defer stopTimer()
	var endpoint inspectorStartup
	select {
	case endpoint = <-logs.ready:
	case <-drained:
		select {
		case endpoint = <-logs.ready:
		default:
		}
	case <-deadline.Done():
	}
	if endpoint.Port == 0 {
		return logs.startupFailure()
	}
	endpoint.PID = cmd.Process.Pid
	if err := logs.report(endpoint); err != nil {
		return err
	}
	select {
	case <-waited:
		select {
		case <-drained:
		case <-ctx.Done():
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func inspectorEndpoint(line string) (uint16, string) {
	raw, ok := strings.CutPrefix(line, "Debugger listening on ")
	if !ok || strings.ContainsAny(raw, "\t\r\n ") || len(raw) > 1024 {
		return 0, ""
	}
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Scheme != "ws" || endpoint.Hostname() != "127.0.0.1" ||
		endpoint.User != nil || endpoint.ForceQuery || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return 0, ""
	}
	port, err := strconv.ParseUint(endpoint.Port(), 10, 16)
	if err != nil || port == 0 || !strings.HasPrefix(endpoint.EscapedPath(), "/") {
		return 0, ""
	}
	return uint16(port), endpoint.EscapedPath()
}

func inspectorBanner(line string) bool {
	return strings.HasPrefix(line, "Debugger listening on ") ||
		strings.HasPrefix(line, "For help, see: https://nodejs.org") ||
		strings.HasPrefix(line, "Debugger attached.") ||
		strings.HasPrefix(line, "Waiting for the debugger to disconnect")
}

func (o *inspectorOutput) line(kind, line string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if kind == "stderr" {
		if !o.announced {
			if port, path := inspectorEndpoint(line); port != 0 {
				o.announced = true
				o.ready <- inspectorStartup{Ready: true, Port: port, Path: path}
				return
			}
			remaining := maxStartupDiagnostics - o.boot.Len()
			if remaining > 0 {
				text := line + "\n"
				o.boot.WriteString(text[:min(remaining, len(text))])
			}
			return
		}
		if inspectorBanner(line) {
			return
		}
	}
	if o.reported {
		_, _ = fmt.Fprintf(o.writer, "%s\t%s\n", kind, line)
	} else if o.pending.Len()+len(kind)+len(line)+2 <= maxPendingDiagnostics {
		fmt.Fprintf(&o.pending, "%s\t%s\n", kind, line)
	}
}

func (o *inspectorOutput) startupFailure() error {
	o.mu.Lock()
	message := strings.TrimSpace(o.boot.String())
	o.mu.Unlock()
	return o.fail(fmt.Errorf("node --inspect-brk did not expose inspector endpoint: %s", message))
}

func (o *inspectorOutput) fail(err error) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return errors.Join(err, json.NewEncoder(o.writer).Encode(inspectorStartup{Error: err.Error()}))
}

func (o *inspectorOutput) report(status inspectorStartup) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := json.NewEncoder(o.writer).Encode(status); err != nil {
		return err
	}
	o.reported = true
	if o.pending.Len() == 0 {
		return nil
	}
	_, err := io.WriteString(o.writer, o.pending.String())
	o.pending.Reset()
	return err
}
