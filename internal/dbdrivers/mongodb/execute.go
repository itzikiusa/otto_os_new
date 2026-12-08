package mongodb

import (
	"context"
	"errors"
	"fmt"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"math"
	"otto/internal/dbdrivers/model"
	"strings"
	"time"
)

func commandInt(value any) (uint64, bool) {
	switch v := value.(type) {
	case int32:
		if v >= 0 {
			return uint64(v), true
		}
	case int64:
		if v >= 0 {
			return uint64(v), true
		}
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && math.Trunc(v) == v && v < float64(math.MaxUint64) {
			return uint64(v), true
		}
	}
	return 0, false
}
func writeResult(n uint64, message string, started time.Time) model.QueryResult {
	result := model.MessageResult(message)
	result.RowsAffected = &n
	result.Stats.DurationMS = uint64(time.Since(started) / time.Millisecond)
	return result
}
func parsedReadOnly(p parsedCommand) bool {
	switch p.Op {
	case "find", "count", "countDocuments", "distinct", "getIndexes":
		return true
	case "aggregate":
		for _, stage := range p.Pipeline {
			for _, field := range stage {
				if field.Key == "$out" || field.Key == "$merge" {
					return false
				}
			}
		}
		return true
	}
	return false
}
func collectCursor(ctx context.Context, cursor *mongo.Cursor, maxRows uint64, started time.Time) (model.QueryResult, error) {
	defer cursor.Close(context.Background())
	docs := []bson.D{}
	budget := model.DefaultByteBudget()
	truncated := false
	byteTruncated := false
	for cursor.Next(ctx) {
		var doc bson.D
		if err := cursor.Decode(&doc); err != nil {
			return model.QueryResult{}, err
		}
		if uint64(len(docs)) >= maxRows {
			truncated = true
			break
		}
		if !budget.Charge(approxDocLen(doc)) && len(docs) > 0 {
			truncated = true
			byteTruncated = true
			break
		}
		docs = append(docs, doc)
	}
	if err := cursor.Err(); err != nil {
		return model.QueryResult{}, err
	}
	result := docsToResult(docs, truncated, started)
	if byteTruncated && result.TruncatedReason == nil {
		reason := model.TruncatedBytes
		result.TruncatedReason = &reason
	}
	return result, nil
}
func executeNative(ctx context.Context, db *mongo.Database, p parsedCommand, req model.QueryRequest, comment string) (output model.QueryResult, outputErr error) {
	if req.ReadOnly && !parsedReadOnly(p) {
		return model.QueryResult{}, fmt.Errorf("read-only execution refuses MongoDB writes")
	}
	started := time.Now()
	maxRows := uint64(50)
	if req.MaxRows != nil {
		maxRows = *req.MaxRows
	}
	var maxTime int64
	if req.TimeoutMS != nil && *req.TimeoutMS > 0 {
		maxTime = int64(min(*req.TimeoutMS, uint64(math.MaxInt64)))
	}
	readOptions := func(command bson.D) bson.D {
		if maxTime > 0 {
			command = append(command, bson.E{Key: "maxTimeMS", Value: maxTime})
		}
		if comment != "" {
			command = append(command, bson.E{Key: "comment", Value: comment})
		}
		return command
	}
	filter := p.Filter
	if filter == nil {
		filter = bson.D{}
	}
	if p.Explain || req.Explain {
		inner, err := explainInner(p)
		if err != nil {
			return model.QueryResult{}, err
		}
		var reply bson.D
		err = db.RunCommand(ctx, readOptions(bson.D{{Key: "explain", Value: inner}, {Key: "verbosity", Value: "queryPlanner"}})).Decode(&reply)
		if err != nil {
			return model.QueryResult{}, err
		}
		result := model.EmptyResult()
		result.Columns = []model.Column{model.TypedColumn("queryPlan", "json")}
		result.Rows = [][]any{{bsonToJSONPlain(reply)}}
		result.Stats = model.QueryStats{DurationMS: uint64(time.Since(started) / time.Millisecond), RowCount: 1}
		message := "Query plan (explain · queryPlanner)"
		result.Message = &message
		return result, nil
	}
	switch p.Op {
	case "find":
		keyFilter, keySort, eligible, err := keysetFilter(p.Filter, p.Sort, p.Limit != nil, req.Cursor)
		if err != nil {
			return model.QueryResult{}, err
		}
		sort := p.Sort
		if eligible {
			filter = keyFilter
			sort = keySort
		}
		limit := int64(min(maxRows, uint64(math.MaxInt64)))
		if p.Limit != nil {
			limit = min(limit, *p.Limit)
		}
		probe := p.Limit == nil || *p.Limit > int64(min(maxRows, uint64(math.MaxInt64)))
		serverLimit := limit
		if probe && serverLimit < math.MaxInt64 {
			serverLimit++
		}
		command := bson.D{{Key: "find", Value: p.Collection}, {Key: "filter", Value: filter}}
		if p.Projection != nil {
			command = append(command, bson.E{Key: "projection", Value: p.Projection})
		}
		if sort != nil {
			command = append(command, bson.E{Key: "sort", Value: sort})
		}
		command = append(command, bson.E{Key: "limit", Value: serverLimit})
		if req.Offset != nil && *req.Offset > 0 && p.Limit == nil && !(eligible && req.Cursor != nil) {
			command = append(command, bson.E{Key: "skip", Value: int64(min(*req.Offset, uint64(math.MaxInt64)))})
		}
		cursor, err := db.RunCommandCursor(ctx, readOptions(command))
		if err != nil {
			return model.QueryResult{}, err
		}
		result, err := collectCursor(ctx, cursor, uint64(limit), started)
		if err != nil {
			return result, err
		}
		if p.Limit == nil {
			result.AutoLimited = &maxRows
		}
		if eligible && result.Truncated {
			for i, col := range result.Columns {
				if col.Name == "_id" && len(result.Rows) > 0 {
					row := result.Rows[len(result.Rows)-1]
					if i < len(row) && row[i] != nil {
						value := row[i]
						result.NextCursor = &value
					}
					break
				}
			}
		}
		return result, nil
	case "aggregate":
		pipeline := boundPipeline(p.Pipeline, maxRows)
		batchSize := uint32(min(maxRows+min(uint64(1), math.MaxUint64-maxRows), uint64(math.MaxUint32)))
		command := bson.D{{Key: "aggregate", Value: p.Collection}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{{Key: "batchSize", Value: int64(batchSize)}}}}
		cursor, err := db.RunCommandCursor(ctx, readOptions(command))
		if err != nil {
			return model.QueryResult{}, err
		}
		return collectCursor(ctx, cursor, maxRows, started)
	case "distinct":
		command := readOptions(bson.D{{Key: "distinct", Value: p.Collection}, {Key: "key", Value: p.DistinctField}, {Key: "query", Value: filter}})
		var reply bson.D
		if err := db.RunCommand(ctx, command).Decode(&reply); err != nil {
			return model.QueryResult{}, err
		}
		raw, _ := docValue(reply, "values")
		values, _ := raw.(bson.A)
		return distinctToResult([]any(values), maxRows, started), nil
	case "count", "countDocuments":
		var n uint64
		if p.Op == "count" {
			command := bson.D{{Key: "count", Value: p.Collection}}
			if p.Filter != nil {
				command = append(command, bson.E{Key: "query", Value: p.Filter})
			}
			var reply bson.D
			if err := db.RunCommand(ctx, readOptions(command)).Decode(&reply); err != nil {
				return model.QueryResult{}, err
			}
			raw, _ := docValue(reply, "n")
			var ok bool
			n, ok = commandInt(raw)
			if !ok {
				return model.QueryResult{}, fmt.Errorf("Mongo count returned an invalid nonnegative integer n")
			}
		} else {
			pipeline := []bson.D{{{Key: "$match", Value: filter}}, {{Key: "$group", Value: bson.D{{Key: "_id", Value: int32(1)}, {Key: "n", Value: bson.D{{Key: "$sum", Value: int32(1)}}}}}}}
			cursor, err := db.RunCommandCursor(ctx, readOptions(bson.D{{Key: "aggregate", Value: p.Collection}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{}}}))
			if err != nil {
				return model.QueryResult{}, err
			}
			defer cursor.Close(context.Background())
			if cursor.Next(ctx) {
				var row bson.D
				if err = cursor.Decode(&row); err != nil {
					return model.QueryResult{}, err
				}
				raw, _ := docValue(row, "n")
				n, _ = commandInt(raw)
			}
			if err = cursor.Err(); err != nil {
				return model.QueryResult{}, err
			}
		}
		result := model.EmptyResult()
		result.Columns = []model.Column{model.TypedColumn("count", "int")}
		result.Rows = [][]any{{model.U64ToJSON(n)}}
		message := fmt.Sprint(n)
		result.Message = &message
		result.Stats = model.QueryStats{DurationMS: uint64(time.Since(started) / time.Millisecond), RowCount: 1}
		return result, nil
	case "getIndexes":
		var reply bson.D
		if err := db.RunCommand(ctx, bson.D{{Key: "listIndexes", Value: p.Collection}, {Key: "cursor", Value: bson.D{{Key: "batchSize", Value: int32(1000)}}}}).Decode(&reply); err != nil {
			return model.QueryResult{}, err
		}
		return docsToResult(firstBatch(reply), false, started), nil
	}
	writeCtx := ctx
	var cancel context.CancelFunc
	if maxTime > 0 {
		writeCtx, cancel = context.WithTimeout(ctx, time.Duration(min(uint64(maxTime), uint64(math.MaxInt64/int64(time.Millisecond))))*time.Millisecond)
		defer cancel()
		defer func() {
			// The driver exposes transport failures as Code0 CommandError with
			// no raw reply, so ServerError alone does not prove a server answer.
			// Preserve actual reply codes (including write concern errors) or
			// valid raw response BSON before classifying a client deadline race.
			serverReply := false
			var serverErr mongo.ServerError
			if errors.As(outputErr, &serverErr) {
				for _, code := range serverErr.ErrorCodes() {
					if code != 0 {
						serverReply = true
						break
					}
				}
			}
			var commandErr mongo.CommandError
			if errors.As(outputErr, &commandErr) && len(commandErr.Raw) > 0 && commandErr.Raw.Validate() == nil {
				serverReply = true
			}
			if !serverReply && (writeCtx.Err() == context.DeadlineExceeded || errors.Is(outputErr, context.DeadlineExceeded)) && ctx.Err() == nil {
				output = model.QueryResult{}
				outputErr = fmt.Errorf("mongodb: write timed out after %dms (client-side — the server may still complete it)", maxTime)
			}
		}()
	}
	coll := db.Collection(p.Collection)
	switch p.Op {
	case "updateOne", "updateMany", "replaceOne":
		if p.Update == nil {
			if p.Op == "replaceOne" {
				return model.QueryResult{}, fmt.Errorf("replaceOne requires a replacement document")
			}
			return model.QueryResult{}, fmt.Errorf("update requires an update document")
		}
		var res *mongo.UpdateResult
		var err error
		if p.Op == "updateOne" {
			res, err = coll.UpdateOne(writeCtx, filter, p.Update)
		} else if p.Op == "updateMany" {
			res, err = coll.UpdateMany(writeCtx, filter, p.Update)
		} else {
			res, err = coll.ReplaceOne(writeCtx, filter, p.Update)
		}
		if err != nil {
			return model.QueryResult{}, err
		}
		return writeResult(uint64(res.ModifiedCount), fmt.Sprintf("matched %d, modified %d", res.MatchedCount, res.ModifiedCount), started), nil
	case "insertOne", "insertMany":
		if len(p.Documents) == 0 {
			return model.QueryResult{}, fmt.Errorf("insert requires at least one document")
		}
		n := uint64(len(p.Documents))
		if p.Op == "insertOne" {
			if _, err := coll.InsertOne(writeCtx, p.Documents[0]); err != nil {
				return model.QueryResult{}, err
			}
			n = 1
		} else {
			if _, err := coll.InsertMany(writeCtx, p.Documents); err != nil {
				return model.QueryResult{}, err
			}
		}
		return writeResult(n, fmt.Sprintf("inserted %d", n), started), nil
	case "deleteOne", "deleteMany":
		var res *mongo.DeleteResult
		var err error
		if p.Op == "deleteOne" {
			res, err = coll.DeleteOne(writeCtx, filter)
		} else {
			res, err = coll.DeleteMany(writeCtx, filter)
		}
		if err != nil {
			return model.QueryResult{}, err
		}
		return writeResult(uint64(res.DeletedCount), fmt.Sprintf("deleted %d", res.DeletedCount), started), nil
	case "createIndex":
		if p.IndexKeys == nil {
			return model.QueryResult{}, fmt.Errorf("createIndex requires a key spec")
		}
		name := indexNameFor(p.IndexKeys)
		spec := bson.D{{Key: "key", Value: p.IndexKeys}, {Key: "name", Value: name}}
		for _, entry := range p.IndexOptions {
			found := false
			for i := range spec {
				if spec[i].Key == entry.Key {
					spec[i].Value = entry.Value
					found = true
					break
				}
			}
			if !found {
				spec = append(spec, entry)
			}
		}
		if err := db.RunCommand(writeCtx, bson.D{{Key: "createIndexes", Value: p.Collection}, {Key: "indexes", Value: bson.A{spec}}}).Err(); err != nil {
			return model.QueryResult{}, err
		}
		return writeResult(1, "created index "+name, started), nil
	case "dropIndex":
		if p.IndexName == nil {
			return model.QueryResult{}, fmt.Errorf("dropIndex requires an index name")
		}
		if err := db.RunCommand(writeCtx, bson.D{{Key: "dropIndexes", Value: p.Collection}, {Key: "index", Value: *p.IndexName}}).Err(); err != nil {
			return model.QueryResult{}, err
		}
		return writeResult(1, "dropped index "+*p.IndexName, started), nil
	default:
		return model.QueryResult{}, fmt.Errorf("unsupported Mongo operation '%s'", p.Op)
	}
}
func firstBatch(reply bson.D) []bson.D {
	cursor, _ := docValue(reply, "cursor")
	doc, ok := cursor.(bson.D)
	if !ok {
		return nil
	}
	raw, _ := docValue(doc, "firstBatch")
	array, _ := raw.(bson.A)
	result := make([]bson.D, 0, len(array))
	for _, v := range array {
		if item, ok := v.(bson.D); ok {
			result = append(result, item)
		}
	}
	return result
}
func explainInner(p parsedCommand) (bson.D, error) {
	switch p.Op {
	case "find":
		command := bson.D{{Key: "find", Value: p.Collection}}
		for _, pair := range []struct {
			key   string
			value bson.D
		}{{"filter", p.Filter}, {"projection", p.Projection}, {"sort", p.Sort}} {
			if pair.value != nil {
				command = append(command, bson.E{Key: pair.key, Value: pair.value})
			}
		}
		if p.Limit != nil {
			command = append(command, bson.E{Key: "limit", Value: *p.Limit})
		}
		return command, nil
	case "aggregate":
		pipeline := p.Pipeline
		if pipeline == nil {
			pipeline = []bson.D{}
		}
		return bson.D{{Key: "aggregate", Value: p.Collection}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{}}}, nil
	default:
		return nil, fmt.Errorf("explain supports find and aggregate")
	}
}
func indexNameFor(keys bson.D) string {
	names := make([]string, 0, len(keys))
	for _, field := range keys {
		dir := "1"
		switch v := field.Value.(type) {
		case int32, int64, string:
			dir = fmt.Sprint(v)
		}
		names = append(names, field.Key+"_"+dir)
	}
	return strings.Join(names, "_")
}
