package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"sync"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/forward"
	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
)

type sshForwardRequest struct {
	Version   int             `json:"version"`
	ID        uint64          `json:"id"`
	Operation string          `json:"operation"`
	Socket    string          `json:"socket"`
	Target    string          `json:"target"`
	Lease     uint64          `json:"lease"`
	Host      string          `json:"host"`
	Port      uint16          `json:"port"`
	Telemetry json.RawMessage `json:"telemetry"`
}

type sshForwardOpened struct {
	Port     uint16 `json:"port"`
	Fallback bool   `json:"fallback"`
}

func serveSSHForwardDriver(in io.Reader, out io.Writer) error {
	var owner *forward.Owner
	// The Rust daemon still owns and reaps this private OpenSSH master. EOF
	// triggers confirmed cancellation or a disconnect the daemon handles by
	// closing the exact master generation.
	masterReaped := make(chan struct{})
	var leases, writer sync.Mutex
	var jobs sync.WaitGroup
	active := make(map[uint64]*forward.Lease)
	var writeErr, protocolErr error
	respond := func(req sshForwardRequest, run func() (any, error)) {
		invocation := workertelemetry.Start(req.Telemetry)
		result, err := run()
		reply := redisResponse{Version: protocolVersion, ID: req.ID, Output: result, Telemetry: invocation.Finish(err == nil)}
		if err != nil {
			reply.Output = nil
			reply.Error = &redisError{Code: "upstream", Detail: err.Error()}
		}
		frame, err := json.Marshal(reply)
		writer.Lock()
		defer writer.Unlock()
		if writeErr == nil {
			if err == nil {
				_, err = out.Write(append(frame, '\n'))
			}
			writeErr = err
		}
	}
	cancel := func(id uint64, lease *forward.Lease) error {
		deadline, end := context.WithTimeout(context.Background(), 11*time.Second)
		defer end()
		if err := lease.Cancel(deadline); err != nil {
			return err
		}
		leases.Lock()
		if active[id] == lease {
			delete(active, id)
		}
		leases.Unlock()
		return nil
	}

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		var req sshForwardRequest
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.Version != protocolVersion || req.ID == 0 {
			protocolErr = errors.New("invalid SSH forward frame")
			break
		}
		switch req.Operation {
		case "cancel":
			// Frame cancellation is followed by the owner's explicit release.
		case "configure":
			respond(req, func() (any, error) {
				if owner != nil || !filepath.IsAbs(req.Socket) || req.Target == "" {
					return nil, errors.New("missing private SSH master")
				}
				var err error
				owner, err = forward.NewOwner(forward.OpenSSHControl{Socket: req.Socket, Target: req.Target}, masterReaped)
				return err == nil, err
			})
		case "open":
			leases.Lock()
			if owner == nil || req.Lease == 0 || active[req.Lease] != nil {
				leases.Unlock()
				protocolErr = errors.New("invalid SSH forward lease")
				break
			}
			lease, err := owner.Begin(context.Background(), req.Host, req.Port)
			if err != nil {
				leases.Unlock()
				respond(req, func() (any, error) { return nil, err })
				continue
			}
			active[req.Lease] = lease
			leases.Unlock()
			jobs.Go(func() {
				respond(req, func() (any, error) {
					port, err := lease.AwaitReady(context.Background())
					if err == nil {
						return sshForwardOpened{Port: port}, nil
					}
					if rollback := cancel(req.Lease, lease); rollback != nil {
						return nil, rollback
					}
					return sshForwardOpened{Fallback: true}, nil
				})
			})
		case "release":
			leases.Lock()
			lease := active[req.Lease]
			leases.Unlock()
			jobs.Go(func() {
				respond(req, func() (any, error) {
					if lease == nil {
						return true, nil
					}
					err := cancel(req.Lease, lease)
					return err == nil, err
				})
			})
		default:
			protocolErr = errors.New("unknown SSH forward operation")
		}
		if protocolErr != nil {
			break
		}
	}
	if owner != nil {
		deadline, end := context.WithTimeout(context.Background(), 11*time.Second)
		protocolErr = errors.Join(protocolErr, owner.Close(deadline))
		end()
	}
	jobs.Wait()
	return errors.Join(protocolErr, scanner.Err(), writeErr)
}
