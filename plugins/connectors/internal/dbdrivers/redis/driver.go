// Package redis implements Otto's Redis DB Explorer engine and bounded native
// request/response transport. Metadata and console sessions never share state.
package redis

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/completion"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/defaults"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

type Driver struct {
	defaults.Base
	clients        *model.ResourceCache[*cachedConnection]
	versionMu      sync.RWMutex
	serverVersions map[string]string
}

var _ model.Driver = (*Driver)(nil)

func New() (*Driver, error) {
	d := &Driver{
		clients:        model.NewResourceCache(func(c *cachedConnection) { c.retire() }),
		serverVersions: make(map[string]string),
	}
	base, e := defaults.New(d, defaults.Options{WriteBuffered: exporter.WriteBuffered, ExportToPath: exporter.ExportToPath, AssembleCompletion: completion.AssembleDefault})
	if e != nil {
		return nil, e
	}
	d.Base = base
	return d, nil
}
func (d *Driver) Engine() model.Engine { return model.Redis }
func (d *Driver) Capabilities() model.Capabilities {
	return model.Capabilities{Engine: model.Redis, MultiStatement: true, DefaultPort: 6379, SchemaLevels: []string{"Database", "Namespace", "Key"}, QueryLanguage: "redis"}
}
func (d *Driver) Test(ctx context.Context, cfg model.Config) (model.TestResult, error) {
	start := time.Now()
	if e := cfg.Check(); e != nil {
		ms := uint64(time.Since(start).Milliseconds())
		return model.TestResult{LatencyMS: &ms, Message: e.Error()}, nil
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	fail := func(e error) (model.TestResult, error) {
		ms := uint64(time.Since(start).Milliseconds())
		return model.TestResult{LatencyMS: &ms, Message: e.Error()}, nil
	}
	c, release, e := d.metadata(ctx, cfg, defaultDB(cfg))
	if e != nil {
		return fail(e)
	}
	defer release()
	pong, e := one(ctx, c, "PING")
	if e != nil {
		return fail(e)
	}
	if _, ok := pong.stringValue(); !ok {
		return fail(fmt.Errorf("redis: PING response is not string compatible"))
	}
	version := d.CachedServerVersion(cfg)
	if version == nil {
		if v, e := one(ctx, c, "INFO", "server"); e == nil {
			if s, ok := v.stringValue(); ok {
				version = d.recordVersion(cfg, s)
			}
		}
	}
	ms := uint64(time.Since(start).Milliseconds())
	return model.TestResult{OK: true, LatencyMS: &ms, Message: "Connected", ServerVersion: version}, nil
}

// CachedServerVersion returns the version learned by a probe or schema browse.
func (d *Driver) CachedServerVersion(cfg model.Config) *string {
	key := cfg.CacheKey()
	d.versionMu.RLock()
	version, ok := d.serverVersions[key]
	d.versionMu.RUnlock()
	if !ok {
		return nil
	}
	return &version
}

func (d *Driver) recordVersion(cfg model.Config, serverInfo string) *string {
	version := infoField(serverInfo, "redis_version")
	if version != nil {
		key := cfg.CacheKey()
		d.versionMu.Lock()
		d.serverVersions[key] = *version
		d.versionMu.Unlock()
	}
	return version
}

func (d *Driver) SchemaRoot(ctx context.Context, cfg model.Config) ([]model.SchemaNode, error) {
	if e := cfg.Check(); e != nil {
		return nil, e
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	c, release, e := d.metadata(ctx, cfg, defaultDB(cfg))
	if e != nil {
		return nil, e
	}
	defer release()
	var info string
	var loaded bool
	if d.CachedServerVersion(cfg) == nil {
		replies, err := c.pipeline(ctx, [][][]byte{command("INFO", "keyspace"), command("INFO", "server")})
		if err == nil {
			keyspace, keyspaceOK := replies[0].stringValue()
			server, serverOK := replies[1].stringValue()
			if keyspaceOK && serverOK {
				info, loaded = keyspace, true
				d.recordVersion(cfg, server)
			}
		}
	}
	if !loaded {
		v, err := one(ctx, c, "INFO", "keyspace")
		if err != nil {
			return nil, upstream(err)
		}
		info, loaded = v.stringValue()
		if !loaded {
			return nil, upstream(errFraming)
		}
	}
	nodes := []model.SchemaNode{}
	sawZero := false
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "db") {
			continue
		}
		dbPart, stats, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		for strings.HasPrefix(dbPart, "db") {
			dbPart = strings.TrimPrefix(dbPart, "db")
		}
		n, e := strconv.ParseUint(dbPart, 10, 32)
		if e != nil {
			continue
		}
		keys := int64(0)
		for _, part := range strings.Split(stats, ",") {
			if count, ok := strings.CutPrefix(strings.TrimSpace(part), "keys="); ok {
				keys, _ = strconv.ParseInt(count, 10, 64)
				break
			}
		}
		if n == 0 {
			sawZero = true
		}
		nodes = append(nodes, model.NewSchemaNode(fmt.Sprintf("kdb:%d", n), fmt.Sprintf("db%d", n), model.NodeKeyspace).WithDetail(fmt.Sprintf("%d keys", keys)).Expandable())
	}
	if !sawZero {
		nodes = append([]model.SchemaNode{model.NewSchemaNode("kdb:0", "db0", model.NodeKeyspace).WithDetail("0 keys").Expandable()}, nodes...)
	}
	return nodes, nil
}
func (d *Driver) SchemaChildren(ctx context.Context, cfg model.Config, parent model.NodePath, filter *string) ([]model.SchemaNode, error) {
	if e := cfg.Check(); e != nil {
		return nil, e
	}
	raw := parent.Get("kdb")
	if raw == nil {
		return nil, invalid("redis: expected a keyspace node (kdb:<n>)")
	}
	db, ok := parseDB(*raw)
	if !ok {
		return nil, invalid("redis: expected a keyspace node (kdb:<n>)")
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	c, release, e := d.metadata(ctx, cfg, db)
	if e != nil {
		return nil, e
	}
	defer release()
	ns := parent.Get("ns")
	if ns != nil || filter != nil {
		pattern := ""
		if ns != nil {
			pattern = globEscape(*ns) + ":"
		}
		if filter != nil {
			pattern += globEscape(*filter)
		}
		pattern += "*"
		keys, more, e := scanKeys(ctx, c, &pattern, 500)
		if e != nil {
			return nil, upstream(e)
		}
		return keyNodes(ctx, c, db, keys, more)
	}
	keys, more, e := scanKeys(ctx, c, nil, 3000)
	if e != nil {
		return nil, upstream(e)
	}
	namespaces := map[string]int{}
	bare := []string{}
	for _, key := range keys {
		if prefix, _, ok := strings.Cut(key, ":"); ok {
			namespaces[prefix]++
		} else {
			bare = append(bare, key)
		}
	}
	prefixes := make([]string, 0, len(namespaces))
	for prefix := range namespaces {
		prefixes = append(prefixes, prefix)
	}
	sort.Strings(prefixes)
	nodes := []model.SchemaNode{}
	for _, prefix := range prefixes {
		detail := strconv.Itoa(namespaces[prefix])
		if more {
			detail += "+"
		}
		nodes = append(nodes, model.NewSchemaNode(fmt.Sprintf("kdb:%d/ns:%s", db, prefix), prefix+":*", model.NodeKeyNamespace).WithDetail(detail).Expandable())
	}
	sort.Strings(bare)
	bare = bare[:min(500, len(bare))]
	children, e := keyNodes(ctx, c, db, bare, more)
	if e != nil {
		return nil, e
	}
	nodes = append(nodes, children...)
	if more {
		nodes = append(nodes, truncationHint(db, "Showing a sample — type a prefix to filter"))
	}
	return nodes, nil
}
func keyNodes(ctx context.Context, c *connection, db int64, keys []string, more bool) ([]model.SchemaNode, error) {
	sort.Strings(keys)
	nodes := []model.SchemaNode{}
	for start := 0; start < len(keys); start += 500 {
		end := min(len(keys), start+500)
		commands := make([][][]byte, 0, end-start)
		for _, key := range keys[start:end] {
			commands = append(commands, command("TYPE", key))
		}
		values, e := c.pipeline(ctx, commands)
		valid := e == nil && len(values) == len(commands)
		if valid {
			for _, v := range values {
				if _, ok := v.stringValue(); !ok {
					valid = false
					break
				}
			}
		}
		for i, key := range keys[start:end] {
			ty := "unknown"
			if valid {
				ty, _ = values[i].stringValue()
			}
			nodes = append(nodes, model.NewSchemaNode(fmt.Sprintf("kdb:%d/key:%s", db, key), key, model.NodeKey).WithDetail(ty))
		}
	}
	if !c.alive() {
		return nil, upstream(c.failure())
	}
	if more {
		nodes = append(nodes, truncationHint(db, "More keys — refine the prefix"))
	}
	return nodes, nil
}
func truncationHint(db int64, msg string) model.SchemaNode {
	return model.NewSchemaNode(fmt.Sprintf("kdb:%d/hint:%s", db, msg), "⋯ "+msg, model.NodeFolder)
}
func (d *Driver) ObjectDetail(ctx context.Context, cfg model.Config, path model.NodePath) (model.ObjectDetail, error) {
	if e := cfg.Check(); e != nil {
		return model.ObjectDetail{}, e
	}
	raw := path.Get("kdb")
	if raw == nil {
		return model.ObjectDetail{}, invalid("redis: object detail requires a keyspace (kdb:<n>)")
	}
	db, ok := parseDB(*raw)
	if !ok {
		return model.ObjectDetail{}, invalid("redis: object detail requires a keyspace (kdb:<n>)")
	}
	key := path.Get("key")
	if key == nil {
		return model.ObjectDetail{}, invalid("redis: object detail requires a key (key:<k>)")
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	c, release, e := d.metadata(ctx, cfg, db)
	if e != nil {
		return model.ObjectDetail{}, e
	}
	defer release()
	ty, ttl, encoding := keyHeader(ctx, c, *key)
	if !c.alive() {
		return model.ObjectDetail{}, upstream(c.failure())
	}
	length, preview := lengthPreview(ctx, c, *key, ty)
	if !c.alive() {
		return model.ObjectDetail{}, upstream(c.failure())
	}
	detail := model.NewObjectDetail(*key, model.NodeKey)
	var encodingValue, lengthValue any
	if encoding != nil {
		encodingValue = *encoding
	}
	if length != nil {
		lengthValue = *length
	}
	detail.Extra = map[string]any{"type": ty, "ttl": ttl, "encoding": encodingValue, "length": lengthValue, "preview": preview}
	return detail, nil
}
func (d *Driver) Run(ctx context.Context, cfg model.Config, req model.QueryRequest) (model.QueryResult, error) {
	if e := cfg.Check(); e != nil {
		return model.QueryResult{}, e
	}
	type parsed struct {
		raw   string
		parts [][]byte
	}
	commands := []parsed{}
	for _, line := range strings.Split(req.Statement, "\n") {
		line = strings.TrimSpace(line)
		parts, e := splitArgs(line)
		if e != nil {
			return model.QueryResult{}, invalid(e.Error())
		}
		if len(parts) == 0 {
			continue
		}
		if e = refuseCommand(parts); e != nil {
			return model.QueryResult{}, invalid(e.Error())
		}
		commands = append(commands, parsed{line, parts})
	}
	if len(commands) == 0 {
		return model.QueryResult{}, invalid("redis: no command provided")
	}
	db, e := keyspaceFor(cfg, req)
	if e != nil {
		return model.QueryResult{}, e
	}
	timeout := time.Duration(0)
	if req.TimeoutMS != nil && *req.TimeoutMS > 0 {
		timeout = durationMillis(*req.TimeoutMS)
	}
	response := 30 * time.Second
	if timeout > 0 {
		response = max(response, timeout) + 5*time.Second
		if response < 0 {
			response = time.Duration(1<<63 - 1)
		}
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	c, e := openConnection(ctx, cfg, db, response)
	if e != nil {
		return model.QueryResult{}, upstream(e)
	}
	defer c.close()
	maxRows := uint64(1000)
	if req.MaxRows != nil {
		maxRows = *req.MaxRows
	}
	budget := model.DefaultByteBudget()
	results := []model.QueryResult{}
	for _, cmd := range commands {
		if !utf8.Valid(cmd.parts[0]) {
			e := invalid("redis: command name must be valid UTF-8")
			if len(commands) == 1 {
				return model.QueryResult{}, e
			}
			results = append(results, model.ErroredBatchEntry(model.StatementPreview(cmd.raw), e.Error()))
			break
		}
		started := time.Now()
		operation, stop := context.WithCancel(ctx)
		if timeout > 0 {
			stop()
			operation, stop = context.WithTimeout(ctx, timeout)
		}
		values, e := c.pipeline(operation, [][][]byte{cmd.parts})
		timedOut := operation.Err() == context.DeadlineExceeded
		stop()
		if e == nil {
			e = values[0].serverError()
		}
		if timedOut {
			e = fmt.Errorf("redis: command timed out after %dms", *req.TimeoutMS)
		}
		if e != nil {
			if len(commands) == 1 {
				return model.QueryResult{}, upstream(e)
			}
			results = append(results, model.ErroredBatchEntry(model.StatementPreview(cmd.raw), upstream(e).Error()))
			break
		}
		r := shapeReply(values[0], maxRows, budget)
		r.Stats.DurationMS = uint64(time.Since(started).Milliseconds())
		r.Stats.RowCount = uint64(len(r.Rows))
		if len(commands) > 1 {
			preview := model.StatementPreview(cmd.raw)
			r.Statement = &preview
		}
		results = append(results, r)
	}
	return model.FoldBatchResults(results), nil
}
func durationMillis(ms uint64) time.Duration {
	if ms > uint64((1<<63-1)/int64(time.Millisecond)) {
		return time.Duration(1<<63 - 1)
	}
	return time.Duration(ms) * time.Millisecond
}
func (d *Driver) Completion(_ context.Context, _ model.Config, _ model.CompletionContext) (model.CompletionResponse, error) {
	items := make([]model.CompletionItem, 0, len(commandCatalog))
	for _, item := range commandCatalog {
		detail := item[1]
		items = append(items, model.CompletionItem{Label: item[0], Kind: model.CompletionCommand, Detail: &detail})
	}
	return model.CompletionResponse{Items: items}, nil
}
func (d *Driver) Detach(key string) model.Driver {
	captured, e := New()
	if e != nil {
		return nil
	}
	for _, entry := range d.clients.TakeWhere(func(k string) bool { return strings.HasPrefix(k, key+"|") }) {
		captured.clients.InsertReady(entry.Key, entry.Value)
	}
	return captured
}
func (d *Driver) Close(_ context.Context, key string) {
	for _, c := range d.clients.RemoveWhere(func(k string) bool { return strings.HasPrefix(k, key+"|") }) {
		c.retire()
	}
	d.versionMu.Lock()
	delete(d.serverVersions, key)
	d.versionMu.Unlock()
}
func (d *Driver) EvictIdle(_ context.Context, idle time.Duration) int {
	entries := d.clients.TakeIdle(idle)
	for _, entry := range entries {
		entry.Value.retire()
	}
	if len(entries) > 0 {
		d.versionMu.Lock()
		for _, entry := range entries {
			key := entry.Key
			if split := strings.LastIndexByte(key, '|'); split >= 0 {
				key = key[:split]
			}
			delete(d.serverVersions, key)
		}
		d.versionMu.Unlock()
	}
	return len(entries)
}

// Cache ownership is distinct from active leases. Detach transfers that single
// ownership; close/idle retirement waits for old operations without finding a
// replacement by key or closing a new generation's socket.
type cachedConnection struct {
	mu     sync.Mutex
	conn   *connection
	owned  bool
	active int
}

func (c *cachedConnection) usable() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.owned && c.conn.alive()
}
func (c *cachedConnection) acquire() (*connection, func(), bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.owned || !c.conn.alive() {
		return nil, nil, false
	}
	c.active++
	return c.conn, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.active--
		if c.active == 0 && !c.owned {
			c.conn.close()
		}
	}, true
}
func (c *cachedConnection) retire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.owned = false
	if c.active == 0 {
		c.conn.close()
	}
}
func (d *Driver) metadata(ctx context.Context, cfg model.Config, db int64) (*connection, func(), error) {
	if db < 0 {
		return nil, nil, invalid("redis: database index must be non-negative")
	}
	if e := cfg.Check(); e != nil {
		return nil, nil, e
	}
	key := fmt.Sprintf("%s|db=%d", cfg.CacheKey(), db)
	for {
		v, e := d.clients.GetOrTryInit(ctx, key, cfg.Lifecycle, func(c *cachedConnection) bool { return c.usable() }, func(ctx context.Context) (*cachedConnection, error) {
			c, e := openConnection(ctx, cfg, db, 30*time.Second)
			if e != nil {
				return nil, e
			}
			return &cachedConnection{conn: c, owned: true}, nil
		})
		if e != nil {
			return nil, nil, upstream(e)
		}
		if c, release, ok := v.acquire(); ok {
			return c, release, nil
		}
		if e = ctx.Err(); e != nil {
			return nil, nil, e
		}
	}
}
func openConnection(ctx context.Context, cfg model.Config, db int64, responseTimeout time.Duration) (*connection, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	wire, e := dialWire(ctx, cfg.ResolvedConfig)
	if e != nil {
		return nil, e
	}
	return fromStream(ctx, wire, nonempty(cfg.User), nonempty(cfg.Password), db, defaultLimits(), responseTimeout)
}
