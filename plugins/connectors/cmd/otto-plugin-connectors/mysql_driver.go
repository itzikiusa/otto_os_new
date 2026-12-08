package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/mysql"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
)

const mysqlDataSlots = 16
const mysqlControlSlots = 2
const mysqlReplyLimit = 64 * 1024 * 1024

type mysqlConfig struct {
	Host     string                     `json:"host"`
	Port     uint16                     `json:"port"`
	User     *string                    `json:"user"`
	Password *string                    `json:"password"`
	Database *string                    `json:"database"`
	TLS      dbconfig.TLSConfig         `json:"tls"`
	Params   map[string]json.RawMessage `json:"params"`
}

func (c mysqlConfig) resolved() model.Config {
	return model.FromConfig(dbconfig.ResolvedConfig{
		Engine: dbconfig.Mysql, Host: c.Host, Port: c.Port, User: c.User,
		Password: c.Password, Database: c.Database, TLS: c.TLS, Params: c.Params,
	})
}

type mysqlRequest struct {
	Version        int                    `json:"version"`
	ID             uint64                 `json:"id"`
	Operation      string                 `json:"operation"`
	TrackID        *uint64                `json:"track_id"`
	Config         *mysqlConfig           `json:"config"`
	Query          *model.QueryRequest    `json:"query"`
	Statement      string                 `json:"statement"`
	Node           *string                `json:"node"`
	Path           [][2]string            `json:"path"`
	Filter         *string                `json:"filter"`
	Counts         bool                   `json:"counts"`
	ApproxRowCount bool                   `json:"approx_row_count"`
	Search         *model.ObjectSearchReq `json:"search"`
	IdleMillis     *uint64                `json:"idle_millis"`
	Telemetry      json.RawMessage        `json:"telemetry"`
}

func (r mysqlRequest) nodePath() model.NodePath {
	path := model.NodePath{Segments: make([]model.Segment, 0, len(r.Path))}
	for _, pair := range r.Path {
		path.Segments = append(path.Segments, model.Segment{Kind: pair[0], Value: pair[1]})
	}
	return path
}

type mysqlSchemaRoot struct {
	Nodes         []model.SchemaNode `json:"nodes"`
	ServerVersion *string            `json:"server_version"`
}

type mysqlPlanReply struct {
	Kind string             `json:"kind"`
	Plan *model.DBQueryPlan `json:"plan,omitempty"`
}

type mysqlCall struct {
	cfg    model.Config
	token  model.CancelToken
	cancel context.CancelFunc
	stop   *mysqlCancellation
}

type mysqlCancellation struct {
	target  *mysqlCall
	handle  *model.QueryHandle
	release func()
}

type mysqlWorker struct {
	driver  *mysql.Driver
	mu      sync.Mutex
	pending map[uint64]*mysqlCall
	active  map[uint64]*mysqlCall
	data    int
	control int
}

// serveMySQLDriver accepts only the host-verified pinned syntax worker in argv.
func serveMySQLDriver(input io.Reader, output io.Writer) error {
	if len(os.Args) != 3 {
		return errors.New("MySQL worker requires the verified SQL parser")
	}
	parser, err := sqlast.NewClient(sqlast.ClientOptions{
		Executable: os.Args[2], RequestTimeout: 10 * time.Second,
		IdleTimeout: time.Minute, QueueCapacity: mysqlDataSlots,
	})
	if err != nil {
		return err
	}
	defer parser.Close()
	return serveMySQLWithParser(input, output, parser)
}

func serveMySQLWithParser(input io.Reader, output io.Writer, parser sqlast.Parser) error {
	driver, err := mysql.New(parser)
	if err != nil {
		return err
	}
	worker := mysqlWorker{
		driver: driver, pending: make(map[uint64]*mysqlCall),
		active: make(map[uint64]*mysqlCall),
	}
	var writer sync.Mutex
	var requests sync.WaitGroup
	var writeErr error
	send := func(reply redisResponse) {
		frame, err := json.Marshal(reply)
		if err != nil || len(frame) >= mysqlReplyLimit {
			problem := redisError{Code: "payload_too_large", Detail: "MySQL worker response exceeds transport limit"}
			frame, _ = json.Marshal(redisResponse{Version: protocolVersion, ID: reply.ID, Error: &problem})
		}
		writer.Lock()
		defer writer.Unlock()
		if writeErr == nil {
			_, writeErr = output.Write(append(frame, '\n'))
		}
	}
	var protocolErr error
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		var req mysqlRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil || req.Version != protocolVersion || req.ID == 0 {
			protocolErr = errors.New("invalid MySQL worker frame")
			break
		}
		if req.Operation == "cancel" {
			worker.mu.Lock()
			if call := worker.pending[req.ID]; call != nil {
				call.cancel()
			}
			worker.mu.Unlock()
			continue
		}

		call, ctx, err := worker.admit(req)
		if err != nil {
			problem := redisProblem(err)
			send(redisResponse{Version: protocolVersion, ID: req.ID, Error: &problem})
			continue
		}
		requests.Go(func() {
			invocation := workertelemetry.Start(req.Telemetry)
			payload, err := worker.execute(ctx, req, call)
			reply := redisResponse{
				Version: protocolVersion, ID: req.ID, Output: payload,
				Telemetry: invocation.Finish(err == nil),
			}
			if err != nil {
				problem := redisProblem(err)
				reply.Output, reply.Error = nil, &problem
			}
			worker.finish(req, call)
			send(reply)
		})
	}
	worker.mu.Lock()
	for _, call := range worker.pending {
		call.cancel()
	}
	worker.mu.Unlock()
	requests.Wait()
	return errors.Join(scanner.Err(), writeErr, protocolErr)
}

