// Command otto-plugin-ci projects guarded Jenkins reads over Otto's private IPC.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-ci/internal/jenkins"
	"github.com/itzikiusa/otto-plugin-ci/internal/workertelemetry"
)

const (
	protocolVersion = 1
	maxFrame        = 16 * 1024 * 1024
)

type request struct {
	Version   int             `json:"version"`
	Input     jenkins.Input   `json:"input"`
	Telemetry json.RawMessage `json:"telemetry"`
}

type response struct {
	Version   int                          `json:"version"`
	Output    any                          `json:"output,omitempty"`
	Error     string                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

func process(data []byte) response {
	var req request
	if err := json.Unmarshal(data, &req); err != nil || req.Version != protocolVersion {
		return response{Version: protocolVersion, Error: "invalid CI worker request"}
	}
	invocation := workertelemetry.Start(req.Telemetry)
	output, err := jenkins.Project(req.Input)
	reply := response{Version: protocolVersion, Telemetry: invocation.Finish(err == nil)}
	if err != nil {
		reply.Error = "invalid Jenkins read reply"
	} else {
		reply.Output = output
	}
	return reply
}

func serve(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		frame, err := json.Marshal(process(scanner.Bytes()))
		if err != nil || len(frame) >= maxFrame {
			frame = []byte(`{"version":1,"error":"oversized CI worker reply"}`)
		}
		if _, err := output.Write(append(frame, '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func main() {
	if len(os.Args) != 1 {
		os.Exit(2)
	}
	if err := serve(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}
