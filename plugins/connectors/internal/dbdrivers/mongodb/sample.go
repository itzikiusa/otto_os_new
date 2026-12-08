package mongodb

import (
	"go.mongodb.org/mongo-driver/v2/bson"
	"math"
	"sort"
)

type sampledField struct{ Name, Type string }
type collectionSample struct {
	TopLevel, Paths []sampledField
	FirstDoc        bson.D
}
type sampleAccumulator struct {
	topOrder, pathOrder []string
	topTypes, pathTypes map[string]string
	first               bson.D
	hasFirst            bool
}

func newSampleAccumulator() *sampleAccumulator {
	return &sampleAccumulator{topTypes: map[string]string{}, pathTypes: map[string]string{}}
}
func (a *sampleAccumulator) add(doc bson.D) {
	for _, field := range doc {
		if _, ok := a.topTypes[field.Key]; !ok {
			a.topOrder = append(a.topOrder, field.Key)
			a.topTypes[field.Key] = bsonTypeName(field.Value)
		}
	}
	walkFieldPaths(doc, "", 0, &a.pathOrder, a.pathTypes)
	if !a.hasFirst {
		a.first = append(bson.D{}, doc...)
		a.hasFirst = true
	}
}
func (a *sampleAccumulator) finish() collectionSample {
	ordered := func(order []string, types map[string]string) []sampledField {
		sort.SliceStable(order, func(i, j int) bool { return order[i] == "_id" && order[j] != "_id" })
		fields := make([]sampledField, 0, len(order))
		for _, name := range order {
			fields = append(fields, sampledField{name, types[name]})
		}
		return fields
	}
	return collectionSample{ordered(a.topOrder, a.topTypes), ordered(a.pathOrder, a.pathTypes), a.first}
}
func walkFieldPaths(doc bson.D, prefix string, depth int, order *[]string, types map[string]string) {
	for _, field := range doc {
		if len(*order) >= 400 {
			return
		}
		path := field.Key
		if prefix != "" {
			path = prefix + "." + path
		}
		if _, ok := types[path]; !ok {
			*order = append(*order, path)
			types[path] = bsonTypeName(field.Value)
		}
		if depth+1 < 3 {
			switch v := field.Value.(type) {
			case bson.D:
				walkFieldPaths(v, path, depth+1, order, types)
			case bson.A:
				if len(v) > 0 {
					if sub, ok := v[0].(bson.D); ok {
						walkFieldPaths(sub, path, depth+1, order, types)
					}
				}
			}
		}
	}
}
func bsonTypeName(value any) string {
	switch value.(type) {
	case float64:
		return "double"
	case string:
		return "string"
	case bool:
		return "bool"
	case nil:
		return "null"
	case bson.Undefined:
		return "undefined"
	case int32:
		return "int32"
	case int64:
		return "int64"
	case bson.ObjectID:
		return "objectId"
	case bson.A, []any:
		return "array"
	case bson.D, bson.M:
		return "object"
	case bson.DateTime:
		return "date"
	case bson.Timestamp:
		return "timestamp"
	case bson.Decimal128:
		return "decimal"
	case bson.Symbol:
		return "symbol"
	case bson.Regex:
		return "regex"
	case bson.JavaScript, bson.CodeWithScope:
		return "javascript"
	case bson.Binary:
		return "binary"
	case bson.MaxKey:
		return "maxKey"
	case bson.MinKey:
		return "minKey"
	case bson.DBPointer:
		return "dbPointer"
	default:
		return "undefined"
	}
}
func structureSampleSize(avg *int64) int64 {
	if avg == nil || *avg <= 0 {
		return 100
	}
	return max(5, min(100, (2*1024*1024) / *avg))
}
func boundPipeline(pipeline []bson.D, maxRows uint64) []bson.D {
	out := append([]bson.D{}, pipeline...)
	if len(out) > 0 {
		last := out[len(out)-1]
		if len(last) > 0 && (last[0].Key == "$out" || last[0].Key == "$merge") {
			return out
		}
	}
	probe := int64(math.MaxInt64)
	if maxRows < uint64(math.MaxInt64) {
		probe = int64(maxRows) + 1
	}
	return append(out, bson.D{{Key: "$limit", Value: probe}})
}
