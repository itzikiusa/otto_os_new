package mongodb

import (
	"context"
	"encoding/json"
	"go.mongodb.org/mongo-driver/v2/bson"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTreeDetailAndCompletionShareOneBoundedSample(t *testing.T) {
	f := startMongoWire(t, false)
	var samples atomic.Int32
	batch := func(ns string, docs bson.A) bson.D {
		return bson.D{{Key: "ok", Value: 1.0}, {Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: ns}, {Key: "firstBatch", Value: docs}}}}
	}
	f.mu.Lock()
	f.reply = func(command bson.D) bson.D {
		switch command[0].Key {
		case "collStats":
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "count", Value: int64(1234)}, {Key: "avgObjSize", Value: int64(370000)}, {Key: "storageSize", Value: int64(42)}}
		case "aggregate":
			samples.Add(1)
			raw, _ := docValue(command, "pipeline")
			pipeline := raw.(bson.A)
			sample := pipeline[0].(bson.D)[0].Value.(bson.D)
			if size, _ := docValue(sample, "size"); size != int64(5) {
				t.Error("sample not sized by byte budget", size)
			}
			return batch("chosen.c", bson.A{bson.D{{Key: "_id", Value: int32(1)}, {Key: "addr", Value: bson.D{{Key: "city", Value: "one"}}}}, bson.D{{Key: "_id", Value: int32(2)}, {Key: "later", Value: true}}})
		case "listIndexes":
			return batch("chosen.c", bson.A{bson.D{{Key: "name", Value: "_id_"}, {Key: "key", Value: bson.D{{Key: "_id", Value: int32(1)}}}}, bson.D{{Key: "name", Value: "city_unique"}, {Key: "key", Value: bson.D{{Key: "addr.city", Value: int32(1)}}}, {Key: "unique", Value: true}, {Key: "expireAfterSeconds", Value: int64(90)}}})
		case "listCollections":
			return batch("chosen.$cmd.listCollections", bson.A{bson.D{{Key: "name", Value: "c"}, {Key: "type", Value: "collection"}, {Key: "options", Value: bson.D{{Key: "validator", Value: bson.D{{Key: "required", Value: true}}}}}}})
		case "listDatabases":
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "databases", Value: bson.A{bson.D{{Key: "name", Value: "chosen"}}}}}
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
	path := model.ParseNodePath("db:chosen/coll:c")
	fields, err := d.SchemaChildren(ctx, cfg, path, nil)
	if err != nil || len(fields) != 3 || fields[0].Label != "_id" {
		t.Fatal(fields, err)
	}
	detail, err := d.ObjectDetail(ctx, cfg, path)
	if err != nil || detail.RowCount == nil || *detail.RowCount != 1234 || len(detail.Indexes) != 2 {
		t.Fatal(detail, err)
	}
	if !strings.Contains(jsonText(t, detail.Indexes[1].Definition), `"expireAfterSeconds":90`) {
		t.Fatal("raw index definition lost")
	}
	extra := jsonText(t, detail.Extra)
	for _, part := range []string{`"sampled_paths"`, `"addr.city"`, `"sample"`, `"validator"`} {
		if !strings.Contains(extra, part) {
			t.Fatal("detail view missing", part)
		}
	}
	node := "db:chosen/coll:c"
	database := "chosen"
	response, err := d.Completion(ctx, cfg, model.CompletionContext{Prefix: "db.c.find({ ", Database: &database, Node: &node})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, item := range response.Items {
		seen[item.Label] = true
	}
	if !seen["addr.city"] || !seen["later"] || !seen["$match"] {
		t.Fatal("completion fields/catalog missing", seen)
	}
	if samples.Load() != 1 {
		t.Fatal("sample duplicated across tree/detail/completion", samples.Load())
	}
	d.InvalidateCompletionCache(ctx, cfg)
	if _, err = d.SchemaChildren(ctx, cfg, path, nil); err != nil {
		t.Fatal(err)
	}
	if samples.Load() != 2 {
		t.Fatal("refresh did not invalidate sample")
	}
}
