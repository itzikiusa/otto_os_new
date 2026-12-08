// Package journal owns the usage-only SQLite checkpoint/outbox. It never joins
// otto-state's migration namespace or resets corrupt state.
package journal

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	_ "github.com/mattn/go-sqlite3"
	"net/url"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/usage/model"
	"sort"
	"sync"
)

type Journal struct {
	db    *sql.DB
	mu    sync.Mutex
	parts map[string]string
}

func Open(ctx context.Context, path string) (*Journal, error) {
	u := url.URL{Scheme: "file", Path: path}
	q := url.Values{"mode": {"rwc"}, "_journal_mode": {"WAL"}, "_synchronous": {"FULL"}, "_busy_timeout": {"5000"}}
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite3", u.String())
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	fail := func(e error) (*Journal, error) { db.Close(); return nil, e }
	for _, ddl := range []string{"CREATE TABLE IF NOT EXISTS checkpoint_parts (path TEXT PRIMARY KEY, payload TEXT NOT NULL)", "CREATE TABLE IF NOT EXISTS outbox (sequence INTEGER PRIMARY KEY AUTOINCREMENT, event_id TEXT NOT NULL UNIQUE, payload TEXT NOT NULL)"} {
		if _, e = db.ExecContext(ctx, ddl); e != nil {
			return fail(e)
		}
	}
	var check string
	if e = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check); e != nil {
		return fail(e)
	}
	if check != "ok" {
		return fail(fmt.Errorf("usage journal integrity: %s", check))
	}
	rows, e := db.QueryContext(ctx, "SELECT path,payload FROM checkpoint_parts")
	if e != nil {
		return fail(e)
	}
	parts := map[string]string{}
	for rows.Next() {
		var key, value string
		if e = rows.Scan(&key, &value); e != nil {
			rows.Close()
			return fail(e)
		}
		parts[key] = value
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return fail(e)
	}
	return &Journal{db: db, parts: parts}, nil
}
func (j *Journal) Close() error { return j.db.Close() }
func (j *Journal) Checkpoint(ctx context.Context) (json.RawMessage, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.parts) == 0 {
		return nil, nil
	}
	return inflate(j.parts)
}
func (j *Journal) Commit(ctx context.Context, checkpoint json.RawMessage, events []model.Event) error {
	next, e := flatten(checkpoint)
	if e != nil {
		return e
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	tx, e := j.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var pending int64
	if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM outbox").Scan(&pending); e != nil {
		return e
	}
	if pending > 100000 || uint64(len(events)) > uint64(100000-pending) {
		return fmt.Errorf("usage outbox full; source checkpoint retained")
	}
	for _, key := range sortedKeys(j.parts) {
		if _, ok := next[key]; !ok {
			if _, e = tx.ExecContext(ctx, "DELETE FROM checkpoint_parts WHERE path=?", key); e != nil {
				return e
			}
		}
	}
	for _, key := range sortedKeys(next) {
		value := next[key]
		if old, ok := j.parts[key]; !ok || old != value {
			if _, e = tx.ExecContext(ctx, "INSERT INTO checkpoint_parts(path,payload) VALUES(?,?) ON CONFLICT(path) DO UPDATE SET payload=excluded.payload", key, value); e != nil {
				return e
			}
		}
	}
	for _, event := range events {
		row := model.DurableEvent{EventID: core.NewID(), Event: event}
		payload, err := json.Marshal(row)
		if err != nil {
			return err
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO outbox(event_id,payload) VALUES(?,?)", row.EventID, string(payload)); e != nil {
			return e
		}
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	j.parts = next
	return nil
}
func (j *Journal) PendingCount(ctx context.Context) (uint64, error) {
	var n int64
	e := j.db.QueryRowContext(ctx, "SELECT count(*) FROM outbox").Scan(&n)
	return uint64(n), e
}
func (j *Journal) Pending(ctx context.Context, limit uint32) ([]model.DurableEvent, error) {
	rows, e := j.db.QueryContext(ctx, "SELECT payload FROM outbox ORDER BY sequence LIMIT ?", limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []model.DurableEvent{}
	for rows.Next() {
		var s string
		if e = rows.Scan(&s); e != nil {
			return nil, e
		}
		event, decodeErr := model.DecodeDurableEvent([]byte(s))
		if decodeErr != nil {
			e = decodeErr
			return nil, e
		}
		out = append(out, event)
	}
	return out, rows.Err()
}
func (j *Journal) Ack(ctx context.Context, events []model.DurableEvent) error {
	tx, e := j.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, event := range events {
		if _, e = tx.ExecContext(ctx, "DELETE FROM outbox WHERE event_id=?", event.EventID); e != nil {
			return e
		}
	}
	return tx.Commit()
}
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
func parseValue(raw []byte) (any, error) {
	if _, e := serdejson.ParseValue(raw); e != nil {
		return nil, e
	}
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e := d.Decode(&v); e != nil {
		return nil, e
	}
	return normalize(v), nil
}
func normalize(v any) any {
	switch x := v.(type) {
	case json.Number:
		n, _ := serdejson.NormalizeNumber(string(x))
		return n
	case []any:
		for i := range x {
			x[i] = normalize(x[i])
		}
	case map[string]any:
		for k := range x {
			x[k] = normalize(x[k])
		}
	}
	return v
}
func jsonBytes(v any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if e := encoder.Encode(v); e != nil {
		return nil, e
	}
	return bytes.TrimSuffix(out.Bytes(), []byte{'\n'}), nil
}
func flatten(raw json.RawMessage) (map[string]string, error) {
	value, e := parseValue(raw)
	if e != nil {
		return nil, e
	}
	out := map[string]string{}
	var visit func(any, []string) error
	visit = func(value any, path []string) error {
		if m, ok := value.(map[string]any); ok && len(m) > 0 {
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, key := range keys {
				p := append(append([]string{}, path...), key)
				if e := visit(m[key], p); e != nil {
					return e
				}
			}
			return nil
		}
		if path == nil {
			path = []string{}
		}
		p, e := jsonBytes(path)
		if e != nil {
			return e
		}
		b, e := jsonBytes(value)
		if e != nil {
			return e
		}
		out[string(p)] = string(b)
		return nil
	}
	if e = visit(value, nil); e != nil {
		return nil, e
	}
	return out, nil
}
func inflate(parts map[string]string) (json.RawMessage, error) {
	var root any = map[string]any{}
	for _, encoded := range sortedKeys(parts) {
		rawPath, e := parseValue([]byte(encoded))
		if e != nil {
			return nil, e
		}
		keys, ok := rawPath.([]any)
		if !ok {
			return nil, fmt.Errorf("checkpoint path must be a string array")
		}
		path := make([]string, len(keys))
		for i, v := range keys {
			key, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("checkpoint path must be a string array")
			}
			path[i] = key
		}
		value, e := parseValue([]byte(parts[encoded]))
		if e != nil {
			return nil, e
		}
		if len(path) == 0 {
			root = value
			continue
		}
		m, ok := root.(map[string]any)
		if !ok {
			m = map[string]any{}
			root = m
		}
		for i, key := range path {
			if i == len(path)-1 {
				m[key] = value
				break
			}
			child, ok := m[key].(map[string]any)
			if !ok {
				child = map[string]any{}
				m[key] = child
			}
			m = child
		}
	}
	b, e := jsonBytes(root)
	return json.RawMessage(b), e
}
