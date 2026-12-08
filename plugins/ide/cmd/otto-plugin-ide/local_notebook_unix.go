//go:build unix

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-ide/internal/workertelemetry"
)

const notebookProtocol = "1"

type notebookStartup struct {
	PID       int                          `json:"pid,omitempty"`
	Status    string                       `json:"status"`
	Errno     syscall.Errno                `json:"errno,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

func runLocalNotebook(args []string, input io.Reader, output io.Writer) error {
	if len(args) != 3 || !filepath.IsAbs(args[0]) {
		return errors.New("invalid local notebook startup")
	}
	invocation := workertelemetry.Start(json.RawMessage(args[2]))
	reply := func(status string, pid int, errno syscall.Errno) error {
		return json.NewEncoder(output).Encode(notebookStartup{
			PID: pid, Status: status, Errno: errno, Telemetry: invocation.Finish(status == "ready"),
		})
	}

	// The host resolves the interpreter, cwd and environment and owns the
	// process group. Python shares that group with its supervisor.
	command := exec.Command(args[0], "-u", "-c", args[1])
	toPython, err := command.StdinPipe()
	if err != nil {
		return reply("stdin", 0, 0)
	}
	defer toPython.Close()
	fromPython, err := command.StdoutPipe()
	if err != nil {
		return reply("stdout", 0, 0)
	}
	defer fromPython.Close()
	if err := command.Start(); err != nil {
		var errno syscall.Errno
		errors.As(err, &errno)
		return reply("spawn", 0, errno)
	}

	orphaned := false
	defer func() {
		_ = command.Process.Kill()
		_ = command.Wait()
		// The host creates a private process group. A manual invocation
		// must never signal the caller's group.
		if orphaned {
			owner := os.Getpid()
			if group, err := syscall.Getpgid(0); err == nil && group == owner {
				_ = syscall.Kill(-group, syscall.SIGKILL)
			}
		}
	}()

	inputClosed := make(chan struct{})
	go func() {
		_, _ = io.Copy(toPython, input)
		_ = toPython.Close()
		close(inputClosed)
	}()

	reader := bufio.NewReader(fromPython)
	type pythonBanner struct {
		line []byte
		err  error
	}
	banner := make(chan pythonBanner, 1)
	go func() {
		line, err := reader.ReadBytes('\n')
		banner <- pythonBanner{line: line, err: err}
	}()

	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case first := <-banner:
		if first.err != nil && first.err != io.EOF {
			return reply("read", 0, 0)
		}
		if len(first.line) == 0 {
			return reply("exited", 0, 0)
		}
		status := "ready"
		if !utf8.Valid(first.line) {
			status = "encoding"
		}
		if err := reply(status, command.Process.Pid, 0); err != nil {
			return err
		}
		if _, err := output.Write(first.line); err != nil {
			return err
		}
	case <-timer.C:
		return reply("timeout", 0, 0)
	case <-inputClosed:
		orphaned = true
		return nil
	}

	outputDone := make(chan error, 1)
	go func() {
		// Preserve the existing JSON line stream and reader backpressure.
		_, err := io.Copy(output, reader)
		outputDone <- err
	}()
	select {
	case err := <-outputDone:
		return err
	case <-inputClosed:
		orphaned = true
		return nil
	}
}
