package mongodb

import (
	"context"
	"encoding/json"
	"go.mongodb.org/mongo-driver/v2/bson"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
	"testing"
	"time"
)

func TestNativeWriteTimeoutWarnsServerMayStillComplete(t *testing.T) {
	f := startMongoWire(t, false)
	f.mu.Lock()
	f.reply = func(command bson.D) bson.D {
		if command[0].Key == "update" {
			time.Sleep(150 * time.Millisecond)
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "n", Value: int32(1)}, {Key: "nModified", Value: int32(1)}}
		}
		return bson.D{{Key: "ok", Value: 1.0}}
	}
	f.mu.Unlock()
	d := New()
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Params: map[string]json.RawMessage{}})
	defer d.Close(context.Background(), cfg.CacheKey())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	node := "chosen"
	_, err := d.Run(ctx, cfg, model.QueryRequest{Statement: "db.c.updateOne({},{$set:{x:1}})", Node: &node, TimeoutMS: uintPtr(50)})
	if err == nil || !strings.Contains(err.Error(), "mongodb: write timed out after 50ms (client-side — the server may still complete it)") {
		t.Fatal(err)
	}
}
