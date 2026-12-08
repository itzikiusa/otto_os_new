// Command otto-plugin-mcp serves Otto's private worker protocol on stdin/stdout.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-mcp/internal/catalog"
	"github.com/itzikiusa/otto-plugin-mcp/internal/workertelemetry"
)

const (
	protocolVersion = 1
	maxFrame        = 16 * 1024 * 1024
)

type request struct {
	Version   int             `json:"version"`
	Input     json.RawMessage `json:"input"`
	Telemetry json.RawMessage `json:"telemetry"`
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
	output, err := dispatch(request.Input)
	measurement := invocation.Finish(err == nil)
	if err != nil {
		return response{Version: protocolVersion, Error: err.Error(), Telemetry: measurement}
	}
	return response{Version: protocolVersion, Output: output, Telemetry: measurement}
}

func dispatch(input json.RawMessage) (any, error) {
	var route struct {
		Op string `json:"op"`
	}
	if json.Unmarshal(input, &route) == nil && route.Op == "enabled-library" {
		return catalog.EnabledLibrary(input)
	}
	return catalog.Project(input)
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
	if err := serve(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}
