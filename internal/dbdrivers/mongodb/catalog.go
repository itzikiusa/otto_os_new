package mongodb

import (
	"context"
	"fmt"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"otto/internal/dbdrivers/model"
	"sort"
	"strings"
	"sync"
	"time"
)

var systemDBs = []string{"admin", "local", "config"}

func systemRank(name string) int {
	for i, n := range systemDBs {
		if name == n {
			return i + 1
		}
	}
	return 0
}
func sortDatabases(names []string) {
	sort.Slice(names, func(i, j int) bool {
		a, b := systemRank(names[i]), systemRank(names[j])
		if a != b {
			return a < b
		}
		return names[i] < names[j]
	})
}
func runDocument(ctx context.Context, db *mongo.Database, command bson.D) (bson.D, error) {
	var result bson.D
	err := db.RunCommand(ctx, command).Decode(&result)
	return result, err
}
func asDocument(value any) bson.D { v, _ := value.(bson.D); return v }
func asString(value any) string   { v, _ := value.(string); return v }
func numericI64(value any) *int64 {
	var n int64
	switch v := value.(type) {
	case int32:
		n = int64(v)
	case int64:
		n = v
	case float64:
		n = int64(v)
	default:
		return nil
	}
	return &n
}
func (d *Driver) SchemaRoot(ctx context.Context, cfg model.Config) ([]model.SchemaNode, error) {
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) ([]model.SchemaNode, error) {
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return nil, err
		}
		defer release()
		names, err := client.ListDatabaseNames(ctx, bson.D{})
		if err != nil {
			return nil, upstream(err)
		}
		sortDatabases(names)
		nodes := make([]model.SchemaNode, 0, len(names))
		for _, name := range names {
			nodes = append(nodes, model.NewSchemaNode("db:"+name, name, model.NodeDatabase).Expandable())
		}
		return nodes, nil
	})
}
func (d *Driver) SchemaChildren(ctx context.Context, cfg model.Config, parent model.NodePath, filter *string) ([]model.SchemaNode, error) {
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) ([]model.SchemaNode, error) {
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return nil, err
		}
		defer release()
		dbName := parent.Get("db")
		if dbName == nil {
			return nil, invalid("expected a db:<name> node")
		}
		db := client.Database(*dbName)
		matches := func(name string) bool {
			return filter == nil || strings.Contains(strings.ToLower(name), strings.ToLower(*filter))
		}
		nodes := []model.SchemaNode{}
		if collName := parent.Get("coll"); collName != nil {
			sample, err := d.collectionSample(ctx, cfg.CacheKey(), db, *collName, false, nil)
			if err != nil {
				return nil, upstream(err)
			}
			for _, field := range sample.TopLevel {
				if matches(field.Name) {
					nodes = append(nodes, model.NewSchemaNode(parent.Child("field", field.Name).ID(), field.Name, model.NodeField).WithDetail(field.Type))
				}
			}
			return nodes, nil
		}
		names, err := db.ListCollectionNames(ctx, bson.D{})
		if err != nil {
			return nil, upstream(err)
		}
		sort.Strings(names)
		for _, name := range names {
			if matches(name) {
				nodes = append(nodes, model.NewSchemaNode(parent.Child("coll", name).ID(), name, model.NodeCollection).Expandable())
			}
		}
		return nodes, nil
	})
}
func (d *Driver) SchemaChildrenWithCounts(ctx context.Context, cfg model.Config, parent model.NodePath, filter *string, counts bool) ([]model.SchemaNode, error) {
	nodes, err := d.SchemaChildren(ctx, cfg, parent, filter)
	if err != nil || !counts || parent.Get("coll") != nil {
		return nodes, err
	}
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) ([]model.SchemaNode, error) {
		dbName := parent.Get("db")
		if dbName == nil {
			return nodes, nil
		}
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return nil, err
		}
		defer release()
		for i := range nodes {
			n, e := client.Database(*dbName).Collection(nodes[i].Label).EstimatedDocumentCount(ctx)
			if e == nil {
				nodes[i] = nodes[i].WithDetail(model.CompactCount(n))
			}
		}
		return nodes, nil
	})
}

