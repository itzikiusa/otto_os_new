package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/redis"
	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
)

const redisConcurrency = 16

// redisConfig carries already resolved credentials on the private stdin pipe.
// It is never logged, persisted, or accepted over the plan worker protocol.
type redisConfig struct {
	Host     string                     `json:"host"`
	Port     uint16                     `json:"port"`
	User     *string                    `json:"user"`
	Password *string                    `json:"password"`
	Database *string                    `json:"database"`
	TLS      dbconfig.TLSConfig         `json:"tls"`
	Params   map[string]json.RawMessage `json:"params"`
}

func (c redisConfig) resolved() model.Config {
	return model.FromConfig(dbconfig.ResolvedConfig{
		Engine: dbconfig.Redis, Host: c.Host, Port: c.Port, User: c.User,
		Password: c.Password, Database: c.Database, TLS: c.TLS, Params: c.Params,
	})
}

type redisRequest struct {
	Version    int                      `json:"version"`
	ID         uint64                   `json:"id"`
	Operation  string                   `json:"operation"`
	Config     *redisConfig             `json:"config"`
	Path       string                   `json:"path"`
	Filter     *string                  `json:"filter"`
	Object     string                   `json:"object"`
	Limit      int                      `json:"limit"`
	Query      *model.QueryRequest      `json:"query"`
	Completion *model.CompletionContext `json:"completion"`
	IdleMillis *uint64                  `json:"idle_millis"`
	Telemetry  json.RawMessage          `json:"telemetry"`
}

type redisResponse struct {
	Version   int                          `json:"version"`
	ID        uint64                       `json:"id"`
	Output    any                          `json:"output,omitempty"`
	Error     *redisError                  `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

type redisError struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

func redisProblem(err error) redisError {
	_, problem := core.AsProblem(err)
	prefix := strings.ReplaceAll(problem.Code, "_", " ") + ": "
	return redisError{Code: problem.Code, Detail: strings.TrimPrefix(problem.Message, prefix)}
}

func redisInvalid(message string) error {
	return core.Error{Kind: core.Invalid, Detail: message}
}

func runRedisRequest(ctx context.Context, driver *redis.Driver, req redisRequest) (any, error) {
	if req.Operation == "evict_idle" {
		if req.IdleMillis == nil || *req.IdleMillis > uint64((1<<63-1)/time.Millisecond) {
			return nil, redisInvalid("invalid Redis worker idle duration")
		}
		return driver.EvictIdle(ctx, time.Duration(*req.IdleMillis)*time.Millisecond), nil
	}
	if req.Config == nil || req.Config.Host == "" || req.Config.Port == 0 {
		return nil, redisInvalid("missing resolved Redis connection")
	}
	cfg := req.Config.resolved()
	switch req.Operation {
	case "test":
		return driver.Test(ctx, cfg)
	case "schema_root":
		nodes, err := driver.SchemaRoot(ctx, cfg)
		version := driver.CachedServerVersion(cfg)
		return struct {
			Nodes         []model.SchemaNode `json:"nodes"`
			ServerVersion *string            `json:"server_version"`
		}{nodes, version}, err
	case "schema_children":
		return driver.SchemaChildren(ctx, cfg, model.ParseNodePath(req.Path), req.Filter)
	case "object_detail":
		return driver.ObjectDetail(ctx, cfg, model.ParseNodePath(req.Path))
	case "watch_keys":
		return driver.WatchKeys(ctx, cfg, model.ParseNodePath(req.Path), req.Object, req.Limit)
	case "run":
		if req.Query != nil {
			return driver.Run(ctx, cfg, *req.Query)
		}
	case "completion":
		if req.Completion != nil {
			return driver.Completion(ctx, cfg, *req.Completion)
		}
	}
	return nil, redisInvalid("invalid Redis worker operation or missing operation input")
}

func serveRedisDriver(input io.Reader, output io.Writer) error {
	driver, err := redis.New()
	if err != nil {
		return err
	}
	pending := make(map[uint64]context.CancelFunc)
	var requests, writer sync.Mutex
	var group sync.WaitGroup
	var writeErr error
	send := func(reply redisResponse) {
		frame, err := json.Marshal(reply)
		if err != nil || len(frame) >= maxFrame {
			problem := redisError{Code: "payload_too_large", Detail: "Redis worker response exceeds transport limit"}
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
	for scanner.Scan() {
		var req redisRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil || req.Version != protocolVersion || req.ID == 0 {
			return errors.New("invalid Redis worker frame")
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
			return errors.New("duplicate Redis worker request")
		}
		if len(pending) >= redisConcurrency {
			requests.Unlock()
			problem := redisError{Code: "upstream", Detail: "Redis worker is busy"}
			send(redisResponse{Version: protocolVersion, ID: req.ID, Error: &problem})
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		pending[req.ID] = cancel
		requests.Unlock()

		group.Go(func() {
			invocation := workertelemetry.Start(req.Telemetry)
			result, err := runRedisRequest(ctx, driver, req)
			reply := redisResponse{
				Version: protocolVersion, ID: req.ID, Output: result,
				Telemetry: invocation.Finish(err == nil),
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
	// EOF means the owning daemon closed or exited. A blocked database
	// request must release its socket even if the process was not signalled.
	requests.Lock()
	for _, cancel := range pending {
		cancel()
	}
	requests.Unlock()
	group.Wait()
	return errors.Join(scanner.Err(), writeErr)
}
