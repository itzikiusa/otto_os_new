package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/itzikiusa/otto-plugin-skills-lab/internal/workertelemetry"
)

type driverRequest struct {
	Version int    `json:"version"`
	ID      uint64 `json:"id"`
	operationInput
	Telemetry json.RawMessage `json:"telemetry,omitempty"`
}

type driverReply struct {
	Version   int                          `json:"version"`
	ID        uint64                       `json:"id"`
	Output    any                          `json:"output,omitempty"`
	Error     *driverError                 `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

type driverError struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

type runningRequest struct {
	operation string
	cancel    context.CancelFunc
}

// A driver permits one review and one inventory to overlap. Duplicate work
// returns immediately, leaving Otto free to use its native implementation.
func serveDriver(input io.ReadCloser, output io.Writer, run func(context.Context, operationInput, json.RawMessage) response) error {
	var activeMu sync.Mutex
	active := make(map[uint64]runningRequest, 2)
	var tasks sync.WaitGroup
	var writeMu sync.Mutex
	var writeError error
	write := func(reply driverReply, release func() bool) {
		writeMu.Lock()
		defer writeMu.Unlock()
		if release != nil && !release() {
			return
		}
		if writeError != nil {
			return
		}
		if writeError = writeDriverReply(output, reply); writeError != nil {
			_ = input.Close()
		}
	}

	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	var protocolError error
	for scanner.Scan() {
		var req driverRequest
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.Version != protocolVersion || req.ID == 0 {
			protocolError = errors.New("invalid Skills Lab driver request")
			break
		}
		activeMu.Lock()
		if req.Operation == "cancel" {
			if job, ok := active[req.ID]; ok {
				job.cancel()
			}
			activeMu.Unlock()
			continue
		}
		if _, running := active[req.ID]; running {
			activeMu.Unlock()
			protocolError = errors.New("reused Skills Lab request ID")
			break
		}
		if req.Operation != "static_review" && req.Operation != "file_inventory" {
			activeMu.Unlock()
			write(driverReply{Version: protocolVersion, ID: req.ID, Error: &driverError{"invalid", "unknown Skills Lab operation"}}, nil)
			continue
		}
		busy := false
		for _, job := range active {
			if job.operation == req.Operation {
				busy = true
				break
			}
		}
		if busy {
			activeMu.Unlock()
			write(driverReply{Version: protocolVersion, ID: req.ID, Error: &driverError{"conflict", "Skills Lab operation is busy"}}, nil)
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		active[req.ID] = runningRequest{req.Operation, cancel}
		activeMu.Unlock()
		tasks.Go(func() {
			result := run(ctx, req.operationInput, req.Telemetry)
			reply := driverReply{Version: protocolVersion, ID: req.ID, Output: result.Output, Telemetry: result.Telemetry}
			if result.Error != "" {
				reply.Error = &driverError{"internal", result.Error}
			}
			write(reply, func() bool {
				// Keep completed jobs bounded while waiting to publish. Release
				// the operation before the receiver can submit its next request.
				activeMu.Lock()
				alive := ctx.Err() == nil
				delete(active, req.ID)
				activeMu.Unlock()
				cancel()
				return alive
			})
		})
	}
	if protocolError != nil || scanner.Err() != nil {
		activeMu.Lock()
		for _, job := range active {
			job.cancel()
		}
		activeMu.Unlock()
	}
	tasks.Wait()
	if writeError != nil {
		return writeError
	}
	if protocolError != nil {
		return protocolError
	}
	return scanner.Err()
}

func writeDriverReply(output io.Writer, reply driverReply) error {
	frame, err := json.Marshal(reply)
	if err != nil || len(frame) >= maxFrame {
		frame, err = json.Marshal(driverReply{Version: protocolVersion, ID: reply.ID,
			Error: &driverError{"payload_too_large", "invalid or oversized Skills Lab reply"}})
	}
	if err != nil {
		return err
	}
	line := append(frame, '\n')
	n, err := output.Write(line)
	if err == nil && n != len(line) {
		return io.ErrShortWrite
	}
	return err
}
