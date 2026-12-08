package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/postgres"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
)

const (
	postgresConcurrency   = 16
	postgresControlSlots  = 2
	postgresResponseLimit = 64 * 1024 * 1024
)

type postgresConfig redisConfig

func (c postgresConfig) resolved() model.Config {
	return model.FromConfig(dbconfig.ResolvedConfig{
		Engine: dbconfig.Postgres, Host: c.Host, Port: c.Port, User: c.User,
		Password: c.Password, Database: c.Database, TLS: c.TLS, Params: c.Params,
	})
}

func (c *postgresConfig) valid() bool {
	return c != nil && c.Host != "" && c.Port != 0 &&
		c.User != nil && *c.User != "" && c.Database != nil &&
		*c.Database != "" && c.Password != nil
}

type postgresRequest struct {
	Version        int                   `json:"version"`
	ID             uint64                `json:"id"`
	Operation      string                `json:"operation"`
	Config         *postgresConfig       `json:"config"`
	Path           string                `json:"path"`
	Filter         *string               `json:"filter"`
	ApproxRowCount bool                  `json:"approx_row_count"`
	Search         model.ObjectSearchReq `json:"search"`
	Statement      string                `json:"statement"`
	Node           *string               `json:"node"`
	Schema         string                `json:"schema"`
	MaxTables      int                   `json:"max_tables"`
	TrackID        uint64                `json:"track_id"`
	Query          *model.QueryRequest   `json:"query"`
	RowExport      *postgresRowExport    `json:"row_export"`
	IdleMillis     *uint64               `json:"idle_millis"`
	Telemetry      json.RawMessage       `json:"telemetry"`
}

type postgresSchemaReply struct {
	Nodes         []model.SchemaNode `json:"nodes"`
	ServerVersion *string            `json:"server_version"`
}

type postgresTrackedQuery struct {
	config   model.Config
	token    model.CancelToken
	cancel   context.CancelFunc
	stopOnce sync.Once
	stopErr  error
}

func (q *postgresTrackedQuery) stop(ctx context.Context, driver *postgres.Driver) error {
	q.stopOnce.Do(func() {
		handle, unpin := q.token.PinHandle()
		defer unpin()
		if handle == nil {
			// Setup has not acquired a server PID yet, or the run has
			// already retired this checkout. Stop admission in either case.
			q.cancel()
			return
		}
		q.stopErr = driver.Cancel(ctx, q.config, *handle)
	})
	return q.stopErr
}

func postgresInvalid(message string) error {
	return core.Error{Kind: core.Invalid, Detail: message}
}

func runPostgresRequest(ctx context.Context, driver postgres.Metadata, req postgresRequest) (any, error) {
	if req.Operation == "evict_idle" {
		if req.IdleMillis == nil || *req.IdleMillis > uint64((1<<63-1)/time.Millisecond) {
			return nil, postgresInvalid("invalid PostgreSQL worker idle duration")
		}
		return driver.EvictIdle(ctx, time.Duration(*req.IdleMillis)*time.Millisecond), nil
	}
	if !req.Config.valid() {
		return nil, postgresInvalid("PostgreSQL worker requires explicitly resolved credentials")
	}
	cfg := req.Config.resolved()

	switch req.Operation {
	case "test":
		return driver.Test(ctx, cfg)
	case "schema_root":
		nodes, version, err := driver.SchemaRootWithVersion(ctx, cfg)
		return postgresSchemaReply{Nodes: nodes, ServerVersion: version}, err
	case "schema_children":
		return driver.SchemaChildren(ctx, cfg, model.ParseNodePath(req.Path), req.Filter)
	case "search_objects":
		return driver.SearchObjects(ctx, cfg, req.Search)
	case "object_detail":
		return driver.ObjectDetailWithOpts(ctx, cfg, model.ParseNodePath(req.Path), req.ApproxRowCount)
	case "query_plan":
		return driver.QueryPlan(ctx, cfg, req.Statement, req.Node)
	case "schema_graph_bulk":
		if req.MaxTables < 1 || req.MaxTables > 200 {
			return nil, postgresInvalid("invalid PostgreSQL worker graph limit")
		}
		graph, err := driver.SchemaGraphBulk(ctx, cfg, req.Schema, req.MaxTables)
		return struct {
			Graph *model.SchemaGraph `json:"graph"`
		}{Graph: graph}, err
	default:
		return nil, postgresInvalid("unsupported PostgreSQL worker operation")
	}
}

