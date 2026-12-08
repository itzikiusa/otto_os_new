package mongodb

import (
	"context"
	"fmt"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
	"time"
)

func unauthorized(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	return strings.Contains(text, "Unauthorized") || strings.Contains(text, "not authorized")
}
func currentOpPipeline(tag string, allUsers bool) []bson.D {
	return []bson.D{{{Key: "$currentOp", Value: bson.D{{Key: "allUsers", Value: allUsers}, {Key: "localOps", Value: true}}}}, {{Key: "$match", Value: bson.D{{Key: "command.comment", Value: tag}}}}, {{Key: "$project", Value: bson.D{{Key: "opid", Value: int32(1)}}}}}
}
func currentOps(ctx context.Context, db *mongo.Database, tag string, allUsers bool) ([]bson.D, error) {
	cursor, err := db.Aggregate(ctx, currentOpPipeline(tag, allUsers))
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	docs := []bson.D{}
	for cursor.Next(ctx) {
		var doc bson.D
		if err = cursor.Decode(&doc); err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	return docs, cursor.Err()
}
func (d *Driver) Cancel(parent context.Context, cfg model.Config, handle model.QueryHandle) error {
	if handle.Kind != model.MongoComment {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	_, err := model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) (struct{}, error) {
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return struct{}{}, err
		}
		defer release()
		admin := client.Database("admin")
		ops, err := currentOps(ctx, admin, handle.Text, true)
		if unauthorized(err) {
			ops, err = currentOps(ctx, admin, handle.Text, false)
			if unauthorized(err) {
				return struct{}{}, nil
			}
		}
		if err != nil {
			return struct{}{}, upstream(err)
		}
		for _, op := range ops {
			opid, ok := docValue(op, "opid")
			if !ok {
				continue
			}
			if err := admin.RunCommand(ctx, bson.D{{Key: "killOp", Value: int32(1)}, {Key: "op", Value: opid}}).Err(); err != nil {
				if unauthorized(err) {
					return struct{}{}, nil
				}
				return struct{}{}, upstream(err)
			}
		}
		return struct{}{}, nil
	})
	if ctx.Err() != nil && parent.Err() == nil {
		return upstream(fmt.Errorf("MongoDB native cancellation timed out"))
	}
	return err
}
