package mongodb

import (
	"fmt"
	"go.mongodb.org/mongo-driver/v2/bson"
)

var idTypeOrder = [][]string{{"minKey"}, {"null"}, {"number"}, {"symbol", "string"}, {"object"}, {"binData"}, {"objectId"}, {"bool"}, {"date"}, {"timestamp"}, {"regex"}, {"maxKey"}}

func idTypeRank(value any) int {
	switch value.(type) {
	case bson.MinKey:
		return 0
	case nil, bson.Undefined:
		return 1
	case int32, int64, float64, bson.Decimal128:
		return 2
	case string, bson.Symbol:
		return 3
	case bson.D, bson.M:
		return 4
	case bson.Binary:
		return 5
	case bson.ObjectID:
		return 6
	case bool:
		return 7
	case bson.DateTime:
		return 8
	case bson.Timestamp:
		return 9
	case bson.Regex:
		return 10
	case bson.MaxKey:
		return 11
	default:
		return -1
	}
}
func idAfter(last any) bson.D {
	later := bson.A{}
	rank := idTypeRank(last)
	if rank >= 0 {
		for _, names := range idTypeOrder[rank+1:] {
			for _, name := range names {
				later = append(later, name)
			}
		}
	}
	gt := bson.D{{Key: "_id", Value: bson.D{{Key: "$gt", Value: last}}}}
	if len(later) == 0 {
		return gt
	}
	return bson.D{{Key: "$or", Value: bson.A{gt, bson.D{{Key: "_id", Value: bson.D{{Key: "$type", Value: later}}}}}}}
}
func sortIsIDAsc(sort bson.D) bool {
	if len(sort) != 1 || sort[0].Key != "_id" {
		return false
	}
	switch v := sort[0].Value.(type) {
	case int32:
		return v == 1
	case int64:
		return v == 1
	case float64:
		return v == 1
	default:
		return false
	}
}
func keysetFilter(filter, sort bson.D, explicitLimit bool, cursor any) (bson.D, bson.D, bool, error) {
	if explicitLimit || sort != nil && !sortIsIDAsc(sort) {
		return nil, nil, false, nil
	}
	for _, e := range filter {
		if e.Key == "_id" {
			return nil, nil, false, nil
		}
	}
	base := append(bson.D{}, filter...)
	if cursor != nil {
		last, err := jsonToBSON(cursor)
		if err != nil {
			return nil, nil, false, fmt.Errorf("invalid keyset cursor: %w", err)
		}
		base = bson.D{{Key: "$and", Value: bson.A{base, idAfter(last)}}}
	}
	return base, bson.D{{Key: "_id", Value: int32(1)}}, true, nil
}
