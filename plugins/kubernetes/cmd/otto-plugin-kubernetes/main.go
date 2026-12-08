// Command otto-plugin-kubernetes serves Kubernetes row projections over stdin and stdout.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-kubernetes/internal/resources"
	"github.com/itzikiusa/otto-plugin-kubernetes/internal/workertelemetry"
)

const protocolVersion = 1
const maxFrame = 16 * 1024 * 1024

type projection struct {
	Operation  string                     `json:"operation"`
	Nodes      []resources.NodeInput      `json:"nodes"`
	Metrics    []resources.Metric         `json:"metrics"`
	Namespaces []resources.NamespaceInput `json:"namespaces"`
	Rollouts   []resources.RolloutInput   `json:"rollouts"`
}

type request struct {
	Version   int             `json:"version"`
	Input     projection      `json:"input"`
	Telemetry json.RawMessage `json:"telemetry"`
}

type response struct {
	Version   int                          `json:"version"`
	Output    any                          `json:"output,omitempty"`
	Error     string                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

func project(frame []byte) response {
	var req request
	if err := json.Unmarshal(frame, &req); err != nil || req.Version != protocolVersion {
		return response{Version: protocolVersion, Error: "invalid Kubernetes worker request"}
	}
	timing := workertelemetry.Start(req.Telemetry)
	reply := response{Version: protocolVersion}
	switch projection := req.Input; {
	case projection.Operation == "nodes" && projection.Nodes != nil:
		reply.Output = resources.Nodes(projection.Nodes, projection.Metrics)
	case projection.Operation == "namespaces" && projection.Namespaces != nil:
		reply.Output = resources.Namespaces(projection.Namespaces)
	case projection.Operation == "rollouts" && projection.Rollouts != nil:
		reply.Output = resources.Rollouts(projection.Rollouts)
	default:
		reply.Error = "invalid Kubernetes projection"
	}
	reply.Telemetry = timing.Finish(reply.Error == "")
	return reply
}

func serve(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		reply, err := json.Marshal(project(scanner.Bytes()))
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
