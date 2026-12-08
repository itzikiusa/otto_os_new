package mongodb

import (
	"context"
	"encoding/json"
	"errors"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"testing"
	"time"
)

func TestDetachedOldCleanupCannotCloseNewClient(t *testing.T) {
	f := startMongoWire(t, false)
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Params: map[string]json.RawMessage{}})
	d := New()
	defer d.Close(context.Background(), cfg.CacheKey())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if result, err := d.Test(ctx, cfg); err != nil || !result.OK {
		t.Fatal(result, err)
	}
	old, ok := d.clients.GetReady(cfg.CacheKey())
	if !ok {
		t.Fatal("client not cached")
	}
	captured := d.Detach(cfg.CacheKey())
	if captured == nil || d.clients.Len() != 0 {
		t.Fatal("detach did not capture old generation")
	}
	if result, err := d.Test(ctx, cfg); err != nil || !result.OK {
		t.Fatal(result, err)
	}
	replacement, ok := d.clients.GetReady(cfg.CacheKey())
	if !ok || replacement == old {
		t.Fatal("replacement generation not admitted")
	}
	captured.Close(ctx, cfg.CacheKey())
	if !replacement.usable() {
		t.Fatal("old cleanup retired new generation")
	}
	if result, err := d.Test(ctx, cfg); err != nil || !result.OK {
		t.Fatal("old cleanup closed new generation", result, err)
	}
}
func TestIdleRetirementLetsExistingNativeLeaseFinish(t *testing.T) {
	f := startMongoWire(t, false)
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Params: map[string]json.RawMessage{}})
	d := New()
	defer d.Close(context.Background(), cfg.CacheKey())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, release, err := d.client(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Ping(ctx, nil); err != nil {
		release()
		t.Fatal(err)
	}
	if n := d.EvictIdle(ctx, 0); n != 1 {
		release()
		t.Fatal(n)
	}
	if err = client.Ping(ctx, nil); err != nil {
		release()
		t.Fatal("idle retirement killed active lease", err)
	}
	release()
	if err = client.Ping(ctx, nil); !errors.Is(err, mongo.ErrClientDisconnected) {
		t.Fatal("unleased retired pool did not close", err)
	}
	if result, err := d.Test(ctx, cfg); err != nil || !result.OK {
		t.Fatal("idle eviction prevented reconnect", result, err)
	}
}
