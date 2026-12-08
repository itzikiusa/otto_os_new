// Command otto-plugin-skills-lab serves static reviews, library reads and
// evaluator matrix views on Otto's private stdin/stdout transport.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/itzikiusa/otto-plugin-skills-lab/internal/matrixproject"
	"github.com/itzikiusa/otto-plugin-skills-lab/internal/skillfiles"
	"github.com/itzikiusa/otto-plugin-skills-lab/internal/skillstatic"
	"github.com/itzikiusa/otto-plugin-skills-lab/internal/skillzip"
	"github.com/itzikiusa/otto-plugin-skills-lab/internal/workertelemetry"
)

const (
	protocolVersion = 1
	maxFrame        = 16 * 1024 * 1024
)

type operationInput struct {
	Path          string               `json:"path"`
	Operation     string               `json:"operation"`
	RelativePath  string               `json:"relative_path,omitempty"`
	RequestedPath string               `json:"requested_path,omitempty"`
	Matrix        *matrixproject.Input `json:"matrix,omitempty"`
	ArchiveSHA256 string               `json:"archive_sha256,omitempty"`
	NameOverride  string               `json:"name_override,omitempty"`
}

type request struct {
	Version   int             `json:"version"`
	Input     operationInput  `json:"input"`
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
	return runRequest(context.Background(), req.Input, req.Telemetry)
}

func runRequest(ctx context.Context, input operationInput, telemetry json.RawMessage) response {
	invocation := workertelemetry.Start(telemetry)
	var reply response
	switch input.Operation {
	case "", "static_review":
		reply = review(input.Path)
	case "file_inventory":
		files, err := skillfiles.ListContext(ctx, input.Path)
		if err != nil {
			reply = response{Version: protocolVersion, Error: "skill directory is unavailable"}
		} else {
			reply = response{Version: protocolVersion, Output: files}
		}
	case "file_read":
		file, err := skillfiles.ReadPreview(ctx, input.Path, input.RelativePath, input.RequestedPath)
		if err != nil {
			reply = response{Version: protocolVersion, Error: "skill file is unavailable"}
		} else {
			reply = response{Version: protocolVersion, Output: file}
		}
	case "zip_import":
		staged, err := skillzip.Extract(ctx, input.Path, input.ArchiveSHA256, input.NameOverride)
		if err != nil {
			reply = response{Version: protocolVersion, Error: "skill ZIP requires native processing"}
		} else {
			reply = response{Version: protocolVersion, Output: staged}
		}
	case "matrix_project":
		if input.Matrix == nil {
			reply = response{Version: protocolVersion, Error: "matrix snapshot is required"}
			break
		}
		view, err := matrixproject.Project(*input.Matrix)
		if err != nil {
			reply = response{Version: protocolVersion, Error: err.Error()}
		} else {
			reply = response{Version: protocolVersion, Output: view}
		}
	default:
		reply = response{Version: protocolVersion, Error: "unsupported Skills Lab operation"}
	}
	reply.Telemetry = invocation.Finish(reply.Error == "")
	return reply
}

func review(path string) response {
	if !filepath.IsAbs(path) {
		return response{Version: protocolVersion, Error: "an absolute staged skill directory is required"}
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return response{Version: protocolVersion, Error: "staged skill directory is unavailable"}
	}
	report := skillstatic.Review(path)
	return response{Version: protocolVersion, Output: &report}
}

func marshalResponse(reply response) ([]byte, error) {
	if _, filePreview := reply.Output.(skillfiles.Preview); !filePreview {
		return json.Marshal(reply)
	}
	// The daemon serves this JSON as an API response, so HTML escaping only
	// expands Markdown or source text on the private pipe.
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(reply); err != nil {
		return nil, err
	}
	frame := buffer.Bytes()
	return frame[:len(frame)-1], nil
}

func serve(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		reply, err := marshalResponse(process(scanner.Bytes()))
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
	if len(os.Args) == 2 && (os.Args[1] == "--file-inventory-protocol" || os.Args[1] == "--skills-lab-driver-protocol" || os.Args[1] == "--file-read-protocol" || os.Args[1] == "--matrix-protocol" || os.Args[1] == "--zip-import-protocol") {
		if _, err := fmt.Fprintln(os.Stdout, protocolVersion); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--skills-lab-driver" {
		if err := serveDriver(os.Stdin, os.Stdout, runRequest); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 1 {
		os.Exit(1)
	}
	if err := serve(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}
