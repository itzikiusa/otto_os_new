package main

import (
	"bufio"
	"encoding/json"
	"io"

	"github.com/itzikiusa/otto-plugin-rooms/internal/terminalfind"
	"github.com/itzikiusa/otto-plugin-rooms/internal/workertelemetry"
)

type terminalRequest struct {
	Version    int             `json:"version"`
	ID         uint64          `json:"id"`
	Operation  string          `json:"operation"`
	Scrollback []byte          `json:"scrollback"`
	Query      string          `json:"query"`
	Telemetry  json.RawMessage `json:"telemetry"`
}

type terminalResponse struct {
	Version   int                          `json:"version"`
	ID        uint64                       `json:"id"`
	Output    any                          `json:"output,omitempty"`
	Error     *terminalError               `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

type terminalError struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// Each worker owns one immutable terminal snapshot. Closing stdin releases it.
func serveTerminalSearch(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	encoder := json.NewEncoder(output)
	encoder.SetEscapeHTML(false)
	var index *terminalfind.Index
	for scanner.Scan() {
		var req terminalRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil || req.Version != protocolVersion || req.ID == 0 {
			if err := encoder.Encode(terminalResponse{
				Version: protocolVersion,
				ID:      req.ID,
				Error:   &terminalError{Code: "invalid", Detail: "invalid terminal worker request"},
			}); err != nil {
				return err
			}
			continue
		}
		reply := terminalResponse{Version: protocolVersion, ID: req.ID}
		invocation := workertelemetry.Start(req.Telemetry)
		switch {
		case req.Operation == "prepare" && index == nil && req.Query == "":
			ready, err := terminalfind.New(req.Scrollback)
			if err != nil {
				reply.Error = &terminalError{Code: "invalid", Detail: "invalid terminal snapshot"}
			} else {
				index = ready
				reply.Output = index.LineCount()
			}
		case req.Operation == "search" && index != nil && req.Scrollback == nil:
			matches, err := index.Search(req.Query)
			if err != nil {
				reply.Error = &terminalError{Code: "invalid", Detail: "invalid terminal query"}
			} else {
				reply.Output = matches
			}
		default:
			reply.Error = &terminalError{Code: "invalid", Detail: "invalid terminal worker operation"}
		}
		reply.Telemetry = invocation.Finish(reply.Error == nil)
		if err := encoder.Encode(reply); err != nil {
			return err
		}
	}
	return scanner.Err()
}
