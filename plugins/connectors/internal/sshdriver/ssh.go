// Package sshdriver prepares interactive OpenSSH argv and runs native probes
// on host-authorized connection profiles.
package sshdriver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/rustutf8"
)

const (
	probeTimeout       = 10 * time.Second
	maxDiagnosticBytes = 64 * 1024
)

type Profile struct {
	Host             string          `json:"host"`
	User             string          `json:"user"`
	IdentityFile     string          `json:"identity_file"`
	Jump             string          `json:"jump"`
	Port             json.RawMessage `json:"port"`
	Shell            string          `json:"shell"`
	HasAliveInterval bool            `json:"has_alive_interval"`
	HasAliveCount    bool            `json:"has_alive_count"`
}

type Command struct {
	Program string   `json:"program"`
	Args    []string `json:"args"`
}

func invalid(detail string) error {
	return core.Error{Kind: core.Invalid, Detail: detail}
}

func checkParam(key, value string) error {
	if strings.HasPrefix(value, "-") || strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return invalid("ssh: param '" + key + "' must not start with '-' or contain whitespace")
	}
	return nil
}

func portText(raw json.RawMessage) (string, error) {
	s := string(raw)
	if s == "" || s == "null" {
		return "", nil
	}
	if strings.HasPrefix(s, "\"") {
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", invalid("ssh: param 'port' must be a port number")
		}
		if s == "" {
			return "", nil
		}
		s = strings.TrimPrefix(s, "+")
	}
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil {
		return "", invalid("ssh: param 'port' must be a port number")
	}
	return strconv.FormatUint(n, 10), nil
}

func jumpArgs(jump, identity string) []string {
	if identity == "" || strings.Contains(jump, ",") {
		return []string{"-J", jump}
	}
	quote := func(value string) string {
		return "'" + strings.NewReplacer("%", "%%", "'", `'\''`).Replace(value) + "'"
	}
	target := jump
	proxy := "ssh -i " + quote(identity) + " -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 -o GSSAPIAuthentication=no -o ControlMaster=no -o ControlPath=none"
	if colon := strings.LastIndexByte(jump, ':'); colon >= 0 {
		host, port := jump[:colon], jump[colon+1:]
		if _, err := strconv.ParseUint(strings.TrimPrefix(port, "+"), 10, 16); err == nil &&
			(strings.HasSuffix(host, "]") || !strings.Contains(host, ":")) {
			target = host
			proxy += " -p " + port
		}
	}
	target = strings.NewReplacer("[", "", "]", "").Replace(target)
	return []string{"-o", "ProxyCommand=" + proxy + " -W %h:%p -- " + quote(target)}
}

func Plan(profile Profile) (Command, error) {
	if profile.Host == "" {
		shell := profile.Shell
		if shell == "" {
			shell = "bash"
		}
		return Command{Program: shell, Args: []string{"-l"}}, nil
	}
	if err := checkParam("host", profile.Host); err != nil {
		return Command{}, err
	}
	args := []string{"-o", "StrictHostKeyChecking=accept-new"}
	if !profile.HasAliveInterval {
		args = append(args, "-o", "ServerAliveInterval=15")
	}
	if !profile.HasAliveCount {
		args = append(args, "-o", "ServerAliveCountMax=2")
	}
	if profile.IdentityFile != "" {
		args = append(args, "-i", profile.IdentityFile, "-o", "IdentitiesOnly=yes")
	}
	port, err := portText(profile.Port)
	if err != nil {
		return Command{}, err
	}
	if port != "" {
		args = append(args, "-p", port)
	}
	if profile.Jump != "" {
		if err := checkParam("jump", profile.Jump); err != nil {
			return Command{}, err
		}
		args = append(args, jumpArgs(profile.Jump, profile.IdentityFile)...)
	}
	if err := checkParam("user", profile.User); err != nil {
		return Command{}, err
	}
	destination := profile.Host
	if profile.User != "" {
		destination = profile.User + "@" + destination
	}
	return Command{Program: "ssh", Args: append(args, "--", destination)}, nil
}

type ProbeResult struct {
	Kind       string `json:"kind"`
	LatencyMS  uint64 `json:"latency_ms"`
	Stderr     string `json:"stderr,omitempty"`
	ExitStatus string `json:"exit_status,omitempty"`
	Message    string `json:"message,omitempty"`
	NotFound   bool   `json:"not_found,omitempty"`
}

func Probe(ctx context.Context, profile Profile) (ProbeResult, error) {
	timeout, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	result, err := probe(timeout, "ssh", profile)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return ProbeResult{Kind: "timeout", LatencyMS: uint64(probeTimeout.Milliseconds())}, nil
	}
	return result, err
}

type diagnostic []byte

func (d *diagnostic) Write(p []byte) (int, error) {
	*d = append(*d, p[:min(len(p), maxDiagnosticBytes-len(*d))]...)
	return len(p), nil
}

func probe(ctx context.Context, executable string, profile Profile) (ProbeResult, error) {
	if profile.Host == "" {
		return ProbeResult{}, invalid("ssh: host is required for a connection test")
	}
	spec, err := Plan(profile)
	if err != nil {
		return ProbeResult{}, err
	}
	args := []string{"-o", "BatchMode=yes", "-o", "GSSAPIAuthentication=no",
		"-o", "StrictHostKeyChecking=accept-new", "-o", "ConnectTimeout=5"}
	args = append(args, spec.Args...)
	args = append(args, "exit")
	cmd := exec.CommandContext(ctx, executable, args...)
	configureProbeProcess(cmd)
	var stderr diagnostic
	cmd.Stderr = &stderr
	cmd.WaitDelay = 250 * time.Millisecond
	start := time.Now()
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return ProbeResult{}, ctx.Err()
		}
		return ProbeResult{Kind: "start_error", Message: err.Error(),
			NotFound: errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound)}, nil
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ProbeResult{}, ctx.Err()
	}
	ms := uint64(time.Since(start).Milliseconds())
	if err == nil {
		return ProbeResult{Kind: "ok", LatencyMS: ms}, nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return ProbeResult{Kind: "wait_error", Message: err.Error()}, nil
	}
	return ProbeResult{
		Kind: "exit", LatencyMS: ms, Stderr: rustutf8.Lossy(stderr),
		ExitStatus: probeExitStatus(exit.ProcessState),
	}, nil
}

func defaultExitStatus(state *os.ProcessState) string {
	if state.ExitCode() >= 0 {
		return fmt.Sprintf("exit status: %d", state.ExitCode())
	}
	return state.String()
}
