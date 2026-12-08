// Command otto-plugin-vault serves Otto's private first-party worker protocol.
package main

import (
	"bufio"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-vault/internal/graph"
	"github.com/itzikiusa/otto-plugin-vault/internal/okf"
	"github.com/itzikiusa/otto-plugin-vault/internal/switcher"
	"github.com/itzikiusa/otto-plugin-vault/internal/workertelemetry"
)

const (
	protocolVersion = 1
	maxFrame        = 16 * 1024 * 1024
)

type request struct {
	Version   int             `json:"version"`
	Input     *workerInput    `json:"input"`
	Telemetry json.RawMessage `json:"telemetry"`
}

type workerInput struct {
	graph.Input
	Columns  *graph.Columns `json:"columns"`
	Switcher *switcherInput `json:"switcher"`
	CheckOKF *okfInput      `json:"check_okf"`
}

type response struct {
	Version   int                          `json:"version"`
	Output    any                          `json:"output,omitempty"`
	Error     string                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

type switcherInput struct {
	Snapshot   uint64                `json:"snapshot"`
	Query      string                `json:"query"`
	Candidates *[]switcher.Candidate `json:"candidates"`
}

type okfInput struct {
	Rows []okf.Row `json:"rows"`
}

type switcherOutput struct {
	Found bool           `json:"found"`
	Hits  []switcher.Hit `json:"hits"`
}

type worker struct {
	snapshot uint64
	ranker   *switcher.Ranker
}

func (w *worker) process(frame []byte) response {
	var request request
	if err := jsonv2.Unmarshal(frame, &request); err != nil || request.Version != protocolVersion || request.Input == nil {
		return response{Version: protocolVersion, Error: "invalid worker request"}
	}
	invocation := workertelemetry.Start(request.Telemetry)
	if input := request.Input.CheckOKF; input != nil {
		return response{Version: protocolVersion, Output: okf.Validate(input.Rows), Telemetry: invocation.Finish(true)}
	}
	if input := request.Input.Switcher; input != nil {
		if input.Snapshot == 0 {
			return response{Version: protocolVersion, Error: "invalid switcher snapshot", Telemetry: invocation.Finish(false)}
		}
		if input.Candidates != nil {
			if !switcher.FitsSnapshot(*input.Candidates) {
				return response{Version: protocolVersion, Error: "switcher snapshot exceeds worker bounds", Telemetry: invocation.Finish(false)}
			}
			w.ranker = nil
			w.ranker = switcher.Prepare(*input.Candidates)
			w.snapshot = input.Snapshot
		}
		output := switcherOutput{Found: input.Snapshot == w.snapshot}
		if output.Found {
			output.Hits = w.ranker.Rank(input.Query)
		}
		return response{Version: protocolVersion, Output: output, Telemetry: invocation.Finish(true)}
	}
	var output graph.Payload
	var err error
	if columns := request.Input.Columns; columns != nil {
		output, err = columns.Project(request.Input.Options)
	} else {
		output, err = graph.Project(request.Input.Input)
	}
	if err != nil {
		return response{Version: protocolVersion, Error: err.Error(), Telemetry: invocation.Finish(false)}
	}
	return response{Version: protocolVersion, Output: &output, Telemetry: invocation.Finish(true)}
}

func serve(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	var w worker
	for scanner.Scan() {
		reply, err := jsonv2.Marshal(w.process(scanner.Bytes()))
		if err != nil || len(reply)+1 >= maxFrame {
			reply = []byte(`{"version":1,"error":"invalid or oversized worker response"}`)
		}
		if _, err := output.Write(append(reply, '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--note-body-fd" {
		if err := noteBodyFile(os.Stdin, os.Args[2], os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--note-body-mapped" {
		if err := runMappedMode(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	if err := serve(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}
