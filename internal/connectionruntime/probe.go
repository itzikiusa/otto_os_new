// Package connectionruntime executes the source CLI connectivity probes. Saved
// database probes may use this only as the source's absent-DbTester fallback;
// native database drivers and terminal SessionManager lifecycles are separate.
package connectionruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"otto/internal/connectioncmd"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/sshplan"
)

const TestTimeout = 10 * time.Second
const timeoutHint = "the host didn't answer in time. Check the VPN, firewall / security group, the port, or the jump host"

type Output struct {
	Stdout, Stderr []byte
	ExitCode       int
	Signal         string
}
type Executor interface {
	Run(context.Context, sshplan.CommandSpec, []byte) (Output, error)
}
type ExecutorFunc func(context.Context, sshplan.CommandSpec, []byte) (Output, error)

func (f ExecutorFunc) Run(ctx context.Context, s sshplan.CommandSpec, input []byte) (Output, error) {
	return f(ctx, s, input)
}

type Options struct {
	Executor Executor
	Terminal sshplan.TerminalOptions
	Timeout  time.Duration
}

// Probe never authorizes: the HTTP/service caller must check configure and
// workspace/resource access first. It does not read credentials or persist rows.
// Like the source service, key-permission warnings are overlaid by the caller.
func Probe(ctx context.Context, c connectionsrepo.Connection, secret *string, o Options) (connectionshttp.TestResponse, error) {
	if message := missingTarget(c); message != "" {
		return connectionshttp.TestResponse{Message: message}, nil
	}
	spec, warn, e := connectioncmd.BuildCommand(c, secret, o.Terminal)
	if e != nil {
		return connectionshttp.TestResponse{}, e
	}
	spec, input := probeSpec(c.Kind, spec)
	executor := o.Executor
	if executor == nil {
		executor = OSExecutor{}
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = TestTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	started := time.Now()
	output, e := executor.Run(probeCtx, spec, input)
	response := connectionshttp.TestResponse{WarnArgv: warn}
	if errors.Is(e, context.DeadlineExceeded) {
		ms := uint64(timeout.Milliseconds())
		response.LatencyMS = &ms
		response.Message = fmt.Sprintf("timed out after %ds", int64(timeout/time.Second))
		hint := timeoutHint
		response.Hint = &hint
		return response, nil
	}
	if e != nil {
		var start *StartError
		var path *os.PathError
		if errors.As(e, &start) || errors.As(e, &path) {
			response.Message = fmt.Sprintf("failed to start %s: %v", spec.Program, e)
			if errors.Is(e, os.ErrNotExist) || errors.Is(e, exec.ErrNotFound) {
				hint := fmt.Sprintf("`%s` isn't installed or isn't on the daemon's PATH", spec.Program)
				response.Hint = &hint
			}
		} else {
			response.Message = "process error: " + e.Error()
		}
		return response, nil
	}
	ms := uint64(time.Since(started).Milliseconds())
	response.LatencyMS = &ms
	if output.ExitCode == 0 && output.Signal == "" {
		response.OK = true
		response.Message = "ok"
		return response, nil
	}
	stderr := strings.ToValidUTF8(string(output.Stderr), "\ufffd")
	line := ""
	if spec.Program == "ssh" {
		line, response.Hint = sshplan.DiagnoseSSH(stderr)
	} else {
		for _, s := range strings.Split(stderr, "\n") {
			if strings.TrimSpace(s) != "" {
				line = strings.TrimSpace(s)
				break
			}
		}
	}
	if line != "" {
		response.Message = redactSecrets(line)
	} else if output.Signal != "" {
		response.Message = "exited with " + output.Signal
	} else {
		response.Message = fmt.Sprintf("exited with exit status: %d", output.ExitCode)
	}
	return response, nil
}
func missingTarget(c connectionsrepo.Connection) string {
	key := "host"
	switch c.Kind {
	case connectionsrepo.Mongodb:
		key = "conn_string"
	case connectionsrepo.Custom:
		key = "command_template"
	}
	var p map[string]json.RawMessage
	_ = json.Unmarshal(c.Params, &p)
	var value string
	_ = json.Unmarshal(p[key], &value)
	if strings.TrimSpace(value) != "" {
		return ""
	}
	switch key {
	case "host":
		return "No host is set, so there is nothing to test — add a host (it only opens a local shell as-is)."
	case "conn_string":
		return "No connection string is set, so there is nothing to test."
	default:
		return "No command template is set, so there is nothing to test."
	}
}
func probeSpec(k connectionsrepo.ConnectionKind, s sshplan.CommandSpec) (sshplan.CommandSpec, []byte) {
	switch k {
	case connectionsrepo.SSH:
		target := ""
		if n := len(s.Args); n > 0 {
			target = s.Args[n-1]
			s.Args = s.Args[:n-1]
		}
		args := []string{"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", "-o", "ConnectTimeout=5"}
		args = append(args, s.Args...)
		if target != "" {
			args = append(args, target)
		}
		s.Args = append(args, "exit")
	case connectionsrepo.Mysql, connectionsrepo.Clickhouse, connectionsrepo.Postgres:
		return s, []byte("SELECT 1;\n")
	case connectionsrepo.Redis:
		return s, []byte("PING\n")
	case connectionsrepo.Mongodb:
		s.Args = append(s.Args, "--quiet", "--eval", "db.runCommand({ping:1})")
	}
	return s, nil
}
func redactSecrets(s string) string {
	out := []string{}
	next := false
	for _, tok := range strings.Fields(s) {
		if next {
			out = append(out, "<redacted>")
			next = false
			continue
		}
		if tok == "--password" || tok == "-p" {
			out = append(out, tok)
			next = true
		} else if strings.HasPrefix(tok, "--password=") {
			out = append(out, "--password=<redacted>")
		} else {
			if i := strings.Index(tok, "://"); i >= 0 {
				start := i + 3
				end := len(tok)
				if j := strings.IndexByte(tok[start:], '/'); j >= 0 {
					end = start + j
				}
				if at := strings.LastIndexByte(tok[start:end], '@'); at >= 0 {
					tok = tok[:start] + tok[start+at+1:]
				}
			}
			out = append(out, tok)
		}
	}
	return strings.Join(out, " ")
}
