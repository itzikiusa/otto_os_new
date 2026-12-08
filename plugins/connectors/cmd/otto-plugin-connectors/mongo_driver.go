package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/mongodb"
	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
)

const (
	mongoRunSlots     = 16
	mongoControlSlots = 2
)

type mongoRequest struct {
	Version       int                 `json:"version"`
	ID            uint64              `json:"id"`
	Operation     string              `json:"operation"`
	QueryID       uint64              `json:"operation_id"`
	Config        *redisConfig        `json:"config"`
	Query         *model.QueryRequest `json:"query"`
	Path          string              `json:"path"`
	ServerVersion *string             `json:"server_version"`
	Ephemeral     bool                `json:"ephemeral"`
	Telemetry     json.RawMessage     `json:"telemetry"`
}

func resolveMongoConfig(input *redisConfig) model.Config {
	cfg := input.resolved()
	cfg.Engine = dbconfig.Mongodb
	return cfg
}

type mongoExecution struct {
	cfg        model.Config
	query      model.QueryRequest
	token      model.CancelToken
	stop       context.CancelFunc
	cleaned    chan struct{}
	cleanupErr error
}

type mongoJob struct {
	stop        context.CancelFunc
	operationID uint64
}

func mongoCanRun(query *model.QueryRequest) bool {
	if query == nil || mongodb.LooksLikeScript(query.Statement) {
		return false
	}
	statements := mongodb.SplitStatements(query.Statement)
	// SQL translation uses the host's private SQL AST implementation. Leave
	// scripts and unsupported shell forms to the host's existing checks.
	return len(statements) == 1 && !mongodb.LooksLikeSQL(statements[0]) &&
		mongodb.StatementIsReadOnly(statements[0])
}

func runMongoQuery(ctx context.Context, driver *mongodb.Driver, execution *mongoExecution) (model.QueryResult, error) {
	if !mongoCanRun(&execution.query) {
		return model.QueryResult{}, redisInvalid("Go MongoDB worker requires a supported native read")
	}
	query := execution.query
	query.ReadOnly = true
	return driver.RunTracked(ctx, execution.cfg, query, &execution.token)
}

