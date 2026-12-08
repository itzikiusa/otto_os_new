package mongodb

import (
	"context"
	"encoding/json"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
	"testing"
	"time"
)

func uintPtr(v uint64) *uint64 { return &v }
func TestNativeFindCommandsEnforcePageProbeAndMixedTypeCursor(t *testing.T) {
	f := startMongoWire(t, false)
	f.mu.Lock()
	f.reply = func(command bson.D) bson.D {
		if command[0].Key == "find" {
			return bson.D{{Key: "ok", Value: float64(1)}, {Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "fixture.c"}, {Key: "firstBatch", Value: bson.A{bson.D{{Key: "_id", Value: "a"}}, bson.D{{Key: "_id", Value: "b"}}, bson.D{{Key: "_id", Value: bson.NewObjectID()}}}}}}}
		}
		return bson.D{{Key: "ok", Value: float64(1)}}
	}
	f.mu.Unlock()
	opts, err := clientOptions(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Params: map[string]json.RawMessage{}})
	if err != nil {
		t.Fatal(err)
	}
	client, err := mongo.Connect(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	p, err := parseCommand(`db.c.find({active:true})`)
	if err != nil {
		t.Fatal(err)
	}
	req := model.QueryRequest{MaxRows: uintPtr(2), Offset: uintPtr(500), Cursor: "previous", TimeoutMS: uintPtr(123)}
	result, err := executeNative(ctx, client.Database("fixture"), p, req, "otto:fixture-server-owned")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Rows) != 2 || !result.Truncated || result.AutoLimited == nil || *result.AutoLimited != 2 || result.NextCursor == nil || *result.NextCursor != "b" {
		t.Fatal(result)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var command bson.D
	for _, c := range f.commands {
		if c[0].Key == "find" {
			command = c
		}
	}
	for key, want := range map[string]any{"limit": int64(3), "maxTimeMS": int64(123), "comment": "otto:fixture-server-owned"} {
		got, _ := docValue(command, key)
		if got != want {
			t.Fatalf("%s got %#v want %#v", key, got, want)
		}
	}
	if _, exists := docValue(command, "skip"); exists {
		t.Fatal("offset applied after keyset cursor")
	}
	sort, _ := docValue(command, "sort")
	if jsonText(t, bsonToJSONTyped(sort)) != `{"_id":1}` {
		t.Fatal(sort)
	}
	filter, _ := docValue(command, "filter")
	if !strings.Contains(jsonText(t, bsonToJSONTyped(filter)), `"objectId"`) {
		t.Fatal("cross type bracket lost")
	}
}
func TestNativeReadOnlyRefusesWriteBeforeAnyWireCommand(t *testing.T) {
	p, err := parseCommand(`db.c.deleteMany({})`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = executeNative(context.Background(), nil, p, model.QueryRequest{ReadOnly: true}, "")
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatal(err)
	}
}
