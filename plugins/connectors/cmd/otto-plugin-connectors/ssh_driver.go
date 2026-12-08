package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sshdriver"
	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
)

const sshConcurrency = 16

type sshRequest struct {
	Version   int               `json:"version"`
	ID        uint64            `json:"id"`
	Operation string            `json:"operation"`
	Profile   sshdriver.Profile `json:"profile"`
	Telemetry json.RawMessage   `json:"telemetry"`
}

func runSSHRequest(ctx context.Context, req sshRequest) (any, error) {
	switch req.Operation {
	case "plan":
		return sshdriver.Plan(req.Profile)
	case "probe":
		return sshdriver.Probe(ctx, req.Profile)
	default:
		return nil, core.Error{Kind: core.Invalid, Detail: "unsupported SSH worker operation"}
	}
}

func serveSSHDriver(input io.Reader, output io.Writer) error {
	pending := make(map[uint64]context.CancelFunc)
	var requests, writer sync.Mutex
	var group sync.WaitGroup
	var writeErr error
	send := func(reply redisResponse) {
		frame, err := json.Marshal(reply)
		if err != nil || len(frame) >= maxFrame {
			problem := redisError{Code: "payload_too_large", Detail: "SSH worker response exceeds transport limit"}
			frame, _ = json.Marshal(redisResponse{Version: protocolVersion, ID: reply.ID, Error: &problem})
		}
		writer.Lock()
		defer writer.Unlock()
		if writeErr == nil {
			_, writeErr = output.Write(append(frame, '\n'))
		}
	}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	var protocolErr error
	for scanner.Scan() {
		var req sshRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil || req.Version != protocolVersion || req.ID == 0 {
			protocolErr = errors.New("invalid SSH worker frame")
			break
		}
		requests.Lock()
		if req.Operation == "cancel" {
			if cancel := pending[req.ID]; cancel != nil {
				cancel()
			}
			requests.Unlock()
			continue
		}
		if _, duplicate := pending[req.ID]; duplicate {
			requests.Unlock()
			protocolErr = errors.New("duplicate SSH worker request")
			break
		}
		if len(pending) >= sshConcurrency {
			requests.Unlock()
			problem := redisError{Code: "upstream", Detail: "SSH worker is busy"}
			send(redisResponse{Version: protocolVersion, ID: req.ID, Error: &problem})
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		pending[req.ID] = cancel
		requests.Unlock()

		group.Go(func() {
			observation := workertelemetry.Start(req.Telemetry)
			result, err := runSSHRequest(ctx, req)
			reply := redisResponse{
				Version: protocolVersion, ID: req.ID, Output: result,
				Telemetry: observation.Finish(err == nil),
			}
			if err != nil {
				problem := redisProblem(err)
				reply.Output, reply.Error = nil, &problem
			}
			requests.Lock()
			delete(pending, req.ID)
			requests.Unlock()
			cancel()
			send(reply)
		})
	}
	requests.Lock()
	for _, cancel := range pending {
		cancel()
	}
	requests.Unlock()
	group.Wait()
	return errors.Join(protocolErr, scanner.Err(), writeErr)
}
