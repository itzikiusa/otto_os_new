package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/transcript"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Process and Starter expose process ownership, not fabricated database results.
// The production starter owns/reaps the child; fixtures use a private HTTP peer.
type Process interface {
	PID() int
	Alive() bool
	Stop(context.Context) error
}
type Starter interface {
	Start(context.Context, string, string) (Process, string, error)
}
type ClickHouseOptions struct {
	Starter Starter
	HTTP    *http.Client
	Now     func() time.Time
}
type ClickHouse struct {
	bin, dir                           string
	starter                            Starter
	http                               *http.Client
	now                                func() time.Time
	lifetime                           context.Context
	cancel                             context.CancelFunc
	life                               sync.Mutex
	mu                                 sync.Mutex
	child                              Process
	endpoint                           string
	parked, closed                     bool
	closeJoined                        bool
	closeError                         error
	inflight                           uint64
	lastUse                            time.Time
	wakeHook                           func()
	queries, readRows, parks, restarts atomic.Uint64
}
type ClickHouseStats struct{ Queries, ReadRows, Parks, Restarts uint64 }

func (c *ClickHouse) Stats() ClickHouseStats {
	return ClickHouseStats{c.queries.Load(), c.readRows.Load(), c.parks.Load(), c.restarts.Load()}
}
func internal(message string, err error) error {
	if err != nil {
		message += err.Error()
	}
	return core.Error{Kind: core.Internal, Detail: message}
}
func StartClickHouse(ctx context.Context, bin, dir string, o ClickHouseOptions) (*ClickHouse, error) {
	if o.Starter == nil {
		o.Starter = OSStarter{}
	}
	if prepare, ok := o.Starter.(interface {
		Prepare(context.Context, string) error
	}); ok {
		if err := prepare.Prepare(ctx, dir); err != nil {
			return nil, err
		}
	}
	if o.HTTP == nil {
		o.HTTP = &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	lifetime, cancel := context.WithCancel(context.Background())
	c := &ClickHouse{bin: bin, dir: dir, starter: o.Starter, http: o.HTTP, now: o.Now, lifetime: lifetime, cancel: cancel, lastUse: o.Now()}
	p, endpoint, err := c.starter.Start(ctx, bin, dir)
	if err != nil {
		cancel()
		return nil, err
	}
	c.child = p
	c.endpoint = endpoint
	return c, nil
}

// Lease pins a real endpoint across sidecar exporters. Close is idempotent.
type Lease struct {
	Endpoint string
	c        *ClickHouse
	stamp    bool
	once     sync.Once
}

func (l *Lease) Close() error {
	if l == nil {
		return nil
	}
	l.once.Do(func() {
		l.c.mu.Lock()
		if l.c.inflight > 0 {
			l.c.inflight--
		}
		if l.stamp {
			l.c.lastUse = l.c.now()
		}
		l.c.mu.Unlock()
	})
	return nil
}
func (c *ClickHouse) SetWakeHook(h func()) { c.mu.Lock(); c.wakeHook = h; c.mu.Unlock() }
func (c *ClickHouse) acquire(ctx context.Context, stamp, wake, requireChild bool) (*Lease, bool, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, false, internal("clickhouse closed", nil)
	}
	if (c.parked && !wake) || (requireChild && c.child == nil) {
		c.mu.Unlock()
		return nil, false, nil
	}
	parked := c.parked
	c.inflight++
	endpoint := c.endpoint
	c.mu.Unlock()
	l := &Lease{c: c, stamp: stamp, Endpoint: endpoint}
	if parked {
		if err := c.unpark(ctx); err != nil {
			l.Close()
			return nil, false, err
		}
		c.mu.Lock()
		l.Endpoint = c.endpoint
		c.mu.Unlock()
	}
	return l, true, nil
}
func (c *ClickHouse) WakeBackground(ctx context.Context) (*Lease, error) {
	l, _, e := c.acquire(ctx, false, true, false)
	return l, e
}
func (c *ClickHouse) TryKeepAwakeBackground() *Lease {
	l, _, _ := c.acquire(context.Background(), false, false, true)
	return l
}
func (c *ClickHouse) ForegroundLease(ctx context.Context) (*Lease, error) {
	l, _, e := c.acquire(ctx, true, true, false)
	return l, e
}
func (c *ClickHouse) unpark(ctx context.Context) error {
	c.life.Lock()
	defer c.life.Unlock()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return internal("clickhouse closed", nil)
	}
	if !c.parked {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	p, endpoint, err := c.starter.Start(ctx, c.bin, c.dir)
	c.mu.Lock()
	c.parked = false
	c.child = p
	if err == nil {
		c.endpoint = endpoint
	}
	hook := c.wakeHook
	c.mu.Unlock()
	if err != nil {
		return err
	}
	c.restarts.Add(1)
	if hook != nil {
		hook()
	}
	return nil
}
func (c *ClickHouse) MaybePark(ctx context.Context, after time.Duration) (bool, error) {
	c.life.Lock()
	defer c.life.Unlock()
	c.mu.Lock()
	if c.closed || c.parked || c.child == nil || c.inflight != 0 || c.now().Sub(c.lastUse) < after {
		c.mu.Unlock()
		return false, nil
	}
	c.parked = true
	p := c.child
	c.child = nil
	c.mu.Unlock()
	err := p.Stop(ctx)
	c.parks.Add(1)
	return true, err
}
func (c *ClickHouse) ServerAlive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && (c.parked || (c.child != nil && c.child.Alive()))
}
func (c *ClickHouse) PID() *int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.child == nil {
		return nil
	}
	p := c.child.PID()
	return &p
}
func (c *ClickHouse) Parked() bool    { c.mu.Lock(); defer c.mu.Unlock(); return c.parked }
func (c *ClickHouse) DataDir() string { return c.dir }

