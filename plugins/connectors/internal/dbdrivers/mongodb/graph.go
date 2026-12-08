package mongodb

import (
	"context"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"sort"
	"strings"
	"sync"
)

func graphSamplePipeline(size int64) []bson.D {
	return []bson.D{
		{{Key: "$sample", Value: bson.D{{Key: "size", Value: size}}}},
		{{Key: "$project", Value: bson.D{{Key: "_id", Value: int32(0)}, {Key: "kv", Value: bson.D{{Key: "$objectToArray", Value: "$$ROOT"}}}}}},
		{{Key: "$unwind", Value: bson.D{{Key: "path", Value: "$kv"}, {Key: "includeArrayIndex", Value: "i"}}}},
		{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$kv.k"}, {Key: "t", Value: bson.D{{Key: "$addToSet", Value: bson.D{{Key: "$type", Value: "$kv.v"}}}}}, {Key: "p", Value: bson.D{{Key: "$min", Value: "$i"}}}}}},
		{{Key: "$sort", Value: bson.D{{Key: "p", Value: int32(1)}, {Key: "_id", Value: int32(1)}}}},
		{{Key: "$limit", Value: int64(maxDocColumns)}},
	}
}
func mongoTypeAliasLabel(alias string) string {
	switch alias {
	case "int":
		return "int32"
	case "long":
		return "int64"
	case "binData":
		return "binary"
	case "javascriptWithScope":
		return "javascript"
	case "missing":
		return "undefined"
	default:
		return alias
	}
}
func graphColumns(rows []bson.D) []model.GraphColumn {
	columns := []model.GraphColumn{}
	for _, row := range rows {
		raw, ok := docValue(row, "_id")
		name, isString := raw.(string)
		if !ok || !isString {
			continue
		}
		labels := map[string]bool{}
		raw, _ = docValue(row, "t")
		if types, ok := raw.(bson.A); ok {
			for _, kind := range types {
				if value, ok := kind.(string); ok {
					labels[mongoTypeAliasLabel(value)] = true
				}
			}
		}
		nullable := labels["null"] || labels["undefined"]
		delete(labels, "null")
		delete(labels, "undefined")
		if len(labels) == 0 && nullable {
			labels["null"] = true
		}
		names := make([]string, 0, len(labels))
		for label := range labels {
			names = append(names, label)
		}
		sort.Strings(names)
		columns = append(columns, model.GraphColumn{Name: name, DataType: strings.Join(names, "|"), Nullable: nullable && name != "_id", PrimaryKey: name == "_id"})
	}
	sort.SliceStable(columns, func(i, j int) bool { return columns[i].Name == "_id" && columns[j].Name != "_id" })
	return columns
}
func (d *Driver) SchemaGraphBulk(ctx context.Context, cfg model.Config, schema string, maxTables int) (*model.SchemaGraph, error) {
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) (*model.SchemaGraph, error) {
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return nil, err
		}
		defer release()
		db := client.Database(schema)
		names, err := db.ListCollectionNames(ctx, bson.D{})
		if err != nil {
			return nil, upstream(err)
		}
		sort.Strings(names)
		maxTables = max(0, maxTables)
		truncated := len(names) > maxTables
		if truncated {
			names = names[:maxTables]
		}
		tables := make([]model.GraphTable, len(names))
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for i, name := range names {
			wg.Add(1)
			go func(i int, name string) {
				defer wg.Done()
				columns := []model.GraphColumn{}
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				cursor, err := db.Collection(name).Aggregate(ctx, graphSamplePipeline(100), options.Aggregate().SetBatchSize(maxDocColumns))
				if err == nil {
					rows := []bson.D{}
					for cursor.Next(ctx) {
						var row bson.D
						if err = cursor.Decode(&row); err != nil {
							break
						}
						rows = append(rows, row)
					}
					if err == nil && cursor.Err() == nil {
						columns = graphColumns(rows)
					}
					_ = cursor.Close(ctx)
				}
				tables[i] = model.GraphTable{ID: model.ParseNodePath("db:"+schema).Child("coll", name).ID(), Schema: schema, Name: name, Kind: model.NodeCollection, Columns: columns}
			}(i, name)
		}
		wg.Wait()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return &model.SchemaGraph{Schema: schema, Tables: tables, Edges: []model.GraphEdge{}, Relationships: false, Truncated: truncated}, nil
	})
}
