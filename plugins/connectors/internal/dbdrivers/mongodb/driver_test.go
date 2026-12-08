package mongodb

import (
	"context"
	"encoding/json"
	"go.mongodb.org/mongo-driver/v2/bson"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Pending RED execution until the coordinator's bounded-cache wrapper is ready.
func TestDriverNativeCatalogOrderingAndSelectedDatabase(t *testing.T) {
	f := startMongoWire(t, false)
	f.mu.Lock()
	f.reply = func(command bson.D) bson.D {
		switch command[0].Key {
		case "listDatabases":
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "databases", Value: bson.A{bson.D{{Key: "name", Value: "config"}}, bson.D{{Key: "name", Value: "zebra"}}, bson.D{{Key: "name", Value: "admin"}}, bson.D{{Key: "name", Value: "alpha"}}, bson.D{{Key: "name", Value: "local"}}}}}
		case "listCollections":
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "chosen.$cmd.listCollections"}, {Key: "firstBatch", Value: bson.A{bson.D{{Key: "name", Value: "Zulu"}, {Key: "type", Value: "collection"}}, bson.D{{Key: "name", Value: "apple"}, {Key: "type", Value: "collection"}}}}}}}
		case "count":
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "n", Value: int64(1234)}}
		default:
			return bson.D{{Key: "ok", Value: 1.0}}
		}
	}
	f.mu.Unlock()
	d := New()
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Database: stringPtr("profile"), Params: map[string]json.RawMessage{}})
	defer d.Close(context.Background(), cfg.CacheKey())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	roots, err := d.SchemaRoot(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	labels := []string{}
	for _, n := range roots {
		labels = append(labels, n.Label)
		if !n.HasChildren || n.Kind != model.NodeDatabase {
			t.Fatal(n)
		}
	}
	if !reflect.DeepEqual(labels, []string{"alpha", "zebra", "admin", "local", "config"}) {
		t.Fatal(labels)
	}
	path := model.ParseNodePath("db:chosen")
	nodes, err := d.SchemaChildren(ctx, cfg, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 2 || nodes[0].ID != "db:chosen/coll:Zulu" || nodes[1].Label != "apple" {
		t.Fatal(nodes)
	}
	filter := "APP"
	nodes, err = d.SchemaChildren(ctx, cfg, path, &filter)
	if err != nil || len(nodes) != 1 || nodes[0].Label != "apple" {
		t.Fatal(nodes, err)
	}
	if _, err = d.SchemaChildren(ctx, cfg, model.ParseNodePath("coll:missing-db"), nil); err == nil || !strings.Contains(err.Error(), "expected a db:<name> node") {
		t.Fatal(err)
	}
	retired := model.NewLifecycle()
	retired.Retire()
	cfg.Lifecycle = retired
	if _, err = d.Test(ctx, cfg); err == nil {
		t.Fatal("retired lifecycle admitted native test")
	}
}

func TestDriverFacadeCapabilitiesAndNoFakeNativeGrantProof(t *testing.T) {
	d := New()
	cap := d.Capabilities()
	if d.Engine() != model.Mongodb || cap.Engine != model.Mongodb || cap.SQL || cap.Joins || cap.Transactions || !cap.MultiStatement || !cap.Cancel || !cap.Explain || cap.DefaultPort != 27017 || cap.QueryLanguage != "mongo" || !reflect.DeepEqual(cap.SchemaLevels, []string{"Database", "Collection", "Field"}) {
		t.Fatal(cap)
	}
	if _, err := d.NativeGrants(context.Background(), model.Config{}); err == nil || !strings.Contains(err.Error(), "native_scope_required") {
		t.Fatal("unsupported grants cannot claim success", err)
	}
}
