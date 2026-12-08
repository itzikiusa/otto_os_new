// Command otto-plugin-product serves Product's private worker protocol.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-product/internal/refinement"
	"github.com/itzikiusa/otto-plugin-product/internal/transcriptsearch"
	"github.com/itzikiusa/otto-plugin-product/internal/workertelemetry"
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

func search(input json.RawMessage) (int, error) {
	var query struct {
		Text   *string `json:"text"`
		Needle string  `json:"needle"`
		Folded bool    `json:"folded"`
		Budget int     `json:"budget"`
	}
	if err := json.Unmarshal(input, &query); err != nil || query.Text == nil {
		return 0, errors.New("invalid transcript search input")
	}
	return transcriptsearch.Count(*query.Text, query.Needle, query.Folded, query.Budget)
}

func operation(input json.RawMessage) (any, error) {
	var route struct {
		Operation string  `json:"operation"`
		Raw       *string `json:"raw"`
	}
	if json.Unmarshal(input, &route) == nil && route.Operation == "refinement_turn" {
		if route.Raw == nil {
			return nil, errors.New("invalid refinement turn input")
		}
		return struct {
			Turn *refinement.Turn `json:"turn"`
		}{Turn: refinement.Parse(*route.Raw)}, nil
	}
	return search(input)
}

func process(frame []byte) response {
	var req request
	if err := json.Unmarshal(frame, &req); err != nil || req.Version != protocolVersion {
		return response{Version: protocolVersion, Error: "invalid worker request"}
	}
	invocation := workertelemetry.Start(req.Telemetry)
	output, err := operation(req.Input)
	reply := response{Version: protocolVersion, Telemetry: invocation.Finish(err == nil)}
	if err != nil {
		reply.Error = err.Error()
	} else {
		reply.Output = output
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
	if err := serve(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}
