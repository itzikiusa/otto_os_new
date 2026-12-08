package mongodb

import (
	"context"
	"fmt"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"otto/internal/core"
	"otto/internal/dbdrivers/completion"
	"otto/internal/dbdrivers/defaults"
	"otto/internal/dbdrivers/exporter"
	"otto/internal/dbdrivers/model"
	"otto/internal/sqlast"
	"sync"
	"time"
)

type managedClient struct {
	client  *mongo.Client
	mu      sync.Mutex
	refs    int
	retired bool
}

func (p *managedClient) usable() bool { p.mu.Lock(); defer p.mu.Unlock(); return !p.retired }
func (p *managedClient) lease() (func(), bool) {
	p.mu.Lock()
	if p.retired {
		p.mu.Unlock()
		return nil, false
	}
	p.refs++
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		p.refs--
		closeNow := p.retired && p.refs == 0
		p.mu.Unlock()
		if closeNow {
			p.disconnect(context.Background())
		}
	}, true
}
func (p *managedClient) disconnect(ctx context.Context) {
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = p.client.Disconnect(bounded)
}
func (p *managedClient) retire(ctx context.Context, force bool) {
	p.mu.Lock()
	p.retired = true
	closeNow := force || p.refs == 0
	p.mu.Unlock()
	if closeNow {
		p.disconnect(ctx)
	}
}

type sampleKey struct{ connection, database, collection string }
type sampleOutcome struct {
	sample  collectionSample
	failure string
}

// Driver is intentionally not registered by the daemon until the full source
// matrix in db-mongodb.md passes. SQL translation is an explicit pending seam.
type Driver struct {
	defaults.Base
	clients     *model.ResourceCache[*managedClient]
	completions *completion.Cache
	samples     *completion.SingleFlight[sampleKey, sampleOutcome]
	shell       mongoshRunner
	parser      sqlast.Parser
}

func New(parsers ...sqlast.Parser) *Driver {
	d := &Driver{clients: model.NewResourceCache(func(p *managedClient) { p.retire(context.Background(), true) }), completions: completion.NewCache(), samples: completion.NewSingleFlight[sampleKey, sampleOutcome]()}
	if len(parsers) > 0 {
		d.parser = parsers[0]
	}
	base, err := defaults.New(d, defaults.Options{WriteBuffered: exporter.WriteBuffered, ExportToPath: exporter.ExportToPath, AssembleCompletion: completion.AssembleDefault})
	if err != nil {
		panic(err)
	}
	d.Base = base
	return d
}
func (*Driver) Engine() model.Engine { return model.Mongodb }
func (*Driver) Capabilities() model.Capabilities {
	return model.Capabilities{Engine: model.Mongodb, SQL: false, Joins: false, Transactions: false, MultiStatement: true, Cancel: true, Explain: true, DefaultPort: 27017, SchemaLevels: []string{"Database", "Collection", "Field"}, QueryLanguage: "mongo"}
}
func invalid(message string) error { return core.Error{Kind: core.Invalid, Detail: message} }
func upstream(err error) error {
	if err == nil {
		return nil
	}
	return core.Error{Kind: core.Upstream, Detail: err.Error()}
}
func (d *Driver) client(ctx context.Context, cfg model.Config) (*mongo.Client, func(), error) {
	if err := cfg.Check(); err != nil {
		return nil, nil, err
	}
	key := cfg.CacheKey()
	for {
		p, err := d.clients.GetOrTryInit(ctx, key, cfg.Lifecycle, func(p *managedClient) bool { return p.usable() }, func(ctx context.Context) (*managedClient, error) {
			opts, err := clientOptions(cfg.ResolvedConfig)
			if err != nil {
				return nil, upstream(err)
			}
			client, err := mongo.Connect(opts)
			if err != nil {
				return nil, upstream(err)
			}
			return &managedClient{client: client}, nil
		})
		if err != nil {
			return nil, nil, err
		}
		if release, ok := p.lease(); ok {
			return p.client, release, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
	}
}
func (d *Driver) Test(ctx context.Context, cfg model.Config) (model.TestResult, error) {
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) (model.TestResult, error) {
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return model.TestResult{Message: err.Error()}, nil
		}
		defer release()
		return probeNative(ctx, client)
	})
}
func (d *Driver) Close(ctx context.Context, key string) {
	if p, ok := d.clients.Remove(key); ok {
		p.retire(ctx, true)
	}
	d.invalidateKey(key)
}
func (d *Driver) invalidateKey(key string) {
	d.completions.Invalidate(key)
	d.samples.InvalidateWhere(func(k sampleKey) bool { return k.connection == key })
}
func (d *Driver) InvalidateCompletionCache(_ context.Context, cfg model.Config) {
	d.invalidateKey(cfg.CacheKey())
}
func (d *Driver) Detach(key string) model.Driver {
	captured := New(d.parser)
	for _, entry := range d.clients.TakeWhere(func(k string) bool { return k == key }) {
		captured.clients.InsertReady(entry.Key, entry.Value)
	}
	d.invalidateKey(key)
	return captured
}
func (d *Driver) EvictIdle(ctx context.Context, idle time.Duration) int {
	d.completions.Sweep()
	d.samples.Sweep()
	entries := d.clients.TakeIdle(idle)
	for _, entry := range entries {
		entry.Value.retire(ctx, false)
		d.invalidateKey(entry.Key)
	}
	return len(entries)
}
func (d *Driver) String() string {
	return fmt.Sprintf("MongoDB driver (%d cached client handles)", d.clients.Len())
}
