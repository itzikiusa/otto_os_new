package redis

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

var _ model.Driver = (*Driver)(nil)

func testDriver(t *testing.T) *Driver {
	t.Helper()
	d, e := New()
	if e != nil {
		t.Fatal(e)
	}
	return d
}

type enginePeer struct {
	mu       sync.Mutex
	seen     [][]string
	conns    []net.Conn
	listener net.Listener
}

func engineFixture(t *testing.T) (model.Config, *enginePeer) {
	return engineFixtureWithOverride(t, nil)
}

func engineFixtureWithOverride(t *testing.T, override func([]string) (string, bool)) (model.Config, *enginePeer) {
	t.Helper()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	p := &enginePeer{listener: l}
	var wg sync.WaitGroup
	go func() {
		for {
			conn, e := l.Accept()
			if e != nil {
				return
			}
			p.mu.Lock()
			p.conns = append(p.conns, conn)
			p.mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer conn.Close()
				r := bufio.NewReader(conn)
				db := "0"
				var queued [][]string
				inTx := false
				var eval func([]string) string
				eval = func(c []string) string {
					if override != nil {
						if response, ok := override(c); ok {
							return response
						}
					}
					switch c[0] {
					case "AUTH":
						if !reflect.DeepEqual(c, []string{"AUTH", "fixture", "fixture-secret"}) {
							return "-WRONGPASS fixture\r\n"
						}
						return "+OK\r\n"
					case "SELECT":
						db = c[1]
						return "+OK\r\n"
					case "PING":
						return "+PONG\r\n"
					case "INFO":
						if c[1] == "server" {
							return bulk("redis_version:8.0.1\r\n")
						}
						return bulk("# Keyspace\r\ndb3:keys=3,expires=0\r\n")
					case "SCAN":
						return "*2\r\n$1\r\n0\r\n*3\r\n" + bulk("ns:a") + bulk("plain") + bulk("ns:b")
					case "TYPE":
						if c[1] == "oversized" {
							return "$1000000000\r\n"
						}
						return "+list\r\n"
					case "TTL":
						return ":-1\r\n"
					case "OBJECT":
						return "-NOPERM fixture\r\n"
					case "LLEN":
						return ":2\r\n"
					case "LRANGE":
						return "*2\r\n" + bulk("a") + bulk("b")
					case "GET":
						if c[1] == "delay" {
							time.Sleep(8 * time.Millisecond)
						}
						return bulk(db)
					case "SET":
						return "+OK\r\n"
					case "FAIL":
						return "-ERR fixture\r\n"
					case "INCR":
						return ":11\r\n"
					case "MULTI":
						inTx = true
						return "+OK\r\n"
					case "EXEC":
						inTx = false
						out := fmt.Sprintf("*%d\r\n", len(queued))
						for _, q := range queued {
							out += eval(q)
						}
						queued = nil
						return out
					case "DISCARD":
						inTx = false
						queued = nil
						return "+OK\r\n"
					}
					return "-ERR unknown fixture command\r\n"
				}
				for {
					cmd, e := readFixtureCommand(r)
					if e != nil {
						return
					}
					p.mu.Lock()
					p.seen = append(p.seen, cmd)
					p.mu.Unlock()
					var reply string
					if inTx && cmd[0] != "EXEC" && cmd[0] != "DISCARD" {
						queued = append(queued, cmd)
						reply = "+QUEUED\r\n"
					} else {
						reply = eval(cmd)
					}
					if _, e = conn.Write([]byte(reply)); e != nil {
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		l.Close()
		p.mu.Lock()
		for _, c := range p.conns {
			c.Close()
		}
		p.mu.Unlock()
		wg.Wait()
	})
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Redis, Host: "127.0.0.1", Port: uint16(l.Addr().(*net.TCPAddr).Port), User: ptr("fixture"), Password: ptr("fixture-secret"), Database: ptr("3")})
	return cfg, p
}
func bulk(s string) string { return fmt.Sprintf("$%d\r\n%s\r\n", len(s), s) }
func TestDriverNativeProbeSchemaDetailAndStaticCompletion(t *testing.T) {
	cfg, peer := engineFixture(t)
	d := testDriver(t)
	defer d.Close(context.Background(), cfg.CacheKey())
	caps := d.Capabilities()
	if caps.Engine != model.Redis || caps.Cancel || caps.Explain || caps.SQL || caps.Joins || caps.Transactions || !caps.MultiStatement || caps.DefaultPort != 6379 || !reflect.DeepEqual(caps.SchemaLevels, []string{"Database", "Namespace", "Key"}) {
		t.Fatal(caps)
	}
	probe, e := d.Test(context.Background(), cfg)
	if e != nil || !probe.OK || probe.ServerVersion == nil || *probe.ServerVersion != "8.0.1" || probe.LatencyMS == nil {
		t.Fatal(probe, e)
	}
	roots, e := d.SchemaRoot(context.Background(), cfg)
	if e != nil || len(roots) != 2 || roots[0].ID != "kdb:0" || roots[1].ID != "kdb:3" {
		t.Fatal(roots, e)
	}
	children, e := d.SchemaChildren(context.Background(), cfg, model.ParseNodePath("kdb:3"), nil)
	if e != nil || len(children) != 2 || children[0].Kind != model.NodeKeyNamespace || children[0].ID != "kdb:3/ns:ns" || children[1].Label != "plain" {
		t.Fatal(children, e)
	}
	detail, e := d.ObjectDetail(context.Background(), cfg, model.ParseNodePath("kdb:3/key:plain"))
	if e != nil {
		t.Fatal(e)
	}
	extra := detail.Extra.(map[string]any)
	if extra["type"] != "list" || extra["ttl"] != int64(-1) || extra["encoding"] != nil || !reflect.DeepEqual(extra["preview"], []any{"a", "b"}) {
		t.Fatal(extra)
	}
	peer.mu.Lock()
	before := len(peer.seen)
	peer.mu.Unlock()
	completion, e := d.Completion(context.Background(), cfg, model.CompletionContext{Prefix: "unmatched"})
	if e != nil || len(completion.Items) < 150 {
		t.Fatal("source catalog absent", len(completion.Items), e)
	}
	for _, want := range []string{"XREAD", "HPEXPIRETIME", "JSON.GET", "TS.GET", "BF.EXISTS"} {
		found := false
		for _, i := range completion.Items {
			if i.Label == want && i.Kind == model.CompletionCommand && i.Detail != nil {
				found = true
			}
		}
		if !found {
			t.Fatal("source completion missing", want)
		}
	}
	peer.mu.Lock()
	after := len(peer.seen)
	peer.mu.Unlock()
	if before != after {
		t.Fatal("completion unexpectedly scanned live keyspace")
	}
}
func TestDriverRunBatchIsolationNestedErrorsScopesAndTimeouts(t *testing.T) {
	cfg, _ := engineFixture(t)
	d := testDriver(t)
	defer d.Close(context.Background(), cfg.CacheKey())
	ctx := context.Background()
	three := uint64(3)
	r, e := d.Run(ctx, cfg, model.QueryRequest{Statement: "SELECT 8\nGET current", MaxRows: &three})
	if e != nil || r.Statement == nil || len(r.MoreResults) != 1 || r.MoreResults[0].Rows[0][0] != "8" {
		t.Fatal(r, e)
	}
	r, e = d.Run(ctx, cfg, model.QueryRequest{Statement: "GET current"})
	if e != nil || r.Statement != nil || r.Rows[0][0] != "3" {
		t.Fatal("SELECT leaked across calls", r, e)
	}
	r, e = d.Run(ctx, cfg, model.QueryRequest{Statement: "GET current", Node: ptr("kdb:4")})
	if e != nil || r.Rows[0][0] != "4" {
		t.Fatal("scope lost", r, e)
	}
	r, e = d.Run(ctx, cfg, model.QueryRequest{Statement: "MULTI\nINCR key\nFAIL\nGET key\nEXEC"})
	if e != nil || len(r.MoreResults) != 4 || len(r.MoreResults[3].Rows) != 3 || r.MoreResults[3].Rows[1][0] != "(error) ResponseError: fixture" {
		t.Fatal("EXEC successful siblings lost", r, e)
	}
	r, e = d.Run(ctx, cfg, model.QueryRequest{Statement: "PING\nFAIL\nSET never written"})
	if e != nil || len(r.MoreResults) != 1 || !r.MoreResults[0].Errored {
		t.Fatal("batch did not stop", r, e)
	}
	if _, e = d.Run(ctx, cfg, model.QueryRequest{Statement: "FAIL"}); e == nil {
		t.Fatal("single-command server error became success")
	}
	ms := uint64(15)
	if _, e = d.Run(ctx, cfg, model.QueryRequest{Statement: "GET delay\nGET delay\nGET delay", TimeoutMS: &ms}); e != nil {
		t.Fatal("per-command timeout became whole-batch budget", e)
	}
	bad := cfg
	bad.Database = ptr("-1")
	if _, e = d.Run(ctx, bad, model.QueryRequest{Statement: "DEL key"}); e == nil {
		t.Fatal("invalid configured scope accepted")
	}
	for _, statement := range []string{"PING\nSET key 'unterminated", "PING\nSUBSCRIBE channel"} {
		if _, e = d.Run(ctx, cfg, model.QueryRequest{Statement: statement}); e == nil {
			t.Fatal("batch validation failed", statement)
		}
	}
}
func TestDriverInheritedUnsupportedContracts(t *testing.T) {
	d := testDriver(t)
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Redis})
	ctx := context.Background()
	if _, e := d.NativeGrants(ctx, cfg); e == nil || !strings.Contains(e.Error(), "native_scope_required") {
		t.Fatal(e)
	}
	if _, e := d.QueryPlan(ctx, cfg, "GET key", nil); e == nil || !strings.Contains(e.Error(), "explain not supported") {
		t.Fatal(e)
	}
	if _, _, e := d.ImportRows(ctx, cfg, "key", nil, nil, 10, nil); e == nil {
		t.Fatal("unsupported import claimed success")
	}
	search, e := d.SearchObjects(ctx, cfg, model.ObjectSearchReq{})
	if e != nil || search.Supported {
		t.Fatal(search, e)
	}
	graph, e := d.SchemaGraphBulk(ctx, cfg, "", 100)
	if e != nil || graph != nil {
		t.Fatal(graph, e)
	}
	if d.CachedCompletionSnapshot(cfg, "") != nil {
		t.Fatal("fake completion cache")
	}
	if e = d.Cancel(ctx, cfg, model.QueryHandle{}); e != nil {
		t.Fatal("source cancel no-op changed", e)
	}
}

