// Command otto-plugin-insights reads the daemon's authorized report archive.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-insights/internal/reportarchive"
	"github.com/itzikiusa/otto-plugin-insights/internal/workertelemetry"
)

const (
	protocolVersion = 1
	maxFrame        = 16 * 1024 * 1024
)

type request struct {
	Version   int             `json:"version"`
	Input     input           `json:"input"`
	Telemetry json.RawMessage `json:"telemetry,omitempty"`
}

type input struct {
	Operation string   `json:"operation"`
	Dir       string   `json:"dir"`
	Key       string   `json:"key"`
	Summary   bool     `json:"summary"`
	Keys      []string `json:"keys,omitempty"`
	reportarchive.ReportsQuery
}

type response struct {
	Version   int                          `json:"version"`
	Output    any                          `json:"output,omitempty"`
	Error     string                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

func process(archive *reportarchive.Archive, frame []byte) response {
	var req request
	if json.Unmarshal(frame, &req) != nil || req.Version != protocolVersion {
		return response{Version: protocolVersion, Error: "invalid worker request"}
	}
	observation := workertelemetry.Start(req.Telemetry)
	var output any
	var err error
	switch req.Input.Operation {
	case "reports":
		output, err = archive.Reports(req.Input.Dir, req.Input.ReportsQuery)
	case "report_status":
		output, err = archive.Status(req.Input.Dir, req.Input.Key, req.Input.Summary)
	case "schedule_admission":
		output, err = archive.ScheduleAdmission(req.Input.Dir, req.Input.Keys)
	default:
		err = errors.New("unsupported Insights report operation")
	}
	reply := response{Version: protocolVersion, Telemetry: observation.Finish(err == nil)}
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
	var archive reportarchive.Archive
	for scanner.Scan() {
		reply, err := json.Marshal(process(&archive, scanner.Bytes()))
		if err != nil || len(reply) >= maxFrame {
			reply = []byte(`{"version":1,"error":"invalid or oversized worker response"}`)
		}
		line := append(reply, '\n')
		written, err := output.Write(line)
		if err != nil {
			return err
		}
		if written != len(line) {
			return io.ErrShortWrite
		}
	}
	return scanner.Err()
}

func main() {
	if err := serve(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}
