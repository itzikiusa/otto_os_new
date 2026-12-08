package mongodb

import (
	"bytes"
	"context"
	"encoding/json"
	"go.mongodb.org/mongo-driver/v2/bson"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeImportBatchingAndSparseTypedRows(t *testing.T) {
	f := startMongoWire(t, false)
	var calls, rows atomic.Int32
	f.mu.Lock()
	f.reply = func(c bson.D) bson.D {
		if c[0].Key == "insert" {
			calls.Add(1)
			raw, _ := docValue(c, "documents")
			docs := raw.(bson.A)
			rows.Add(int32(len(docs)))
			for _, raw := range docs {
				doc := raw.(bson.D)
				if _, exists := docValue(doc, "missing"); !exists {
					t.Error("missing cells not written as null")
				}
			}
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "n", Value: int32(len(docs))}}
		}
		return bson.D{{Key: "ok", Value: 1.0}}
	}
	f.mu.Unlock()
	d := New()
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Params: map[string]json.RawMessage{}})
	defer d.Close(context.Background(), cfg.CacheKey())
	node := "chosen"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	n, batches, err := d.ImportRows(ctx, cfg, "c", []string{"n", "missing"}, [][]any{{json.Number("1")}, {json.Number("2")}, {json.Number("3")}, {json.Number("4")}, {json.Number("5")}}, 2, &node)
	if err != nil || n != 5 || batches != 3 || calls.Load() != 3 || rows.Load() != 5 {
		t.Fatal(n, batches, err, calls.Load(), rows.Load())
	}
}
func TestNativeStreamingExportPreservesSparseEJSONAndLateErrors(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(strings.TrimSpace(strings.Repeat("late", map[bool]int{true: 1, false: 0}[late])), func(t *testing.T) {
			f := startMongoWire(t, false)
			f.mu.Lock()
			f.reply = func(c bson.D) bson.D {
				switch c[0].Key {
				case "find":
					if _, exists := docValue(c, "limit"); exists {
						t.Error("stream export inherited interactive row cap")
					}
					id := int64(0)
					if late {
						id = 44
					}
					return bson.D{{Key: "ok", Value: 1.0}, {Key: "cursor", Value: bson.D{{Key: "id", Value: id}, {Key: "ns", Value: "chosen.c"}, {Key: "firstBatch", Value: bson.A{bson.D{{Key: "_id", Value: int64(9007199254740993)}, {Key: "first", Value: true}}, bson.D{{Key: "_id", Value: "second"}, {Key: "sparse", Value: "kept"}}}}}}}
				case "getMore":
					return bson.D{{Key: "ok", Value: 0.0}, {Key: "code", Value: int32(2)}, {Key: "errmsg", Value: "late fixture failure"}}
				default:
					return bson.D{{Key: "ok", Value: 1.0}}
				}
			}
			f.mu.Unlock()
			d := New()
			cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Params: map[string]json.RawMessage{}})
			defer d.Close(context.Background(), cfg.CacheKey())
			var output bytes.Buffer
			node := "chosen"
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			counts, err := d.ExportToWriter(ctx, cfg, "db.c.find({})", &node, model.NDJSON, nil, exporter.NewDirectWriter(&output))
			if late {
				if err == nil || !strings.Contains(err.Error(), "late fixture failure") || output.Len() == 0 {
					t.Fatal("late failure lost partial rows", err, output.String())
				}
			} else if err != nil || counts.Rows != 2 || !strings.Contains(output.String(), `"$numberLong":"9007199254740993"`) || !strings.Contains(output.String(), `"sparse":"kept"`) {
				t.Fatal(counts, err, output.String())
			}
		})
	}
}
func TestNativeQueryPlanUsesExplainAndNeverExecutesFind(t *testing.T) {
	f := startMongoWire(t, false)
	var explains atomic.Int32
	f.mu.Lock()
	f.reply = func(c bson.D) bson.D {
		if c[0].Key == "find" {
			t.Error("plan executed find")
		}
		if c[0].Key == "explain" {
			explains.Add(1)
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: bson.D{{Key: "stage", Value: "COLLSCAN"}}}}}}
		}
		return bson.D{{Key: "ok", Value: 1.0}}
	}
	f.mu.Unlock()
	d := New()
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Params: map[string]json.RawMessage{}})
	defer d.Close(context.Background(), cfg.CacheKey())
	node := "chosen"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	plan, err := d.QueryPlan(ctx, cfg, "db.c.find({})", &node)
	if err != nil || explains.Load() != 1 || plan.Engine != "mongodb" || plan.Root.Op != "COLLSCAN" {
		t.Fatal(plan, err, explains.Load())
	}
}

func TestNativeBulkGraphUsesServerProjectedSamples(t *testing.T) {
	f := startMongoWire(t, false)
	var samples atomic.Int32
	f.mu.Lock()
	f.reply = func(command bson.D) bson.D {
		if command[0].Key == "listCollections" {
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "chosen.$cmd.listCollections"}, {Key: "firstBatch", Value: bson.A{bson.D{{Key: "name", Value: "z"}}, bson.D{{Key: "name", Value: "a"}}, bson.D{{Key: "name", Value: "b"}}}}}}}
		}
		if command[0].Key == "aggregate" {
			samples.Add(1)
			raw, _ := docValue(command, "pipeline")
			pipeline := raw.(bson.A)
			if len(pipeline) != 6 || pipeline[1].(bson.D)[0].Key != "$project" {
				t.Error("whole documents sampled instead of server field/type projection")
			}
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "chosen.a"}, {Key: "firstBatch", Value: bson.A{bson.D{{Key: "_id", Value: "value"}, {Key: "t", Value: bson.A{"string", "null", "int"}}}, bson.D{{Key: "_id", Value: "_id"}, {Key: "t", Value: bson.A{"objectId", "null"}}}}}}}}
		}
		return bson.D{{Key: "ok", Value: 1.0}}
	}
	f.mu.Unlock()
	d := New()
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, Params: map[string]json.RawMessage{}})
	defer d.Close(context.Background(), cfg.CacheKey())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	graph, err := d.SchemaGraphBulk(ctx, cfg, "chosen", 2)
	if err != nil || graph == nil {
		t.Fatal(graph, err)
	}
	if len(graph.Tables) != 2 || graph.Tables[0].Name != "a" || graph.Tables[1].Name != "b" || !graph.Truncated || graph.Relationships || len(graph.Edges) != 0 || samples.Load() != 2 {
		t.Fatal(graph, samples.Load())
	}
	columns := graph.Tables[0].Columns
	if len(columns) != 2 || columns[0].Name != "_id" || !columns[0].PrimaryKey || columns[0].Nullable || columns[1].DataType != "int32|string" || !columns[1].Nullable {
		t.Fatal(columns)
	}
}