func TestDriverCachedLeaseDetachAndIdleGenerationOwnership(t *testing.T) {
	cfg, _ := engineFixture(t)
	d := testDriver(t)
	ctx := context.Background()
	defer d.Close(ctx, cfg.CacheKey())
	old, release, e := d.metadata(ctx, cfg, 3)
	if e != nil {
		t.Fatal(e)
	}
	same, releaseSame, e := d.metadata(ctx, cfg, 3)
	if e != nil || same != old {
		t.Fatal("healthy metadata socket not reused", e)
	}
	releaseSame()
	captured := d.Detach(cfg.CacheKey())
	if captured == nil {
		t.Fatal("source detach must return captured driver")
	}
	fresh, releaseFresh, e := d.metadata(ctx, cfg, 3)
	if e != nil || fresh == old {
		t.Fatal("new generation reused detached socket", e)
	}
	captured.Close(ctx, cfg.CacheKey())
	if !old.alive() {
		t.Fatal("detached cleanup interrupted old active lease")
	}
	if _, e = one(ctx, old, "PING"); e != nil {
		t.Fatal(e)
	}
	release()
	if old.alive() {
		t.Fatal("unowned old socket survived last active lease")
	}
	if _, e = one(ctx, fresh, "PING"); e != nil {
		t.Fatal("old cleanup closed replacement", e)
	}
	releaseFresh()
	if n := d.EvictIdle(ctx, 0); n != 1 || fresh.alive() {
		t.Fatal("idle ownership retirement", n, fresh.alive())
	}
	newest, releaseNewest, e := d.metadata(ctx, cfg, 3)
	if e != nil || newest == fresh {
		t.Fatal("idle connection reused", e)
	}
	releaseNewest()
}
func TestDriverConcurrentMetadataInitializationPerKey(t *testing.T) {
	cfg, peer := engineFixture(t)
	d := testDriver(t)
	ctx := context.Background()
	defer d.Close(ctx, cfg.CacheKey())
	var wg sync.WaitGroup
	got := make(chan *connection, 12)
	fail := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, release, e := d.metadata(ctx, cfg, 3)
			if e != nil {
				fail <- e
				return
			}
			defer release()
			got <- c
			if _, e = one(ctx, c, "PING"); e != nil {
				fail <- e
			}
		}()
	}
	wg.Wait()
	close(got)
	close(fail)
	for e := range fail {
		t.Error(e)
	}
	var first *connection
	for c := range got {
		if first == nil {
			first = c
		} else if c != first {
			t.Fatal("per-key initialization duplicated sockets")
		}
	}
	peer.mu.Lock()
	auth := 0
	for _, cmd := range peer.seen {
		if cmd[0] == "AUTH" {
			auth++
		}
	}
	peer.mu.Unlock()
	if auth != 1 {
		t.Fatal("AUTH was not reused", auth)
	}
}
func TestDriverLifecycleRefusesNewOperationsAndInterruptsActiveMetadata(t *testing.T) {
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Redis})
	cfg.Lifecycle = model.NewLifecycle()
	d := testDriver(t)
	defer d.Close(context.Background(), cfg.CacheKey())
	started, release := make(chan struct{}), make(chan struct{})
	wire, _ := pipeFixture(t, func(cmd []string) string { close(started); <-release; return bulk("db0:keys=0\r\n") })
	c, e := fromStream(context.Background(), wire, "", "", 0, defaultLimits(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	d.clients.InsertReady(cfg.CacheKey()+"|db=0", &cachedConnection{conn: c, owned: true})
	done := make(chan error, 1)
	go func() { _, e := d.SchemaRoot(context.Background(), cfg); done <- e }()
	<-started
	cfg.Lifecycle.Retire()
	select {
	case e = <-done:
		if e == nil {
			t.Fatal("retired active operation returned success")
		}
	case <-time.After(time.Second):
		t.Fatal("active metadata ignored lifecycle")
	}
	close(release)
	if _, e = d.Run(context.Background(), cfg, model.QueryRequest{Statement: "PING"}); e == nil {
		t.Fatal("retired config admitted run")
	}
}
func TestDriverBufferedExportsUseRealFormatterAndSelectedScope(t *testing.T) {
	cfg, _ := engineFixture(t)
	d := testDriver(t)
	defer d.Close(context.Background(), cfg.CacheKey())
	var out bytes.Buffer
	counts, e := d.ExportToWriter(context.Background(), cfg, "LRANGE key 0 50", ptr("kdb:6"), model.CSVWithNames, nil, exporter.NewDirectWriter(&out))
	if e != nil || counts.Rows != 2 || out.String() != "value\na\nb\n" {
		t.Fatal(counts, out.String(), e)
	}
	path := filepath.Join(t.TempDir(), "rows.ndjson")
	counts, e = d.ExportToPath(context.Background(), cfg, "GET key", ptr("kdb:6"), model.NDJSON, nil, path)
	raw, readErr := os.ReadFile(path)
	if e != nil || readErr != nil || counts.Rows != 1 || string(raw) != "{\"value\":\"6\"}\n" {
		t.Fatal(counts, string(raw), e, readErr)
	}
}
func TestDriverNativeFailuresAreInlineAndFramingFailuresReconnect(t *testing.T) {
	cfg, peer := engineFixture(t)
	d := testDriver(t)
	defer d.Close(context.Background(), cfg.CacheKey())
	bad := cfg
	bad.Password = ptr("wrong-fixture-password")
	probe, e := d.Test(context.Background(), bad)
	if e != nil || probe.OK || probe.LatencyMS == nil {
		t.Fatal("native auth failure did not produce ok=false", probe, e)
	}
	if _, e = d.ObjectDetail(context.Background(), cfg, model.ParseNodePath("kdb:3/key:oversized")); e == nil || !strings.Contains(e.Error(), "receive budget") {
		t.Fatal("metadata receive-budget failure hidden", e)
	}
	if _, e = d.SchemaRoot(context.Background(), cfg); e != nil {
		t.Fatal("retired metadata did not reconnect", e)
	}
	peer.mu.Lock()
	auth := 0
	for _, cmd := range peer.seen {
		if cmd[0] == "AUTH" {
			auth++
		}
	}
	peer.mu.Unlock()
	if auth != 3 {
		t.Fatal("unexpected auth/replay count", auth)
	}
}
func TestDriverInvalidBinaryVerbNeverReachesWire(t *testing.T) {
	cfg, peer := engineFixture(t)
	d := testDriver(t)
	defer d.Close(context.Background(), cfg.CacheKey())
	if _, e := d.Run(context.Background(), cfg, model.QueryRequest{Statement: `"\xff" key`}); e == nil || !strings.Contains(e.Error(), "command name must be valid UTF-8") {
		t.Fatal(e)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	for _, cmd := range peer.seen {
		if cmd[0] == string([]byte{255}) {
			t.Fatal("invalid verb reached server")
		}
	}
}

func TestDriverProbeAllFailuresRemainInlineAndPINGTypeIsValidated(t *testing.T) {
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Redis})
	d := testDriver(t)
	defer d.Close(context.Background(), cfg.CacheKey())
	wire, _ := pipeFixture(t, func(cmd []string) string {
		if cmd[0] == "PING" {
			return "*1\r\n+wrong-shape\r\n"
		}
		return "-ERR unavailable\r\n"
	})
	c, err := fromStream(context.Background(), wire, "", "", 0, defaultLimits(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	d.clients.InsertReady(cfg.CacheKey()+"|db=0", &cachedConnection{conn: c, owned: true})
	probe, err := d.Test(context.Background(), cfg)
	if err != nil || probe.OK || probe.LatencyMS == nil {
		t.Fatal("native PING conversion failure not inline", probe, err)
	}
	cfg.Lifecycle = model.NewLifecycle()
	cfg.Lifecycle.Retire()
	probe, err = d.Test(context.Background(), cfg)
	if err != nil || probe.OK || probe.LatencyMS == nil {
		t.Fatal("retired config probe failure not inline", probe, err)
	}
}

func TestDriverFilteredNamespaceTreeAndPassiveCapHint(t *testing.T) {
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Redis})
	d := testDriver(t)
	defer d.Close(context.Background(), cfg.CacheKey())
	wire, peer := pipeFixture(t, func(cmd []string) string {
		if cmd[0] == "SCAN" {
			out := "*2\r\n$1\r\n0\r\n*501\r\n"
			for i := 0; i < 501; i++ {
				out += bulk(fmt.Sprintf("ns:%03d", i))
			}
			return out
		}
		return "+string\r\n"
	})
	c, err := fromStream(context.Background(), wire, "", "", 0, defaultLimits(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	d.clients.InsertReady(cfg.CacheKey()+"|db=0", &cachedConnection{conn: c, owned: true})
	filter := "a*["
	nodes, err := d.SchemaChildren(context.Background(), cfg, model.ParseNodePath("kdb:0/ns:ns"), &filter)
	if err != nil || len(nodes) != 501 {
		t.Fatal(len(nodes), err)
	}
	hint := nodes[len(nodes)-1]
	if hint.Kind != model.NodeFolder || hint.HasChildren || hint.Label != "⋯ More keys — refine the prefix" {
		t.Fatal(hint)
	}
	if nodes[0].ID != "kdb:0/key:ns:000" || nodes[499].ID != "kdb:0/key:ns:499" {
		t.Fatal("flat sorted key listing/cap changed")
	}
	commands := peer.protocolCommands()
	if !reflect.DeepEqual(commands[0], []string{"SCAN", "0", "MATCH", `ns:a\*\[*`, "COUNT", "500"}) {
		t.Fatal("literal namespace filter changed", commands[0])
	}
	before := len(commands)
	if _, err = d.SchemaChildren(context.Background(), cfg, model.ParseNodePath("kdb:-1"), nil); err == nil {
		t.Fatal("invalid keyspace accepted")
	}
	if len(peer.protocolCommands()) != before {
		t.Fatal("invalid keyspace reached transport")
	}
}
func TestDriverProbeVersionLookupRemainsBestEffort(t *testing.T) {
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Redis})
	d := testDriver(t)
	defer d.Close(context.Background(), cfg.CacheKey())
	wire, _ := pipeFixture(t, func(cmd []string) string {
		if cmd[0] == "PING" {
			return "+PONG\r\n"
		}
		return "-NOPERM INFO disabled\r\n"
	})
	c, err := fromStream(context.Background(), wire, "", "", 0, defaultLimits(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	d.clients.InsertReady(cfg.CacheKey()+"|db=0", &cachedConnection{conn: c, owned: true})
	probe, err := d.Test(context.Background(), cfg)
	if err != nil || !probe.OK || probe.ServerVersion != nil {
		t.Fatal("optional INFO failure invalidated PING", probe, err)
	}
}

func TestDriverActualInheritedDelegationsAndSnapshotAssembler(t *testing.T) {
	cfg, _ := engineFixture(t)
	d := testDriver(t)
	defer d.Close(context.Background(), cfg.CacheKey())
	ctx := context.Background()
	nodes, err := d.SchemaChildrenWithCounts(ctx, cfg, model.ParseNodePath("kdb:3"), nil, true)
	if err != nil || len(nodes) != 2 || nodes[0].Kind != model.NodeKeyNamespace {
		t.Fatal("count opt-in changed ordinary Redis listing", nodes, err)
	}
	detail, err := d.ObjectDetailWithOpts(ctx, cfg, model.ParseNodePath("kdb:3/key:plain"), true)
	if err != nil || detail.Name != "plain" || detail.Extra.(map[string]any)["type"] != "list" {
		t.Fatal("detail opts lost native delegation", detail, err)
	}
	var token model.CancelToken
	result, err := d.RunTracked(ctx, cfg, model.QueryRequest{Statement: "GET key", Node: ptr("kdb:6")}, &token)
	if err != nil || result.Rows[0][0] != "6" || token.Handle() != nil {
		t.Fatal("source untracked Redis run changed", result, err)
	}
	d.InvalidateCompletionCache(ctx, cfg)
	if d.CachedCompletionSnapshot(cfg, "") != nil {
		t.Fatal("Redis acquired a nonexistent snapshot cache")
	}
	snap := &model.SchemaSnapshot{Objects: []model.ObjectSnap{{Name: "orders", Fields: []model.FieldSnap{{Name: "id", Rank: model.RankPK}}}}}
	items := d.AssembleCompletion(snap, model.CompletionContext{Prefix: "SELECT "})
	found := false
	for _, item := range items {
		if item.Label == "id" {
			found = true
		}
	}
	if !found {
		t.Fatal("source default snapshot SQL assembler not bound")
	}
	if d.Detach("not-in-cache") == nil {
		t.Fatal("source empty detach stopped returning a captured driver")
	}
}