// SchemaNodeCounts narrows EstimatedDocumentCount strictly to the requested
// labels (capped at 64, matching Rust schema_node_counts_impl), avoiding a full
// listCollections scan and avoiding counts for unrequested sibling collections.
func (d *Driver) SchemaNodeCounts(ctx context.Context, cfg model.Config, parent model.NodePath, labels []string) ([]model.SchemaCountEntry, error) {
	out := []model.SchemaCountEntry{}
	if len(labels) == 0 || parent.Get("coll") != nil {
		return out, nil
	}
	dbName := parent.Get("db")
	if dbName == nil {
		return out, nil
	}
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) ([]model.SchemaCountEntry, error) {
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return nil, err
		}
		defer release()
		limit := min(len(labels), 64)
		seen := make(map[string]struct{}, limit)
		for _, label := range labels[:limit] {
			if label == "" {
				continue
			}
			if _, dup := seen[label]; dup {
				continue
			}
			seen[label] = struct{}{}
			n, e := client.Database(*dbName).Collection(label).EstimatedDocumentCount(ctx)
			if e == nil {
				out = append(out, model.SchemaCountEntry{Label: label, Detail: model.CompactCount(n)})
			}
		}
		return out, nil
	})
}
func (d *Driver) SearchObjects(ctx context.Context, cfg model.Config, req model.ObjectSearchReq) (model.ObjectSearchResult, error) {
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) (model.ObjectSearchResult, error) {
		result := model.ObjectSearchResult{Hits: []model.ObjectHit{}, Supported: true}
		if !req.Wants("collection") {
			return result, nil
		}
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return result, err
		}
		defer release()
		databases := []string{}
		if req.AllSchemas() {
			databases, err = client.ListDatabaseNames(ctx, bson.D{})
			if err != nil {
				return result, upstream(err)
			}
			sort.Strings(databases)
		} else if req.Schema != nil {
			databases = append(databases, *req.Schema)
		}
		needle := strings.ToLower(req.Q)
		for _, dbName := range databases {
			if result.Truncated {
				break
			}
			result.Scanned++
			names, err := client.Database(dbName).ListCollectionNames(ctx, bson.D{})
			if err != nil {
				continue
			}
			sort.Strings(names)
			for _, name := range names {
				if !strings.Contains(strings.ToLower(name), needle) {
					continue
				}
				if uint64(len(result.Hits)) == req.Capped() {
					result.Truncated = true
					break
				}
				result.Hits = append(result.Hits, model.ObjectHit{Schema: dbName, Name: name, Kind: model.NodeCollection, Path: "db:" + dbName + "/coll:" + name})
			}
		}
		return result, nil
	})
}
func (d *Driver) collectionSample(ctx context.Context, key string, db *mongo.Database, collection string, avgKnown bool, avg *int64) (collectionSample, error) {
	out, err := d.samples.GetOrBuild(ctx, sampleKey{key, db.Name(), collection}, func(ctx context.Context) (sampleOutcome, time.Duration, error) {
		if !avgKnown {
			if stats, e := runDocument(ctx, db, bson.D{{Key: "collStats", Value: collection}, {Key: "scale", Value: int32(1)}}); e == nil {
				v, _ := docValue(stats, "avgObjSize")
				avg = numericI64(v)
			}
		}
		size := structureSampleSize(avg)
		cursor, e := db.Collection(collection).Aggregate(ctx, []bson.D{{{Key: "$sample", Value: bson.D{{Key: "size", Value: size}}}}})
		if e != nil {
			return sampleOutcome{failure: e.Error()}, 3 * time.Second, nil
		}
		defer cursor.Close(context.Background())
		acc := newSampleAccumulator()
		for cursor.Next(ctx) {
			var doc bson.D
			if cursor.Decode(&doc) == nil {
				acc.add(doc)
			}
		}
		return sampleOutcome{sample: acc.finish()}, 120 * time.Second, nil
	})
	if err != nil {
		return collectionSample{}, err
	}
	if out.failure != "" {
		return collectionSample{}, fmt.Errorf("%s", out.failure)
	}
	return out.sample, nil
}
func (d *Driver) ObjectDetail(ctx context.Context, cfg model.Config, path model.NodePath) (model.ObjectDetail, error) {
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) (model.ObjectDetail, error) {
		dbName, collName := path.Get("db"), path.Get("coll")
		if dbName == nil {
			return model.ObjectDetail{}, invalid("expected a db:<name> node")
		}
		if collName == nil {
			return model.ObjectDetail{}, invalid("object_detail expects a collection node")
		}
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return model.ObjectDetail{}, err
		}
		defer release()
		db := client.Database(*dbName)
		detail := model.NewObjectDetail(*collName, model.NodeCollection)
		var indexes, stats, validatorReply bson.D
		var indexErr, statsErr error
		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			indexes, indexErr = runDocument(ctx, db, bson.D{{Key: "listIndexes", Value: *collName}, {Key: "cursor", Value: bson.D{{Key: "batchSize", Value: int32(1000)}}}})
		}()
		go func() {
			defer wg.Done()
			stats, statsErr = runDocument(ctx, db, bson.D{{Key: "collStats", Value: *collName}, {Key: "scale", Value: int32(1)}})
		}()
		go func() {
			defer wg.Done()
			validatorReply, _ = runDocument(ctx, db, bson.D{{Key: "listCollections", Value: int32(1)}, {Key: "filter", Value: bson.D{{Key: "name", Value: *collName}}}})
		}()
		wg.Wait()
		if indexErr == nil {
			for _, spec := range firstBatch(indexes) {
				raw, _ := docValue(spec, "key")
				keys := asDocument(raw)
				raw, _ = docValue(spec, "name")
				name, ok := raw.(string)
				columns := make([]string, 0, len(keys))
				for _, key := range keys {
					columns = append(columns, key.Key)
				}
				if !ok {
					name = strings.Join(columns, "_")
				}
				raw, _ = docValue(spec, "unique")
				unique, _ := raw.(bool)
				detail.Indexes = append(detail.Indexes, model.IndexDef{Name: name, Columns: columns, Unique: unique, Definition: bsonToJSONPlain(spec)})
			}
		}
		extra := map[string]any{}
		var avg *int64
		if statsErr == nil {
			summary := map[string]any{}
			for _, key := range []string{"count", "size", "storageSize", "avgObjSize", "nindexes", "totalIndexSize", "totalSize"} {
				if value, ok := docValue(stats, key); ok {
					summary[key] = bsonToJSONPlain(value)
				}
			}
			value, _ := docValue(stats, "avgObjSize")
			avg = numericI64(value)
			value, _ = docValue(stats, "count")
			detail.RowCount = numericI64(value)
			if len(summary) > 0 {
				extra["stats"] = summary
			}
		}
		sample, _ := d.collectionSample(ctx, cfg.CacheKey(), db, *collName, true, avg)
		fields := map[string]any{}
		for _, field := range sample.TopLevel {
			fields[field.Name] = field.Type
		}
		extra["sampled_fields"] = fields
		if len(sample.Paths) > 0 {
			paths := []string{}
			types := map[string]any{}
			for _, field := range sample.Paths {
				paths = append(paths, field.Name)
				types[field.Name] = field.Type
			}
			extra["sampled_path_types"] = types
			extra["sampled_paths"] = paths
		}
		if sample.FirstDoc != nil {
			extra["sample"] = bsonToJSONPlain(sample.FirstDoc)
		}
		if batch := firstBatch(validatorReply); len(batch) > 0 {
			raw, _ := docValue(batch[0], "options")
			if validator, ok := docValue(asDocument(raw), "validator"); ok {
				extra["validator"] = bsonToJSONPlain(validator)
			}
		}
		detail.Extra = extra
		return detail, nil
	})
}
