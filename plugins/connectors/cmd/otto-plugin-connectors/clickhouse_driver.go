package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/clickhouse"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
)

const (
	clickHouseConcurrency   = 16
	clickHouseResponseLimit = 64 * 1024 * 1024
)

type clickHouseConfig redisConfig

func (c clickHouseConfig) resolved() model.Config {
	return model.FromConfig(dbconfig.ResolvedConfig{
		Engine: dbconfig.Clickhouse, Host: c.Host, Port: c.Port, User: c.User,
		Password: c.Password, Database: c.Database, TLS: c.TLS, Params: c.Params,
	})
}

type clickHouseRequest struct {
	Version   int                    `json:"version"`
	ID        uint64                 `json:"id"`
	Operation string                 `json:"operation"`
	QueryKey  uint64                 `json:"query_key"`
	Config    *clickHouseConfig      `json:"config"`
	Query     *model.QueryRequest    `json:"query"`
	Path      string                 `json:"path"`
	Filter    *string                `json:"filter"`
	Search    *model.ObjectSearchReq `json:"search"`
	Schema    *string                `json:"schema"`
	Export    *clickHouseExport      `json:"export"`
	MaxTables *int                   `json:"max_tables"`
	Telemetry json.RawMessage        `json:"telemetry"`
}

type clickHouseQuery struct {
	key            uint64
	cancel         context.CancelFunc
	config         model.Config
	token          model.CancelToken
	backgroundStop sync.Once
	stopOnce       sync.Once
	stopErr        error
}

func (query *clickHouseQuery) stop(driver *clickhouse.Driver) error {
	query.stopOnce.Do(func() {
		query.cancel()
		if handle := query.token.Handle(); handle != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			query.stopErr = driver.Cancel(ctx, query.config, *handle)
		}
	})
	return query.stopErr
}

// The host authenticates both executable files before starting this worker.
func serveClickHouseDriver(parserPath string, input io.Reader, output io.Writer) error {
	parser, err := sqlast.NewClient(sqlast.ClientOptions{
		Executable: parserPath, RequestTimeout: 20 * time.Second,
		IdleTimeout: time.Minute, QueueCapacity: clickHouseConcurrency,
	})
	if err != nil {
		return err
	}
	defer parser.Close()
	driver, err := clickhouse.New(parser)
	if err != nil {
		return err
	}
	defer driver.EvictIdle(context.Background(), 0)

	pending := make(map[uint64]*clickHouseQuery)
	controls := make(chan struct{}, 4)
	var requests, writer sync.Mutex
	var jobs sync.WaitGroup
	var writeErr error

	send := func(reply redisResponse) {
		frame, err := json.Marshal(reply)
		if err != nil || len(frame) >= clickHouseResponseLimit {
			problem := redisError{Code: "payload_too_large", Detail: "ClickHouse worker response exceeds transport limit"}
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
		var req clickHouseRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil || req.Version != protocolVersion || req.ID == 0 {
			protocolErr = errors.New("invalid ClickHouse worker frame")
			break
		}
		if req.Operation == "batch_supported" || req.Operation == "export_supported" {
			send(redisResponse{Version: protocolVersion, ID: req.ID, Output: true})
			continue
		}
		requests.Lock()
		active := pending[req.ID]
		if req.Operation == "cancel" {
			requests.Unlock()
			if active != nil {
				active.cancel()
				active.backgroundStop.Do(func() { jobs.Go(func() { _ = active.stop(driver) }) })
			}
			continue
		}
		if req.Operation == "cancel_query" {
			var query *clickHouseQuery
			for _, candidate := range pending {
				if candidate.key != 0 && candidate.key == req.QueryKey {
					query = candidate
					break
				}
			}
			requests.Unlock()
			if query == nil {
				send(redisResponse{Version: protocolVersion, ID: req.ID, Output: false})
				continue
			}
			select {
			case controls <- struct{}{}:
			default:
				problem := redisError{Code: "upstream", Detail: "ClickHouse cancellation is busy"}
				send(redisResponse{Version: protocolVersion, ID: req.ID, Error: &problem})
				continue
			}
			jobs.Go(func() {
				defer func() { <-controls }()
				invocation := workertelemetry.Start(req.Telemetry)
				err := query.stop(driver)
				reply := redisResponse{Version: protocolVersion, ID: req.ID, Output: true, Telemetry: invocation.Finish(err == nil)}
				if err != nil {
					problem := redisProblem(err)
					reply.Output, reply.Error = nil, &problem
				}
				send(reply)
			})
			continue
		}
		if active != nil {
			requests.Unlock()
			protocolErr = errors.New("duplicate ClickHouse worker request")
			break
		}
		if len(pending) >= clickHouseConcurrency {
			requests.Unlock()
			problem := redisError{Code: "upstream", Detail: "ClickHouse worker is busy"}
			send(redisResponse{Version: protocolVersion, ID: req.ID, Error: &problem})
			continue
		}
		if req.Config == nil || req.Config.Host == "" || req.Config.Port == 0 {
			requests.Unlock()
			problem := redisError{Code: "invalid", Detail: "missing resolved ClickHouse connection"}
			send(redisResponse{Version: protocolVersion, ID: req.ID, Error: &problem})
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		job := &clickHouseQuery{cancel: cancel, config: req.Config.resolved()}
		if req.Operation == "run" {
			job.key = req.QueryKey
		}
		pending[req.ID] = job
		requests.Unlock()

		jobs.Go(func() {
			defer cancel()
			invocation := workertelemetry.Start(req.Telemetry)
			result, err := runClickHouseRequest(ctx, driver, job, req)
			reply := redisResponse{Version: protocolVersion, ID: req.ID, Output: result, Telemetry: invocation.Finish(err == nil)}
			if err != nil {
				problem := redisProblem(err)
				reply.Output, reply.Error = nil, &problem
			}
			requests.Lock()
			delete(pending, req.ID)
			requests.Unlock()
			send(reply)
		})
	}
	requests.Lock()
	for _, query := range pending {
		query.cancel()
	}
	requests.Unlock()
	jobs.Wait()
	return errors.Join(protocolErr, scanner.Err(), writeErr)
}