func (w *mysqlWorker) admit(req mysqlRequest) (*mysqlCall, context.Context, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.pending[req.ID]; exists {
		return nil, nil, redisInvalid("duplicate MySQL worker request")
	}
	control := req.Operation == "query_cancel"
	tracked := req.Operation == "run" && req.TrackID != nil
	if tracked {
		if req.Config == nil || *req.TrackID == 0 || w.active[*req.TrackID] != nil {
			return nil, nil, redisInvalid("invalid MySQL query tracking id")
		}
	}
	if control {
		if req.TrackID == nil || *req.TrackID == 0 {
			return nil, nil, redisInvalid("missing MySQL query tracking id")
		}
		if w.control >= mysqlControlSlots {
			return nil, nil, redisInvalid("MySQL worker cancellation is busy")
		}
		w.control++
	} else {
		if w.data >= mysqlDataSlots {
			return nil, nil, redisInvalid("MySQL worker is busy")
		}
		w.data++
	}
	ctx, cancel := context.WithCancel(context.Background())
	call := &mysqlCall{cancel: cancel}
	if req.Config != nil {
		call.cfg = req.Config.resolved()
	}
	w.pending[req.ID] = call
	if tracked {
		// Register synchronously before reading a following cancellation frame.
		w.active[*req.TrackID] = call
	}
	if control {
		if target := w.active[*req.TrackID]; target != nil {
			// Stop admitting statements before queuing the independent KILL.
			handle, release := target.token.StopAndPinHandle()
			call.stop = &mysqlCancellation{target: target, handle: handle, release: release}
		}
	}
	return call, ctx, nil
}

func (w *mysqlWorker) finish(req mysqlRequest, call *mysqlCall) {
	call.cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.pending, req.ID)
	if req.Operation == "run" && req.TrackID != nil {
		delete(w.active, *req.TrackID)
	}
	if req.Operation == "query_cancel" {
		w.control--
	} else {
		w.data--
	}
}

func (w *mysqlWorker) execute(ctx context.Context, req mysqlRequest, call *mysqlCall) (any, error) {
	switch req.Operation {
	case "query_cancel":
		stop := call.stop
		if stop == nil {
			return true, nil
		}
		defer stop.release()
		if stop.handle == nil {
			// Cancellation arrived during parsing or connection checkout.
			stop.target.cancel()
			return true, nil
		}
		err := w.driver.Cancel(ctx, stop.target.cfg, *stop.handle)
		stop.target.cancel()
		return true, err
	case "evict_idle":
		if req.IdleMillis == nil || *req.IdleMillis > uint64((1<<63-1)/time.Millisecond) {
			return nil, redisInvalid("invalid MySQL worker idle duration")
		}
		return w.driver.EvictIdle(ctx, time.Duration(*req.IdleMillis)*time.Millisecond), nil
	}
	if req.Config == nil || req.Config.Host == "" || req.Config.Port == 0 {
		return nil, redisInvalid("missing resolved MySQL connection")
	}
	switch req.Operation {
	case "test":
		return w.driver.Test(ctx, call.cfg)
	case "schema_root":
		nodes, version, err := w.driver.SchemaRootWithVersion(ctx, call.cfg)
		return mysqlSchemaRoot{Nodes: nodes, ServerVersion: version}, err
	case "schema_children":
		return w.driver.SchemaChildrenWithCounts(ctx, call.cfg, req.nodePath(), req.Filter, req.Counts)
	case "object_detail":
		return w.driver.ObjectDetailWithOpts(ctx, call.cfg, req.nodePath(), req.ApproxRowCount)
	case "search_objects":
		if req.Search != nil {
			return w.driver.SearchObjects(ctx, call.cfg, *req.Search)
		}
	case "query_plan":
		plan, err := w.driver.InstalledQueryPlan(ctx, call.cfg, req.Statement, req.Node)
		if err != nil {
			return nil, err
		}
		if plan == nil {
			return mysqlPlanReply{Kind: "bundled"}, nil
		}
		return mysqlPlanReply{Kind: "plan", Plan: plan}, nil
	case "run":
		if req.Query != nil {
			return w.driver.RunTracked(ctx, call.cfg, *req.Query, &call.token)
		}
	}
	return nil, redisInvalid("invalid MySQL worker operation or missing operation input")
}
