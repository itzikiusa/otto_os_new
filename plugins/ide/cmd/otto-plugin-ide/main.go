// Command otto-plugin-ide serves Otto's private worker protocol on stdin/stdout.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"

	jupytersession "github.com/itzikiusa/otto-plugin-ide/internal/jupytersession"
	"github.com/itzikiusa/otto-plugin-ide/internal/locallsp"
	"github.com/itzikiusa/otto-plugin-ide/internal/outline"
	"github.com/itzikiusa/otto-plugin-ide/internal/workertelemetry"
	"github.com/itzikiusa/otto-plugin-ide/internal/workspaceedit"
)

const (
	protocolVersion = 1
	maxFrame        = 16 * 1024 * 1024
)

type request struct {
	Version   int             `json:"version"`
	Operation string          `json:"operation,omitempty"`
	Input     json.RawMessage `json:"input"`
	Telemetry json.RawMessage `json:"telemetry,omitempty"`
}

type response struct {
	Version   int                          `json:"version"`
	Output    any                          `json:"output,omitempty"`
	Error     string                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

func process(frame []byte) response {
	var request request
	if err := json.Unmarshal(frame, &request); err != nil || request.Version != protocolVersion {
		return response{Version: protocolVersion, Error: "invalid worker request"}
	}
	invocation := workertelemetry.Start(request.Telemetry)
	output, err := handleInput(request.Operation, request.Input)
	reply := response{Version: protocolVersion, Telemetry: invocation.Finish(err == nil)}
	if err != nil {
		reply.Error = err.Error()
	} else {
		reply.Output = output
	}
	return reply
}

func handleInput(operation string, input json.RawMessage) (any, error) {
	switch operation {
	case "":
		return outline.Handle(input)
	case workspaceedit.Operation:
		return workspaceedit.Handle(input)
	default:
		return nil, fmt.Errorf("unsupported IDE worker operation")
	}
}

func serve(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		reply, err := json.Marshal(process(scanner.Bytes()))
		if err != nil || len(reply) >= maxFrame {
			reply = []byte(`{"version":1,"error":"invalid or oversized worker response"}`)
		}
		if _, err := output.Write(append(reply, '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func main() {
	if len(os.Args) == 1 {
		if err := serve(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--ssh-debug-delve-protocol" {
		if sshDebugDelveProtocol == "" {
			os.Exit(1)
		}
		if _, err := fmt.Fprintln(os.Stdout, sshDebugDelveProtocol); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--ssh-debug-delve" {
		if err := runSSHDebugDelve(); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "--ssh-debug-dap-protocol" || os.Args[1] == "--ssh-lldb-dap-protocol") {
		if sshDebugDAPProtocol == "" {
			os.Exit(1)
		}
		if _, err := fmt.Fprintln(os.Stdout, sshDebugDAPProtocol); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "--ssh-debug-dap" || os.Args[1] == "--ssh-lldb-dap") {
		if err := runSSHDebugDAP(); err != nil {
			fmt.Fprintln(os.Stderr, "SSH debugger transport failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--ssh-editor-lsp-protocol" {
		if sshEditorLSPProtocol == "" {
			os.Exit(1)
		}
		if _, err := fmt.Fprintln(os.Stdout, sshEditorLSPProtocol); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--ssh-editor-lsp" {
		if err := runSSHEditorLSP(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--local-editor-lsp-protocol" {
		if _, err := fmt.Fprintln(os.Stdout, localEditorLSPProtocolVersion); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--local-editor-lsp-profile" {
		if !locallsp.SupportsBuiltinProfile(os.Args[2]) {
			os.Exit(1)
		}
		if _, err := fmt.Fprintln(os.Stdout, localEditorLSPProtocolVersion); err != nil {
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "--local-editor-lsp" {
		if err := runLocalEditorLSP(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--local-debug-dap-profile" {
		if !supportsLocalDAP(os.Args[2]) {
			os.Exit(1)
		}
		if _, err := fmt.Fprintln(os.Stdout, 1); err != nil {
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "--local-debug-dap" {
		if err := runLocalDAP(os.Args[2:]); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--local-python-notebook-protocol" {
		if notebookProtocol == "" {
			os.Exit(1)
		}
		if _, err := fmt.Fprintln(os.Stdout, notebookProtocol); err != nil {
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "--local-python-notebook" {
		if err := runLocalNotebook(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--local-jupyter-session" {
		if err := jupytersession.Run(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "local Jupyter session ended:", err)
			os.Exit(1)
		}
		return
	}
	fmt.Fprintln(os.Stderr, "unknown IDE worker mode")
	os.Exit(1)
}
