package mongodb

import (
	"context"
	"go.mongodb.org/mongo-driver/v2/bson"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/completion"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"sort"
	"strings"
)

func nodeCollection(ctx model.CompletionContext) *string {
	if ctx.Node == nil {
		return nil
	}
	return model.ParseNodePath(*ctx.Node).Get("coll")
}
func resolveSQLCollection(ctx completion.SQLContext, node *string) *string {
	if ctx.Expect == completion.ExpectColumn && ctx.Qualifier != "" {
		for _, table := range ctx.Tables {
			if strings.EqualFold(table.Name, ctx.Qualifier) || table.Alias != nil && strings.EqualFold(*table.Alias, ctx.Qualifier) {
				name := table.Name
				return &name
			}
		}
	}
	if len(ctx.Tables) > 0 {
		name := ctx.Tables[0].Name
		return &name
	}
	return node
}
func (d *Driver) AssembleCompletion(snapshot *model.SchemaSnapshot, ctx model.CompletionContext) []model.CompletionItem {
	collections := []string{}
	if snapshot != nil {
		for _, object := range snapshot.Objects {
			collections = append(collections, object.Name)
		}
	}
	fieldsOf := func(name *string) []model.FieldSnap {
		if name == nil || snapshot == nil {
			return nil
		}
		if object := snapshot.Object(*name); object != nil {
			return object.Fields
		}
		return nil
	}
	if looksLikeSQL(completion.CurrentStatement(ctx.Prefix)) {
		sqlCtx := completion.AnalyzeSQL(ctx.Prefix, ctx.Suffix)
		var fields []model.FieldSnap
		if sqlCtx.Expect == completion.ExpectColumn {
			fields = fieldsOf(resolveSQLCollection(sqlCtx, nodeCollection(ctx)))
		}
		return completion.AssembleMongoSQL(sqlCtx, collections, fields, mongoSQLKeywords, mongoSQLFunctions)
	}
	mongoCtx := completion.AnalyzeMongo(ctx.Prefix)
	var fields []model.FieldSnap
	if mongoCtx.Expect == completion.MongoField {
		coll := mongoCtx.Collection
		if coll == nil {
			coll = nodeCollection(ctx)
		}
		fields = fieldsOf(coll)
	}
	return completion.AssembleMongo(mongoCtx, collections, fields, mongoOperators, mongoMethods)
}
func (d *Driver) Completion(ctx context.Context, cfg model.Config, req model.CompletionContext) (model.CompletionResponse, error) {
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) (model.CompletionResponse, error) {
		database := d.completionDatabase(ctx, cfg, req)
		collections := d.completionCollections(ctx, cfg, database)
		if looksLikeSQL(completion.CurrentStatement(req.Prefix)) {
			sqlCtx := completion.AnalyzeSQL(req.Prefix, req.Suffix)
			var fields []model.FieldSnap
			if sqlCtx.Expect == completion.ExpectColumn {
				if collection := resolveSQLCollection(sqlCtx, nodeCollection(req)); collection != nil && database != "" {
					fields = d.completionFields(ctx, cfg, database, *collection)
				}
			}
			return model.CompletionResponse{Items: completion.AssembleMongoSQL(sqlCtx, collections, fields, mongoSQLKeywords, mongoSQLFunctions)}, nil
		}
		mongoCtx := completion.AnalyzeMongo(req.Prefix)
		var fields []model.FieldSnap
		if mongoCtx.Expect == completion.MongoField {
			coll := mongoCtx.Collection
			if coll == nil {
				coll = nodeCollection(req)
			}
			if coll != nil && database != "" {
				fields = d.completionFields(ctx, cfg, database, *coll)
			}
		}
		return model.CompletionResponse{Items: completion.AssembleMongo(mongoCtx, collections, fields, mongoOperators, mongoMethods)}, nil
	})
}
func (d *Driver) completionDatabase(ctx context.Context, cfg model.Config, req model.CompletionContext) string {
	selected := req.Database
	if selected == nil {
		selected = cfg.Database
	}
	if selected == nil && req.Node != nil {
		selected = model.ParseNodePath(*req.Node).Get("db")
	}
	if selected != nil && strings.TrimSpace(*selected) != "" {
		return *selected
	}
	if database, hit := d.completions.GetFirstDB(cfg.CacheKey()); hit {
		if database != nil {
			return *database
		}
		return ""
	}
	var database *string
	if client, release, err := d.client(ctx, cfg); err == nil {
		names, err := client.ListDatabaseNames(ctx, bson.D{})
		release()
		if err == nil {
			sortDatabases(names)
			for _, name := range names {
				if systemRank(name) == 0 {
					value := name
					database = &value
					break
				}
			}
		}
	}
	d.completions.PutFirstDB(cfg.CacheKey(), database)
	if database == nil {
		return ""
	}
	return *database
}
func (d *Driver) completionCollections(ctx context.Context, cfg model.Config, database string) []string {
	if database == "" {
		return []string{}
	}
	snap, err := d.completions.SnapshotOrBuild(ctx, cfg.CacheKey(), database, func(ctx context.Context) (*model.SchemaSnapshot, error) {
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return nil, err
		}
		defer release()
		names, err := client.Database(database).ListCollectionNames(ctx, bson.D{})
		if err != nil {
			return nil, err
		}
		sort.Strings(names)
		databases, _ := client.ListDatabaseNames(ctx, bson.D{})
		snap := &model.SchemaSnapshot{Databases: databases, Objects: []model.ObjectSnap{}, Routines: []model.RoutineSnap{}}
		for _, name := range names {
			snap.Objects = append(snap.Objects, model.ObjectSnap{Name: name, Kind: model.ObjCollection, Fields: []model.FieldSnap{}})
		}
		return snap, nil
	})
	if err != nil || snap == nil {
		return []string{}
	}
	out := make([]string, 0, len(snap.Objects))
	for _, object := range snap.Objects {
		out = append(out, object.Name)
	}
	return out
}
func (d *Driver) completionFields(ctx context.Context, cfg model.Config, database, collection string) []model.FieldSnap {
	fields, _ := d.completions.FieldsOrBuild(ctx, cfg.CacheKey(), database, collection, func(ctx context.Context) ([]model.FieldSnap, error) {
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return nil, err
		}
		defer release()
		db := client.Database(database)
		order := []string{}
		ranks := map[string]model.Rank{}
		add := func(path string, rank model.Rank) {
			if old, ok := ranks[path]; ok {
				if rank < old {
					ranks[path] = rank
				}
			} else {
				order = append(order, path)
				ranks[path] = rank
			}
		}
		cursor, err := db.Collection(collection).Indexes().List(ctx)
		if err == nil {
			for cursor.Next(ctx) {
				var spec bson.D
				if cursor.Decode(&spec) != nil {
					break
				}
				raw, _ := docValue(spec, "name")
				name := asString(raw)
				raw, _ = docValue(spec, "unique")
				unique, _ := raw.(bool)
				rank := model.RankIndex
				if name == "_id_" {
					rank = model.RankPK
				} else if unique {
					rank = model.RankUnique
				}
				raw, _ = docValue(spec, "key")
				for _, key := range asDocument(raw) {
					parts := strings.Split(key.Key, ".")
					for i := 1; i < len(parts); i++ {
						add(strings.Join(parts[:i], "."), model.RankIndex)
					}
					add(key.Key, rank)
				}
			}
			_ = cursor.Close(context.Background())
		}
		types := map[string]string{}
		sample, err := d.collectionSample(ctx, cfg.CacheKey(), db, collection, false, nil)
		if err == nil {
			for _, field := range sample.Paths {
				if _, ok := types[field.Name]; !ok {
					types[field.Name] = field.Type
				}
				add(field.Name, model.RankPlain)
			}
		}
		fields := make([]model.FieldSnap, 0, len(order))
		for _, name := range order {
			var hint *string
			if value, ok := types[name]; ok {
				hint = &value
			}
			fields = append(fields, model.FieldSnap{Name: name, Type: hint, Rank: ranks[name]})
		}
		return fields, nil
	})
	return fields
}
