package dbviewer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/dbdrivers/format"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/sqlaccess"
	"otto/internal/dbdrivers/sqlutil"
)

type executionOutcome struct {
	result model.QueryResult
	err    error
}
type inFlightQuery struct {
	connection, user                       string
	resolved                               *resolved
	token                                  *model.CancelToken
	started                                time.Time
	done                                   chan struct{}
	output                                 chan executionOutcome
	abort                                  context.CancelFunc
	waiting, delivered, completed, aborted bool
	outcome                                executionOutcome
}
type preExecution struct {
	snapshot accessSnapshot
	at       time.Time
}

func cloneRequest(req model.QueryRequest) model.QueryRequest {
	out := req
	out.Node = clonePointer(req.Node)
	out.MaxRows = clonePointer(req.MaxRows)
	out.TimeoutMS = clonePointer(req.TimeoutMS)
	out.QueryID = clonePointer(req.QueryID)
	out.Mask = clonePointer(req.Mask)
	out.Offset = clonePointer(req.Offset)
	out.Params = cloneCell(req.Params)
	out.Cursor = cloneCell(req.Cursor)
	return out
}
func (s *Service) Run(ctx context.Context, connection, user string, req model.QueryRequest) (model.QueryResult, error) {
	owned, release, e := s.AdmitOperation(ctx)
	if e != nil {
		return model.QueryResult{}, e
	}
	defer release()
	ctx = owned
	if req.ReadOnly {
		c, e := s.connections.Get(ctx, connection)
		if e != nil {
			return model.QueryResult{}, e
		}
		engine, ok := engineForKind(c.Kind)
		if !ok {
			return model.QueryResult{}, notQueryable(c.Name, c.Kind.String())
		}
		if e = EnsureReadOnlyRequest(ctx, s.parser, engine, req.Statement); e != nil {
			return model.QueryResult{}, e
		}
	}
	return s.runWith(ctx, connection, user, req, req.ReadOnly, true)
}
func notQueryable(name, kind string) error {
	variant := kind
	if variant != "" {
		variant = strings.ToUpper(variant[:1]) + variant[1:]
	}
	return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("connection '%s' is not a queryable database (kind %s)", name, variant)}
}
func (s *Service) RunReadOnly(ctx context.Context, connection, user string, req model.QueryRequest) (model.QueryResult, error) {
	c, e := s.connections.Get(ctx, connection)
	if e != nil {
		return model.QueryResult{}, e
	}
	engine, ok := engineForKind(c.Kind)
	if !ok {
		return model.QueryResult{}, notQueryable(c.Name, c.Kind.String())
	}
	if e = EnsureReadOnly(ctx, s.parser, engine, req.Statement); e != nil {
		return model.QueryResult{}, e
	}
	rows := MCPMaxRows
	if req.MaxRows != nil {
		rows = min(rows, *req.MaxRows)
	}
	timeout := MCPQueryTimeoutMS(req.TimeoutMS)
	mask := true
	safe := model.QueryRequest{Statement: req.Statement, Node: clonePointer(req.Node), MaxRows: &rows, TimeoutMS: &timeout, Mask: &mask}
	return s.runWith(ctx, connection, user, safe, true, true)
}
func (s *Service) runWith(ctx context.Context, connection, user string, input model.QueryRequest, readOnly, record bool) (model.QueryResult, error) {
	req := cloneRequest(input)
	req.Node = canonicalNode(req.Node)
	snap, e := s.accessSnapshot(ctx, connection)
	if e != nil {
		return model.QueryResult{}, e
	}
	pre := preExecution{snapshot: snap, at: time.Now()}
	if e = s.executionAccessSnapshot(ctx, snap, user, req); e != nil {
		return model.QueryResult{}, e
	}
	if e = guardWrite(ctx, s.parser, snap.connection, req); e != nil {
		return model.QueryResult{}, e
	}
	r, e := s.resolveSnapshot(ctx, snap, user, accessChild(req.Node), "db_query", false)
	if e != nil {
		return model.QueryResult{}, e
	}
	owned := true
	defer func() {
		if owned {
			r.release()
		}
	}()
	if snap.policy.Mode == access.Enforced {
		ops, e := sqlaccess.Operations(ctx, s.parser, r.config.Engine, req.Statement, func(engine model.Engine, statement string) bool {
			return StatementIsWrite(ctx, s.parser, engine, statement)
		})
		if e != nil {
			return model.QueryResult{}, e
		}
		for _, operation := range ops {
			if operation != "db_query" {
				delete(r.config.Params, "__read_only_execution")
				break
			}
		}
	}
	if readOnly {
		r.config.Params["__read_only_execution"] = json.RawMessage(`true`)
	}
	if e = s.access.verifyNative(ctx, snap.connection, snap.policy, user, r.profileID, r.driver, r.config); e != nil {
		return model.QueryResult{}, e
	}
	token := &model.CancelToken{}
	if req.QueryID == nil || *req.QueryID == "" {
		owned = false
		return s.executeRecorded(ctx, r, connection, user, req, token, record, pre)
	}
	governed := r.config.Params["__access_scope"] != nil
	key := *req.QueryID
	if governed {
		key = user + ":" + key
	}
	entry := &inFlightQuery{connection: connection, user: user, resolved: r, token: token, started: time.Now(), done: make(chan struct{}), output: make(chan executionOutcome, 1), waiting: true}
	// Close cannot miss a newly admitted generation between token validation and
	// registration. Lock order matches CloseConnection's admission/query capture.
	s.lifecycles.mu.Lock()
	if e = r.config.Check(); e != nil {
		s.lifecycles.mu.Unlock()
		return model.QueryResult{}, e
	}
	s.queryMu.Lock()
	// A canceled caller cannot publish after a cancellation lookup found no
	// handle. Check under the same lock used by Cancel, before detaching.
	if e = ctx.Err(); e != nil {
		s.queryMu.Unlock()
		s.lifecycles.mu.Unlock()
		return model.QueryResult{}, e
	}
	if _, exists := s.inFlight[key]; exists {
		s.queryMu.Unlock()
		s.lifecycles.mu.Unlock()
		return model.QueryResult{}, core.Error{Kind: core.Conflict, Detail: "query id is already running"}
	}
	entry.resolved = r.clone()
	s.inFlight[key] = entry
	s.queryMu.Unlock()
	s.lifecycles.mu.Unlock()
	owned = false
	if governed {
		defer entry.resolved.release()
		result, e := s.executeRecorded(ctx, r, connection, user, req, token, record, pre)
		s.queryMu.Lock()
		if s.inFlight[key] == entry {
			delete(s.inFlight, key)
		}
		close(entry.done)
		s.queryMu.Unlock()
		return result, e
	}
	detached := auth.CarryRequestCredential(ctx, context.WithoutCancel(ctx))
	detached, abort := context.WithCancel(detached)
	s.queryMu.Lock()
	entry.abort = abort
	s.queryMu.Unlock()
	go func() {
		defer entry.resolved.release()
		defer abort()
		result, e := s.executeRecorded(detached, r, connection, user, req, token, record, pre)
		out := executionOutcome{result: result, err: e}
		s.queryMu.Lock()
		entry.completed = true
		entry.outcome = out
		if entry.aborted {
			close(entry.output)
		} else if entry.waiting {
			entry.output <- out
		} else {
			s.parkOutcome(key, connection, out)
		}
		if s.inFlight[key] == entry {
			delete(s.inFlight, key)
		}
		close(entry.done)
		s.queryMu.Unlock()
	}()
	select {
	case out, ok := <-entry.output:
		if !ok {
			return model.QueryResult{}, queryStopped()
		}
		s.queryMu.Lock()
		entry.delivered = true
		s.queryMu.Unlock()
		return out.result, out.err
	case <-ctx.Done():
		s.queryMu.Lock()
		entry.waiting = false
		if entry.completed && !entry.aborted && !entry.delivered {
			s.parkOutcome(key, connection, entry.outcome)
		}
		s.queryMu.Unlock()
		return model.QueryResult{}, ctx.Err()
	}
}
func queryStopped() error {
	return core.Error{Kind: core.Conflict, Detail: "query was stopped before it returned a result"}
}
func (s *Service) parkOutcome(key, connection string, out executionOutcome) {
	parked := queryOutcome{result: out.result}
	if out.err != nil {
		text := out.err.Error()
		parked.failure = &text
	}
	s.finished.park(key, connection, parked, time.Now())
	s.finished.ensureJanitor()
}
func (s *Service) prepareLocalInfile(ctx context.Context, connection, user, statement string, cfg *model.Config) error {
	delete(cfg.Params, "__mysql_local_infile_authorized")
	if cfg.Engine != model.Mysql || !strings.Contains(strings.ToUpper(statement), "LOCAL") {
		return nil
	}
	current, e := s.access.users.Get(ctx, user)
	if e != nil {
		return e
	}
	if current.IsRoot && !current.Disabled {
		cfg.Params["__mysql_local_infile_authorized"] = json.RawMessage(`true`)
		return nil
	}
	requires, e := sqlutil.MySQLRequiresLocalInfile(ctx, s.parser, statement)
	if e != nil {
		return e
	}
	if requires {
		c, e := s.connections.Get(ctx, connection)
		if e != nil {
			return e
		}
		return s.access.requireLocalPathUser(ctx, c, user)
	}
	return nil
}
func (s *Service) executeRecorded(ctx context.Context, r *resolved, connection, user string, req model.QueryRequest, token *model.CancelToken, record bool, pre preExecution) (model.QueryResult, error) {
	defer r.release()
	started := time.Now()
	var e error
	if time.Since(pre.at) < 50*time.Millisecond {
		e = s.queryEligibleSnapshot(ctx, pre.snapshot, user, req, r)
	} else {
		e = s.queryEligible(ctx, connection, user, req, r)
	}
	if e != nil {
		return model.QueryResult{}, e
	}
	if e = s.prepareLocalInfile(ctx, connection, user, req.Statement, &r.config); e != nil {
		return model.QueryResult{}, e
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	native := make(chan executionOutcome, 1)
	held := r.clone()
	go func() {
		defer held.release()
		result, e := model.RunWithLifecycle(run, held.config, func(work context.Context) (model.QueryResult, error) {
			return held.driver.RunTracked(work, held.config, req, token)
		})
		native <- executionOutcome{result, e}
	}()
	tick := time.NewTicker(s.eligibilityTick)
	defer tick.Stop()
	var out executionOutcome
execution:
	for {
		select {
		case out = <-native:
			break execution
		case <-ctx.Done():
			return model.QueryResult{}, ctx.Err()
		case <-tick.C:
			if e = s.queryEligible(ctx, connection, user, req, r); e != nil {
				if handle := token.Handle(); handle != nil {
					_ = r.driver.Cancel(ctx, r.config, *handle)
				}
				return model.QueryResult{}, e
			}
		}
	}
	if e = s.queryEligible(ctx, connection, user, req, r); e != nil {
		return model.QueryResult{}, e
	}
	if out.err == nil && req.Mask != nil && *req.Mask {
		maskResult(&out.result)
	}
	if out.err != nil {
		out.err = s.withNameSuggestionsFor(connection, user, r, req, out.err)
	}
	if record {
		var detail *string
		count := int64(0)
		if out.err != nil {
			text := out.err.Error()
			detail = &text
		} else {
			count = int64(out.result.Stats.RowCount)
		}
		_ = s.repository.AddHistory(ctx, connection, user, req.Statement, out.err == nil, time.Since(started).Milliseconds(), count, detail)
	}
	return out.result, out.err
}
func (s *Service) withNameSuggestionsFor(connection, user string, r *resolved, req model.QueryRequest, err error) error {
	typed, ok := err.(core.Error)
	if !ok || typed.Kind != core.Upstream {
		return err
	}
	unknown, ok := format.UnknownName(string(r.config.Engine), typed.Detail)
	if !ok {
		return err
	}
	scopes := []string{}
	seen := map[string]bool{}
	for _, value := range []*string{req.Node, r.config.Database, stringPointer("public"), stringPointer("")} {
		if value != nil && !seen[*value] {
			seen[*value] = true
			scopes = append(scopes, *value)
		}
	}
	for _, scope := range scopes {
		snapshot := r.driver.CachedCompletionSnapshot(r.config, scope)
		if snapshot == nil {
			snapshot = s.completions.GetSnapshot(connection, user+"\x00"+scope)
		}
		if snapshot == nil || len(snapshot.Objects) == 0 {
			continue
		}
		names := format.SuggestFromSnapshot(unknown, snapshot, req.Statement)
		if len(names) > 0 {
			return core.Error{Kind: core.Upstream, Detail: format.WithSuggestions(typed.Detail, names)}
		}
		return err
	}
	return err
}
func stringPointer(s string) *string { return &s }
