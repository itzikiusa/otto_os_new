// Command otto-plugin-browser serves the Browser worker on stdin and stdout.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-browser/internal/browserreader"
	"github.com/itzikiusa/otto-plugin-browser/internal/browserstate"
	"github.com/itzikiusa/otto-plugin-browser/internal/workertelemetry"
)

const protocolVersion = 1
const maxFrame = 16 * 1024 * 1024

type input struct {
	Operation string                 `json:"operation"`
	TabPatch  *browserstate.TabPatch `json:"tab_patch"`
	History   *browserstate.History  `json:"history"`
	Reader    *browserreader.Input   `json:"reader"`
}

type request struct {
	Version   int             `json:"version"`
	Input     input           `json:"input"`
	Telemetry json.RawMessage `json:"telemetry"`
}

type response struct {
	Version   int                          `json:"version"`
	Output    any                          `json:"output,omitempty"`
	Error     string                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

func dispatch(in input) (any, error) {
	switch in.Operation {
	case "plan_tab_patch":
		if in.TabPatch != nil && (in.TabPatch.Mode == "reader" || in.TabPatch.Mode == "live") {
			return browserstate.PlanTabPatch(*in.TabPatch), nil
		}
	case "extract_reader":
		if in.Reader != nil {
			return browserreader.Extract(*in.Reader)
		}
	case "project_history":
		if in.History != nil && in.History.EntryCount >= 0 {
			switch in.History.Direction {
			case "", "back", "forward":
				return browserstate.ProjectHistory(*in.History), nil
			}
		}
	}
	return nil, errors.New("invalid Browser worker operation or input")
}

func process(frame []byte) response {
	var req request
	if err := json.Unmarshal(frame, &req); err != nil || req.Version != protocolVersion {
		return response{Version: protocolVersion, Error: "invalid worker request"}
	}
	timing := workertelemetry.Start(req.Telemetry)
	out, err := dispatch(req.Input)
	reply := response{Version: protocolVersion, Telemetry: timing.Finish(err == nil)}
	if err == nil {
		reply.Output = out
	} else {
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