func servePostgresDriver(input io.Reader, output io.Writer) error {
	return servePostgresDriverWithParser("", input, output)
}

// parserPath comes from the host's supplemental executable verification.
func servePostgresDriverWithParser(parserPath string, input io.Reader, output io.Writer) error {
	var executor *postgres.Driver
	driver := postgres.NewMetadata()
	responseLimit := maxFrame
	if parserPath != "" {
		parser, err := sqlast.NewClient(sqlast.ClientOptions{
			Executable: parserPath, RequestTimeout: 20 * time.Second,
			IdleTimeout: time.Minute, QueueCapacity: postgresConcurrency,
		})
		if err != nil {
			return err
		}
		defer parser.Close()
		executor, err = postgres.NewResolvedDriver(parser)
		if err != nil {
			return err
		}
		driver = executor
		responseLimit = postgresResponseLimit
	}
	defer driver.EvictIdle(context.Background(), 0)
	pending := make(map[uint64]context.CancelFunc)
	tracked := make(map[uint64]*postgresTrackedQuery)
	var groups, controls int
	var requests, writer sync.Mutex
	var group sync.WaitGroup
	var writeErr error

	send := func(reply redisResponse) {
		frame, err := json.Marshal(reply)
		if err != nil || len(frame) >= responseLimit {
			problem := redisError{Code: "payload_too_large", Detail: "PostgreSQL worker response exceeds transport limit"}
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
		var req postgresRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil || req.Version != protocolVersion || req.ID == 0 {
			protocolErr = errors.New("invalid PostgreSQL worker frame")
			break
		}
		if req.Operation == "row_export_supported" {
			send(redisResponse{Version: protocolVersion, ID: req.ID, Output: executor != nil})
			continue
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
			protocolErr = errors.New("duplicate PostgreSQL worker request")
			break
		}
		isControl := req.Operation == "query_cancel"
		if (isControl && controls >= postgresControlSlots) || (!isControl && groups >= postgresConcurrency) {
			requests.Unlock()
			problem := redisError{Code: "upstream", Detail: "PostgreSQL worker is busy"}
			send(redisResponse{Version: protocolVersion, ID: req.ID, Error: &problem})
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		var query *postgresTrackedQuery
		var target *postgresTrackedQuery
		if isControl {
			controls++
			target = tracked[req.TrackID]
		} else {
			if req.Operation == "run" && executor != nil && req.TrackID != 0 &&
				req.Query != nil && req.Config.valid() {
				if tracked[req.TrackID] != nil {
					requests.Unlock()
					cancel()
					protocolErr = errors.New("duplicate PostgreSQL tracked operation")
					break
				}
				query = &postgresTrackedQuery{config: req.Config.resolved(), cancel: cancel}
				tracked[req.TrackID] = query
			}
			groups++
		}
		pending[req.ID] = cancel
		requests.Unlock()

		group.Go(func() {
			invocation := workertelemetry.Start(req.Telemetry)
			var result any
			var err error
			switch {
			case isControl:
				result = target != nil
				if target != nil {
					err = target.stop(ctx, executor)
				}
			case query != nil:
				result, err = executor.RunTracked(ctx, query.config, *req.Query, &query.token)
			case req.Operation == "row_export":
				if executor == nil || !req.Config.valid() {
					err = postgresInvalid("PostgreSQL row export requires resolved credentials and parser")
				} else {
					result, err = streamPostgresExport(ctx, executor, req.Config.resolved(), req.RowExport)
				}
			default:
				result, err = runPostgresRequest(ctx, driver, req)
			}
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
			if isControl {
				controls--
			} else {
				groups--
				if query != nil {
					delete(tracked, req.TrackID)
				}
			}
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
