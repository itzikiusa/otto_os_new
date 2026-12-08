// Command otto-plugin-personal-agents serves the private cadence worker protocol.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-personal-agents/internal/workertelemetry"
)

const (
	protocolVersion = 1
	maxFrame        = 16 * 1024 * 1024
)

type request struct {
	Version   int             `json:"version"`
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
	var req request
	if err := json.Unmarshal(frame, &req); err != nil || req.Version != protocolVersion {
		return response{Version: protocolVersion, Error: "invalid worker request"}
	}
	invocation := workertelemetry.Start(req.Telemetry)
	output, err := evaluate(req.Input)
	reply := response{Version: protocolVersion, Output: output, Telemetry: invocation.Finish(err == nil)}
	if err != nil {
		reply.Error = err.Error()
	}
	return reply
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
	if len(os.Args) != 1 || serve(os.Stdin, os.Stdout) != nil {
		os.Exit(1)
	}
}
