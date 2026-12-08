// Command otto-plugin-git serves Otto's private worker protocol on stdin/stdout.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-git/internal/history"
	"github.com/itzikiusa/otto-plugin-git/internal/mutation"
	"github.com/itzikiusa/otto-plugin-git/internal/status"
	"github.com/itzikiusa/otto-plugin-git/internal/workertelemetry"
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

func process(frame []byte, handle func(json.RawMessage) (any, error)) response {
	var request request
	if err := json.Unmarshal(frame, &request); err != nil || request.Version != protocolVersion {
		return response{Version: protocolVersion, Error: "invalid worker request"}
	}
	invocation := workertelemetry.Start(request.Telemetry)
	output, err := handle(request.Input)
	reply := response{Version: protocolVersion, Telemetry: invocation.Finish(err == nil)}
	if err != nil {
		reply.Error = err.Error()
	} else {
		reply.Output = output
	}
	return reply
}

func dispatch(input json.RawMessage) (any, error) {
	var route struct {
		Operation json.RawMessage `json:"operation"`
	}
	if err := json.Unmarshal(input, &route); err != nil || len(route.Operation) == 0 {
		return status.Handle(input)
	}
	var operation string
	if err := json.Unmarshal(route.Operation, &operation); err != nil {
		return nil, fmt.Errorf("decode Git operation: %w", err)
	}
	if operation == "" || operation == "status" {
		return status.Handle(input)
	}
	return history.Handle(input)
}

func serve(input io.Reader, output io.Writer, handle func(json.RawMessage) (any, error)) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		reply, err := json.Marshal(process(scanner.Bytes(), handle))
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
	handle := dispatch
	if len(os.Args) > 1 {
		if len(os.Args) != 2 || os.Args[1] != "--mutations" {
			os.Exit(2)
		}
		handle = mutation.Handle
	}
	if err := serve(os.Stdin, os.Stdout, handle); err != nil {
		os.Exit(1)
	}
}
