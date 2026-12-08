package dbviewer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/sqlaccess"
	"otto/internal/serdejson"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

type approvedAttempt struct {
	ConnectionID          string
	Node                  *string
	Script, ContentHash   string
	PolicyRevision        int64
	ConnectionFingerprint string
}

func decodeFingerprintParams(raw json.RawMessage) (any, error) {
	if _, e := serdejson.ParseValue(raw); e != nil {
		return nil, e
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	e := decoder.Decode(&value)
	return value, e
}

// The persisted review hash uses serde_json's sorted object keys, JSON numbers,
// and UTF-8 strings; Go's default HTML/line-separator escaping changes that hash.
func appendFingerprintJSON(out *strings.Builder, value any) error {
	stringValue := func(text string) {
		out.WriteByte('"')
		for _, r := range text {
			switch r {
			case '"':
				out.WriteString(`\"`)
			case '\\':
				out.WriteString(`\\`)
			case '\b':
				out.WriteString(`\b`)
			case '\f':
				out.WriteString(`\f`)
			case '\n':
				out.WriteString(`\n`)
			case '\r':
				out.WriteString(`\r`)
			case '\t':
				out.WriteString(`\t`)
			default:
				if r < 0x20 {
					out.WriteString(`\u00`)
					const digits = "0123456789abcdef"
					out.WriteByte(digits[byte(r)>>4])
					out.WriteByte(digits[byte(r)&15])
				} else {
					out.WriteRune(r)
				}
			}
		}
		out.WriteByte('"')
	}
	switch x := value.(type) {
	case nil:
		out.WriteString("null")
	case string:
		stringValue(x)
	case *string:
		if x == nil {
			out.WriteString("null")
		} else {
			stringValue(*x)
		}
	case bool:
		out.WriteString(strconv.FormatBool(x))
	case json.Number:
		number, e := serdejson.NormalizeNumber(string(x))
		if e != nil {
			return e
		}
		out.WriteString(string(number))
	case map[string]any:
		keys := make([]string, 0, len(x))
		for key := range x {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			stringValue(key)
			out.WriteByte(':')
			if e := appendFingerprintJSON(out, x[key]); e != nil {
				return e
			}
		}
		out.WriteByte('}')
	case []any:
		out.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				out.WriteByte(',')
			}
			if e := appendFingerprintJSON(out, item); e != nil {
				return e
			}
		}
		out.WriteByte(']')
	}
	return nil
}
func (s *Service) ChangeTargetFingerprint(ctx context.Context, id, user string, node *string) (string, error) {
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return "", e
	}
	selected, e := s.access.credentialProfileWith(ctx, snap.connection, snap.policy, user, accessChild(node), "change_execute")
	if e != nil {
		return "", e
	}
	profile, e := s.connections.Get(ctx, selected.ID)
	if e != nil {
		return "", e
	}
	var secret *string
	if profile.SecretRef != nil {
		secret, e = s.secrets.get(*profile.SecretRef, false)
		if e != nil {
			return "", e
		}
	}
	logicalParams, e := decodeFingerprintParams(snap.connection.Params)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	profileParams, e := decodeFingerprintParams(profile.Params)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	value := map[string]any{"logical_id": snap.connection.ID, "kind": snap.connection.Kind.String(), "params": logicalParams, "environment": snap.connection.Environment.String(), "read_only": snap.connection.ReadOnly, "credential_id": profile.ID, "credential_params": profileParams, "credential_secret": secret, "node": node}
	var encoded strings.Builder
	if e = appendFingerprintJSON(&encoded, value); e != nil {
		return "", core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	digest := sha256.Sum256([]byte(encoded.String()))
	return hex.EncodeToString(digest[:]), nil
}
func (s *Service) approvedAttempt(ctx context.Context, change, attempt, user string) (approvedAttempt, error) {
	var row approvedAttempt
	e := s.pool.Reader.QueryRowContext(ctx, `SELECT a.connection_id, a.node, a.script, a.content_hash, a.policy_revision, a.connection_fingerprint FROM database_change_attempts a JOIN database_changes c ON c.id=a.change_id WHERE a.id=? AND a.change_id=? AND a.executor_id=? AND a.state='running' AND c.status='running' AND a.content_hash=c.content_hash AND a.script=c.script AND a.executor_id=c.executor_id AND c.approval_hash=c.content_hash AND c.cancellation_requested=0`, attempt, change, user).Scan(&row.ConnectionID, &row.Node, &row.Script, &row.ContentHash, &row.PolicyRevision, &row.ConnectionFingerprint)
	if errors.Is(e, sql.ErrNoRows) {
		return row, core.Error{Kind: core.Forbidden, Detail: "approved change attempt is not claimed by this executor"}
	}
	if e != nil {
		return row, core.Error{Kind: core.Internal, Detail: "load approved change attempt: " + e.Error()}
	}
	if e = s.Authorize(ctx, row.ConnectionID, user, row.Node, "change_execute"); e != nil {
		return row, e
	}
	c, e := s.connections.Get(ctx, row.ConnectionID)
	if e != nil {
		return row, e
	}
	engine, ok := engineForKind(c.Kind)
	if !ok {
		return row, core.Error{Kind: core.Invalid, Detail: "not a database"}
	}
	current, e := s.access.currentUser(ctx, c, user)
	if e != nil {
		return row, e
	}
	operations, e := s.approvedOperations(ctx, engine, row.Script)
	if e != nil {
		return row, e
	}
	for _, op := range operations {
		decision, e := s.access.resources.Evaluate(ctx, current, accessTarget(c.ID, accessChild(row.Node)), op)
		if e != nil {
			return row, e
		}
		if decision.Reason == "explicit_deny" {
			return row, core.Error{Kind: core.Forbidden, Detail: "approved operation is explicitly denied"}
		}
	}
	snap, e := s.accessSnapshot(ctx, row.ConnectionID)
	if e != nil {
		return row, e
	}
	fingerprint, e := s.ChangeTargetFingerprint(ctx, row.ConnectionID, user, row.Node)
	if e != nil {
		return row, e
	}
	if snap.policy.Revision != row.PolicyRevision || fingerprint != row.ConnectionFingerprint {
		return row, core.Error{Kind: core.Conflict, Detail: "change approval is stale: access policy or connection credentials changed"}
	}
	return row, nil
}
func (s *Service) approvedOperations(ctx context.Context, engine model.Engine, script string) ([]string, error) {
	return sqlaccess.Operations(ctx, s.parser, engine, script, func(e model.Engine, statement string) bool { return StatementIsWrite(ctx, s.parser, e, statement) })
}
func (s *Service) PreflightApprovedChange(ctx context.Context, id, user string, node *string, script string) error {
	r, e := s.approvedPreflight(ctx, id, user, node, script)
	if e == nil {
		r.release()
	}
	return e
}
func (s *Service) approvedPreflight(ctx context.Context, id, user string, node *string, script string) (out *resolved, err error) {
	if e := s.Authorize(ctx, id, user, node, "change_execute"); e != nil {
		return nil, e
	}
	c, e := s.connections.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	engine, ok := engineForKind(c.Kind)
	if !ok {
		return nil, core.Error{Kind: core.Invalid, Detail: "not a database"}
	}
	if engine != model.Mysql && engine != model.Postgres {
		return nil, core.Error{Kind: core.Forbidden, Detail: "reviewed execution supports MySQL and PostgreSQL only"}
	}
	if c.ReadOnly {
		return nil, core.Error{Kind: core.Forbidden, Detail: "read-only connection cannot execute database changes"}
	}
	operations, e := s.approvedOperations(ctx, engine, script)
	if e != nil {
		return nil, e
	}
	child := accessChild(node)
	current, e := s.access.currentUser(ctx, c, user)
	if e != nil {
		return nil, e
	}
	for _, op := range operations {
		decision, e := s.access.resources.Evaluate(ctx, current, accessTarget(c.ID, child), op)
		if e != nil {
			return nil, e
		}
		if decision.Reason == "explicit_deny" {
			return nil, core.Error{Kind: core.Forbidden, Detail: "database operation is explicitly denied despite change approval"}
		}
	}
	r, e := s.resolve(ctx, id, user, child, "change_execute", false)
	if e != nil {
		return nil, e
	}
	defer func() {
		if err != nil {
			r.release()
		}
	}()
	if !current.IsRoot {
		if child == nil {
			return nil, core.Error{Kind: core.Forbidden, Detail: "approved execution requires one explicit database target"}
		}
		if current.ID != c.CreatedBy || r.profileID != c.ID {
			grants, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) ([]model.NativeGrant, error) { return r.driver.NativeGrants(run, r.config) })
			if e != nil {
				return nil, e
			}
			for _, grant := range grants {
				allowed := grant.Operation == "db_browse"
				for _, op := range operations {
					allowed = allowed || op == grant.Operation
				}
				if grant.Child != *child || !allowed {
					return nil, nativeScopeError("migration credential exceeds the approved target or operation scope")
				}
			}
		}
	}
	return r, nil
}
func (s *Service) ExecuteApprovedChange(ctx context.Context, change, attempt, user string) (model.QueryResult, error) {
	artifact, e := s.approvedAttempt(ctx, change, attempt, user)
	if e != nil {
		return model.QueryResult{}, e
	}
	r, e := s.approvedPreflight(ctx, artifact.ConnectionID, user, artifact.Node, artifact.Script)
	if e != nil {
		return model.QueryResult{}, e
	}
	defer r.release()
	again, e := s.approvedAttempt(ctx, change, attempt, user)
	if e != nil {
		return model.QueryResult{}, e
	}
	if !reflect.DeepEqual(again, artifact) {
		return model.QueryResult{}, core.Error{Kind: core.Conflict, Detail: "approved artifact changed during preflight"}
	}
	request := model.QueryRequest{Statement: artifact.Script, Node: canonicalNode(artifact.Node)}
	if e = s.prepareLocalInfile(ctx, artifact.ConnectionID, user, artifact.Script, &r.config); e != nil {
		return model.QueryResult{}, e
	}
	token := &model.CancelToken{}
	held := r.clone()
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan executionOutcome, 1)
	go func() {
		defer held.release()
		result, e := model.RunWithLifecycle(run, held.config, func(native context.Context) (model.QueryResult, error) {
			return held.driver.RunTracked(native, held.config, request, token)
		})
		done <- executionOutcome{result, e}
	}()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return model.QueryResult{}, ctx.Err()
		case outcome := <-done:
			return outcome.result, outcome.err
		case <-timer.C:
			current, e := s.approvedAttempt(ctx, change, attempt, user)
			if e != nil || !reflect.DeepEqual(current, artifact) {
				if handle := token.Handle(); handle != nil {
					_ = r.driver.Cancel(ctx, r.config, *handle)
				}
				return model.QueryResult{}, core.Error{Kind: core.Forbidden, Detail: "change attempt revoked during execution; cancellation was attempted, outcome requires reconciliation"}
			}
			timer.Reset(500 * time.Millisecond)
		}
	}
}
