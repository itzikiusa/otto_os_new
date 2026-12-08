// Command otto-plugin-connectors serves Otto's private worker protocol on stdin/stdout.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-connectors/internal/plan"
	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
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
	output, err := plan.Handle(request.Input)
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
	server := serve
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--redis-driver":
			if len(os.Args) != 2 {
				os.Exit(2)
			}
			server = serveRedisDriver
		case "--postgres-driver":
			switch len(os.Args) {
			case 2:
				server = servePostgresDriver
			case 3:
				server = func(in io.Reader, out io.Writer) error {
					return servePostgresDriverWithParser(os.Args[2], in, out)
				}
			default:
				os.Exit(2)
			}
		case "--mysql-driver":
			server = serveMySQLDriver
		case "--mongo-driver":
			if len(os.Args) != 2 {
				os.Exit(2)
			}
			server = serveMongoDriver
		case "--clickhouse-driver":
			if len(os.Args) != 3 {
				os.Exit(2)
			}
			server = func(in io.Reader, out io.Writer) error {
				return serveClickHouseDriver(os.Args[2], in, out)
			}
		case "--sftp-driver":
			if len(os.Args) != 2 {
				os.Exit(2)
			}
			server = serveSFTPDriver
		case "--ssh-driver":
			if len(os.Args) != 2 {
				os.Exit(2)
			}
			server = serveSSHDriver
		case "--ssh-forward-driver":
			if len(os.Args) != 2 {
				os.Exit(2)
			}
			server = serveSSHForwardDriver
		case "--kafka-driver":
			if len(os.Args) != 2 {
				os.Exit(2)
			}
			server = serveKafkaDriver
		case "--kafka-schema-registry":
			if len(os.Args) != 2 {
				os.Exit(2)
			}
			server = serveKafkaSchemaRegistry
		default:
			os.Exit(2)
		}
	}
	if err := server(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}
