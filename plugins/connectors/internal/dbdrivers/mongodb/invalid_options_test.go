package mongodb

import (
	"context"
	"encoding/json"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
	"testing"
	"time"
)

func TestMissingNativeOperationInputsCannotClaimSuccess(t *testing.T) {
	f := startMongoWire(t, false)
	d := New()
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Params: map[string]json.RawMessage{}})
	defer d.Close(context.Background(), cfg.CacheKey())
	node := "chosen"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, tt := range []struct{ statement, want string }{{`{collection:'c',op:'dropIndex'}`, "dropIndex requires an index name"}, {`{collection:'c',op:'replaceOne',filter:{}}`, "replaceOne requires a replacement document"}, {`{collection:'c',op:'insertOne'}`, "insert requires at least one document"}} {
		_, err := d.Run(ctx, cfg, model.QueryRequest{Statement: tt.statement, Node: &node})
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Fatalf("%s got %v want %s", tt.statement, err, tt.want)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen["dropIndexes"] || f.seen["update"] || f.seen["insert"] {
		t.Fatal("invalid operations reached server")
	}
}

func TestDropIndexPreservesExplicitEmptyName(t *testing.T) {
	for _, statement := range []string{`{collection:'c',op:'dropIndex',index_name:''}`, `db.c.dropIndex('')`} {
		parsed, err := parseCommand(statement)
		if err != nil || parsed.IndexName == nil || *parsed.IndexName != "" {
			t.Fatalf("explicit empty index name lost: %v", err)
		}
	}
}