// ShutdownJoined is positive original-process/group disposition, independent
// of Alive and independent of post-join scratch-cleanup diagnostics.
func (c *ClickHouse) ShutdownJoined() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed && c.closeJoined
}
func (c *ClickHouse) Close() error {
	c.life.Lock()
	defer c.life.Unlock()
	c.mu.Lock()
	if c.closed && c.closeJoined {
		err := c.closeError
		c.mu.Unlock()
		return err
	}
	first := !c.closed
	c.closed = true
	c.parked = false
	original := c.child
	c.mu.Unlock()
	if first {
		if c.cancel != nil {
			c.cancel()
		}
		if c.http != nil {
			if transport, ok := c.http.Transport.(interface{ CloseIdleConnections() }); ok {
				transport.CloseIdleConnections()
			}
		}
	}
	joined := original == nil
	var stopErr error
	if original != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
		stopErr = original.Stop(ctx)
		cancel()
		if proof, ok := original.(interface{ ShutdownJoined() bool }); ok {
			joined = proof.ShutdownJoined()
		} else {
			joined = stopErr == nil
		}
	}
	if !joined && stopErr == nil {
		stopErr = errors.New("original ClickHouse shutdown remains unproved")
	}
	c.mu.Lock()
	if c.closeError == nil {
		c.closeError = stopErr
	} else if joined && stopErr != nil {
		c.closeError = errors.Join(c.closeError, stopErr)
	}
	if joined {
		c.closeJoined = true
		c.child = nil
	}
	// Unknown ownership keeps the SAME original Process reachable for retry.
	result := c.closeError
	c.mu.Unlock()
	return result
}
func (c *ClickHouse) request(ctx context.Context, endpoint, query, body string, timeout time.Duration, insert bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stop := context.AfterFunc(c.lifetime, cancel)
	defer stop()
	target := endpoint + "/"
	if query != "" {
		target += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(body))
	if err != nil {
		return "", internal("clickhouse http: ", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		prefix := "clickhouse http: "
		if insert {
			prefix = "clickhouse insert http: "
		}
		return "", internal(prefix, err)
	}
	defer resp.Body.Close()
	if !insert {
		c.queries.Add(1)
		if n, ok := summaryReadRows(resp.Header.Get("X-ClickHouse-Summary")); ok {
			c.readRows.Add(n)
		}
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		if !insert {
			return "", internal("clickhouse response body: ", err)
		}
		b = nil
	} // source insert .text().unwrap_or_default()
	text := transcript.LossyUTF8(b)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		prefix := "clickhouse query failed: "
		if insert {
			prefix = "clickhouse insert failed: "
		}
		return "", internal(prefix+strings.TrimSpace(text), nil)
	}
	return text, nil
}
func (c *ClickHouse) post(ctx context.Context, sql, settings string, timeout time.Duration) (string, error) {
	l, err := c.ForegroundLease(ctx)
	if err != nil {
		return "", err
	}
	defer l.Close()
	return c.request(ctx, l.Endpoint, settings, sql, timeout, false)
}
func splitStatements(sql string) []string {
	lines := strings.Split(sql, "\n")
	for i, line := range lines {
		lines[i] = strings.SplitN(line, "--", 2)[0]
	}
	var result []string
	for _, part := range strings.Split(strings.Join(lines, "\n"), ";") {
		if s := strings.TrimSpace(part); s != "" {
			result = append(result, s)
		}
	}
	return result
}
func (c *ClickHouse) Exec(ctx context.Context, sql string) error {
	for _, s := range splitStatements(sql) {
		if _, err := c.post(ctx, s, "wait_end_of_query=1", 30*time.Minute); err != nil {
			return err
		}
	}
	return nil
}

const querySettings = "output_format_json_quote_64bit_integers=0&prefer_column_name_to_alias=1"

