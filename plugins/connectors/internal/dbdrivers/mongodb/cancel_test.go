package mongodb

import (
	"context"
	"encoding/json"
	"go.mongodb.org/mongo-driver/v2/bson"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"sync/atomic"
	"testing"
	"time"
)

func TestCancelResolvesServerOwnedCommentAndPreservesRawShardOpID(t *testing.T) {
	f := startMongoWire(t, false)
	var aggregateCalls, killCalls atomic.Int32
	f.mu.Lock()
	f.reply = func(command bson.D) bson.D {
		switch command[0].Key {
		case "aggregate":
			call := aggregateCalls.Add(1)
			if call == 1 {
				return bson.D{{Key: "ok", Value: 0.0}, {Key: "code", Value: int32(13)}, {Key: "errmsg", Value: "not authorized fixture"}}
			}
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "admin.$cmd.aggregate"}, {Key: "firstBatch", Value: bson.A{bson.D{{Key: "opid", Value: "shard:101"}}}}}}}
		case "killOp":
			killCalls.Add(1)
			op, _ := docValue(command, "op")
			if op != "shard:101" {
				t.Error("raw shard id lost", op)
			}
			return bson.D{{Key: "ok", Value: 1.0}}
		default:
			return bson.D{{Key: "ok", Value: 1.0}}
		}
	}
	f.mu.Unlock()
	d := New()
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Params: map[string]json.RawMessage{}})
	defer d.Close(context.Background(), cfg.CacheKey())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := d.Cancel(ctx, cfg, model.QueryHandle{Kind: model.MongoComment, Text: "otto:server-owned"}); err != nil {
		t.Fatal(err)
	}
	if aggregateCalls.Load() != 2 || killCalls.Load() != 1 {
		t.Fatalf("currentOp fallback and kill not executed: %d %d", aggregateCalls.Load(), killCalls.Load())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, command := range f.commands {
		if command[0].Key != "aggregate" {
			continue
		}
		raw, _ := docValue(command, "pipeline")
		pipeline := raw.(bson.A)
		match := pipeline[1].(bson.D)[0].Value.(bson.D)
		if match[0].Key != "command.comment" || match[0].Value != "otto:server-owned" {
			t.Fatal(match)
		}
	}
}