func serveMongoDriver(input io.Reader, output io.Writer) (resultErr error) {
	driver := mongodb.New()
	pending := make(map[uint64]mongoJob)
	active := make(map[uint64]*mongoExecution)
	var requests, writer sync.Mutex
	var group sync.WaitGroup
	var writeErr error
	controls := 0
	cancelCapacity := make(chan struct{}, mongoControlSlots)

	send := func(reply redisResponse) {
		frame, err := json.Marshal(reply)
		if err != nil || len(frame)+1 >= maxFrame {
			problem := redisError{Code: "payload_too_large", Detail: "MongoDB worker response exceeds transport limit"}
			frame, _ = json.Marshal(redisResponse{Version: protocolVersion, ID: reply.ID, Error: &problem})
		}
		writer.Lock()
		defer writer.Unlock()
		if writeErr == nil {
			_, writeErr = output.Write(append(frame, '\n'))
		}
	}

	// Called under requests. Both dropping the transport request and an
	// explicit stop converge on one native cleanup. Keep its handle until
	// cleanup finishes, even if the client-side cursor has already returned.
	beginCleanup := func(id uint64, execution *mongoExecution) {
		if execution == nil || execution.cleaned != nil {
			return
		}
		execution.stop()
		execution.cleaned = make(chan struct{})
		group.Go(func() {
			defer func() {
				close(execution.cleaned)
				requests.Lock()
				delete(active, id)
				requests.Unlock()
			}()
			handle := execution.token.Handle()
			if handle == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			select {
			case cancelCapacity <- struct{}{}:
				defer func() { <-cancelCapacity }()
				execution.cleanupErr = driver.Cancel(ctx, execution.cfg, *handle)
			case <-ctx.Done():
				execution.cleanupErr = ctx.Err()
			}
		})
	}

	defer func() {
		// The host may exit while a cursor is blocked on network I/O.
		requests.Lock()
		for _, job := range pending {
			job.stop()
		}
		for id, execution := range active {
			beginCleanup(id, execution)
		}
		requests.Unlock()
		group.Wait()
		driver.EvictIdle(context.Background(), 0)
		resultErr = errors.Join(resultErr, writeErr)
	}()

	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		var req mongoRequest
		frame := scanner.Bytes()
		decoder := json.NewDecoder(bytes.NewReader(frame))
		decoder.UseNumber()
		if !json.Valid(frame) || decoder.Decode(&req) != nil || req.Version != protocolVersion || req.ID == 0 {
			return errors.New("invalid MongoDB worker frame")
		}

		requests.Lock()
		if req.Operation == "cancel" {
			if job, ok := pending[req.ID]; ok {
				job.stop()
				beginCleanup(job.operationID, active[job.operationID])
			}
			requests.Unlock()
			continue
		}
		if _, duplicate := pending[req.ID]; duplicate {
			requests.Unlock()
			return errors.New("duplicate MongoDB worker request")
		}
		control := req.Operation == "query_cancel"
		if (control && controls >= mongoControlSlots) || (!control && len(pending)-controls >= mongoRunSlots) ||
			(req.Operation == "run" && len(active) >= mongoRunSlots) {
			requests.Unlock()
			problem := redisError{Code: "upstream", Detail: "MongoDB worker is busy"}
			send(redisResponse{Version: protocolVersion, ID: req.ID, Error: &problem})
			continue
		}
		if req.Operation == "run" && active[req.QueryID] != nil {
			requests.Unlock()
			return errors.New("duplicate MongoDB worker operation")
		}
		ctx, stop := context.WithCancel(context.Background())
		pending[req.ID] = mongoJob{stop: stop}
		if control {
			controls++
		}
		var execution *mongoExecution
		if req.Operation == "run" && req.Config != nil && req.Query != nil && req.QueryID != 0 {
			execution = &mongoExecution{cfg: resolveMongoConfig(req.Config), query: *req.Query, stop: stop}
			// Publish before launching the goroutine so ordered control frames
			// can stop an operation even before it gets to the network.
			active[req.QueryID] = execution
			pending[req.ID] = mongoJob{stop: stop, operationID: req.QueryID}
		} else if control {
			execution = active[req.QueryID]
			beginCleanup(req.QueryID, execution)
		}
		requests.Unlock()

		group.Go(func() {
			invocation := workertelemetry.Start(req.Telemetry)
			result, err := dispatchMongo(ctx, driver, req, execution)
			reply := redisResponse{Version: protocolVersion, ID: req.ID, Output: result,
				Telemetry: invocation.Finish(err == nil)}
			if err != nil {
				problem := redisProblem(err)
				reply.Output, reply.Error = nil, &problem
			}
			requests.Lock()
			delete(pending, req.ID)
			if control {
				controls--
			}
			if req.Operation == "run" && execution != nil && execution.cleaned == nil {
				delete(active, req.QueryID)
			}
			requests.Unlock()
			stop()
			send(reply)
		})
	}

	return scanner.Err()
}

func dispatchMongo(ctx context.Context, driver *mongodb.Driver, req mongoRequest, execution *mongoExecution) (any, error) {
	switch req.Operation {
	case "supports_test":
		return true, nil
	case "test":
		if req.Config != nil {
			cfg := resolveMongoConfig(req.Config)
			if req.Ephemeral {
				defer driver.Close(ctx, cfg.CacheKey())
			}
			return driver.Probe(ctx, cfg, req.ServerVersion)
		}
	case "schema_root":
		if req.Config != nil {
			return driver.SchemaRoot(ctx, resolveMongoConfig(req.Config))
		}
	case "schema_collections":
		if req.Config != nil {
			path := model.ParseNodePath(req.Path)
			if path.Get("db") != nil && path.Get("coll") == nil {
				return driver.SchemaChildren(ctx, resolveMongoConfig(req.Config), path, nil)
			}
		}
	case "supports":
		return mongoCanRun(req.Query), nil
	case "run":
		if execution != nil {
			return runMongoQuery(ctx, driver, execution)
		}
	case "query_cancel":
		if req.QueryID != 0 {
			if execution != nil {
				select {
				case <-execution.cleaned:
					return true, execution.cleanupErr
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return true, nil
		}
	}
	return nil, redisInvalid("invalid MongoDB worker operation or missing input")
}
