// Command otto-plugin-api serves Otto's private worker protocol on stdin/stdout.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-api/internal/automation"
	"github.com/itzikiusa/otto-plugin-api/internal/curlparse"
	"github.com/itzikiusa/otto-plugin-api/internal/httphead"
	"github.com/itzikiusa/otto-plugin-api/internal/openapi"
	"github.com/itzikiusa/otto-plugin-api/internal/workertelemetry"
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

type curlResult struct {
	Parsed *curlparse.ParsedCurl `json:"parsed"`
}

var errInvalidInput = errors.New("invalid worker input")

func handle(input json.RawMessage) (any, error) {
	var operation struct {
		openapi.Input
		Op   string  `json:"op"`
		Curl *string `json:"curl"`
	}
	if err := json.Unmarshal(input, &operation); err != nil {
		return nil, errInvalidInput
	}
	switch operation.Op {
	case "":
		return operation.Input.Export()
	case "automation-step":
		return automation.Evaluate(input)
	case "curl-import":
		if operation.Curl != nil {
			parsed, err := curlparse.ParseCurl(*operation.Curl)
			if err != nil {
				return nil, err
			}
			return curlResult{Parsed: &parsed}, nil
		}
	}
	return nil, errInvalidInput
}

func process(frame []byte) response {
	var request request
	if err := json.Unmarshal(frame, &request); err != nil || request.Version != protocolVersion {
		return response{Version: protocolVersion, Error: "invalid worker request"}
	}
	invocation := workertelemetry.Start(request.Telemetry)
	output, err := handle(request.Input)
	if errors.Is(err, curlparse.ErrNativeParser) || errors.Is(err, curlparse.ErrMissingURL) {
		// The host produces the original result or error. A valid empty result
		// leaves the shared API worker healthy for the next request.
		return response{Version: protocolVersion, Output: curlResult{}}
	}
	measurement := invocation.Finish(err == nil)
	if err != nil {
		return response{Version: protocolVersion, Error: err.Error(), Telemetry: measurement}
	}
	return response{Version: protocolVersion, Output: output, Telemetry: measurement}
}

func serve(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		result := process(scanner.Bytes())
		reply, err := json.Marshal(result)
		if err != nil || len(reply) >= maxFrame {
			result.Output = nil
			result.Error = "invalid or oversized worker response"
			if result.Telemetry != nil {
				result.Telemetry.Outcome = workertelemetry.OutcomeError
			}
			reply, err = json.Marshal(result)
			if err != nil {
				return err
			}
		}
		if _, err := output.Write(append(reply, '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--api-head" {
		if err := httphead.Serve(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	if err := serve(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}