func (c *ClickHouse) QueryRows(ctx context.Context, sql string) ([]any, error) {
	b, e := c.post(ctx, sql+"\nFORMAT JSONEachRow", querySettings, 120*time.Second)
	if e != nil {
		return nil, e
	}
	return parseRows(b)
}
func (c *ClickHouse) QueryRowsBackground(ctx context.Context, sql string, wake bool) ([]any, bool, error) {
	l, ran, err := c.acquire(ctx, false, wake, false)
	if err != nil || !ran {
		return nil, ran, err
	}
	defer l.Close()
	b, e := c.request(ctx, l.Endpoint, querySettings, sql+"\nFORMAT JSONEachRow", 120*time.Second, false)
	if e != nil {
		return nil, true, e
	}
	rows, e := parseRows(b)
	return rows, true, e
}
func (c *ClickHouse) QueryBatch(ctx context.Context, queries []string) ([][]any, error) {
	return c.queryBatch(ctx, queries, false)
}
func (c *ClickHouse) queryBatch(ctx context.Context, queries []string, ordered bool) ([][]any, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rows := make([][]any, len(queries))
	var wg sync.WaitGroup
	var once sync.Once
	var failure error
	for i, q := range queries {
		wg.Add(1)
		go func(i int, q string) {
			defer wg.Done()
			query := c.QueryRows
			if ordered {
				query = c.queryValues
			}
			r, e := query(ctx, q)
			if e != nil {
				once.Do(func() { failure = e; cancel() })
				return
			}
			rows[i] = r
		}(i, q)
	}
	wg.Wait()
	if failure != nil {
		return nil, failure
	}
	return rows, nil
}
func (c *ClickHouse) sendInsert(ctx context.Context, l *Lease, table, ndjson string) error {
	defer l.Close()
	_, err := c.request(ctx, l.Endpoint, "query="+percentEncode("INSERT INTO "+table+" FORMAT JSONEachRow")+"&date_time_input_format=best_effort&async_insert=1&wait_for_async_insert=1&async_insert_busy_timeout_ms=10000", ndjson, 120*time.Second, true)
	return err
}
func (c *ClickHouse) InsertNDJSON(ctx context.Context, table, ndjson string) error {
	if strings.TrimSpace(ndjson) == "" {
		return nil
	}
	l, e := c.ForegroundLease(ctx)
	if e != nil {
		return e
	}
	return c.sendInsert(ctx, l, table, ndjson)
}
func (c *ClickHouse) InsertNDJSONBackground(ctx context.Context, table, ndjson string) (bool, error) {
	if strings.TrimSpace(ndjson) == "" {
		return true, nil
	}
	l, ran, e := c.acquire(ctx, false, false, false)
	if e != nil || !ran {
		return ran, e
	}
	return true, c.sendInsert(ctx, l, table, ndjson)
}
func percentEncode(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || strings.ContainsRune("-_.~", rune(b)) {
			out.WriteByte(b)
		} else {
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}
	return out.String()
}
func parseRows(body string) ([]any, error) {
	out := []any{}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if _, e := serdejson.ParseValue([]byte(line)); e != nil {
			return nil, internal("parse clickhouse row: ", e)
		}
		var v any
		d := json.NewDecoder(strings.NewReader(line))
		d.UseNumber()
		if e := d.Decode(&v); e != nil {
			return nil, internal("parse clickhouse row: ", e)
		}
		v = normalizeValue(v)
		out = append(out, v)
	}
	return out, nil
}
func normalizeValue(v any) any {
	switch x := v.(type) {
	case json.Number:
		n, _ := serdejson.NormalizeNumber(string(x))
		return n
	case []any:
		for i := range x {
			x[i] = normalizeValue(x[i])
		}
	case map[string]any:
		for k := range x {
			x[k] = normalizeValue(x[k])
		}
	}
	return v
}
func summaryReadRows(h string) (uint64, bool) {
	rows, e := parseRows(h)
	if e != nil || len(rows) != 1 {
		return 0, false
	}
	m, ok := rows[0].(map[string]any)
	if !ok {
		return 0, false
	}
	var s string
	switch v := m["read_rows"].(type) {
	case string:
		s = v
	case json.Number:
		s = string(v)
	default:
		return 0, false
	}
	n, e := strconv.ParseUint(s, 10, 64)
	return n, e == nil
}

// Version prefers the current server; the source binary fallback deliberately
// reads stdout's first line even when --version exits unsuccessfully.
func (c *ClickHouse) Version(ctx context.Context) (string, error) {
	if rows, e := c.QueryRows(ctx, "SELECT version() AS v"); e == nil && len(rows) > 0 {
		if m, ok := rows[0].(map[string]any); ok {
			if v, ok := m["v"].(string); ok {
				return "ClickHouse server version " + v, nil
			}
		}
	}
	out, err := exec.CommandContext(ctx, c.bin, "local", "--version").Output()
	if err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			return "", internal("clickhouse --version: ", err)
		}
	}
	return strings.TrimSpace(strings.SplitN(transcript.LossyUTF8(out), "\n", 2)[0]), nil
}
