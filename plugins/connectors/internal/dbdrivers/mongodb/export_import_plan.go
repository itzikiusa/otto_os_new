package mongodb

import (
	"context"
	"encoding/json"
	"go.mongodb.org/mongo-driver/v2/bson"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/plan"
	"strings"
)

func (d *Driver) ImportRows(ctx context.Context, cfg model.Config, target string, columns []string, rows [][]any, batchSize int, node *string) (uint64, uint64, error) {
	type counts struct{ rows, batches uint64 }
	result, err := model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) (counts, error) {
		database, err := selectedDatabase(cfg.ResolvedConfig, node)
		if err != nil {
			return counts{}, invalid(err.Error())
		}
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return counts{}, err
		}
		defer release()
		size := max(1, min(5000, batchSize))
		result := counts{}
		for start := 0; start < len(rows); start += size {
			chunk := rows[start:min(start+size, len(rows))]
			documents := make([]bson.D, 0, len(chunk))
			for _, row := range chunk {
				document := bson.D{}
				for i, column := range columns {
					var value any
					if i < len(row) {
						value = row[i]
					}
					converted, e := jsonToBSON(value)
					if e != nil {
						converted = nil
					}
					found := false
					for i := range document {
						if document[i].Key == column {
							document[i].Value = converted
							found = true
							break
						}
					}
					if !found {
						document = append(document, bson.E{Key: column, Value: converted})
					}
				}
				documents = append(documents, document)
			}
			reply, err := client.Database(database).Collection(target).InsertMany(ctx, documents)
			if err != nil {
				return counts{}, upstream(err)
			}
			result.rows += uint64(len(reply.InsertedIDs))
			result.batches++
		}
		return result, nil
	})
	return result.rows, result.batches, err
}
func firstDocColumns(doc bson.D) []string {
	columns := make([]string, 0, len(doc))
	if _, ok := docValue(doc, "_id"); ok {
		columns = append(columns, "_id")
	}
	for _, field := range doc {
		if field.Key != "_id" {
			columns = append(columns, field.Key)
		}
	}
	return columns
}
func internalExportError(prefix string, err error) error {
	return core.Error{Kind: core.Internal, Detail: prefix + ": " + err.Error()}
}
func (d *Driver) ExportToWriter(ctx context.Context, cfg model.Config, statement string, node *string, format model.ExportFormat, maxRows *uint64, writer model.ExportWriter) (model.ExportCounts, error) {
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) (model.ExportCounts, error) {
		parsed, err := parseCommand(strings.TrimSpace(statement))
		if err != nil {
			return model.ExportCounts{}, invalid(err.Error())
		}
		if parsed.Op != "find" && parsed.Op != "aggregate" {
			return model.ExportCounts{}, invalid("export supports find / aggregate only")
		}
		database, err := selectedDatabase(cfg.ResolvedConfig, node)
		if err != nil {
			return model.ExportCounts{}, invalid(err.Error())
		}
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return model.ExportCounts{}, err
		}
		defer release()
		var command bson.D
		if parsed.Op == "find" {
			filter := parsed.Filter
			if filter == nil {
				filter = bson.D{}
			}
			command = bson.D{{Key: "find", Value: parsed.Collection}, {Key: "filter", Value: filter}}
			if parsed.Projection != nil {
				command = append(command, bson.E{Key: "projection", Value: parsed.Projection})
			}
			if parsed.Sort != nil {
				command = append(command, bson.E{Key: "sort", Value: parsed.Sort})
			}
			if parsed.Limit != nil {
				command = append(command, bson.E{Key: "limit", Value: *parsed.Limit})
			}
		} else {
			pipeline := parsed.Pipeline
			if pipeline == nil {
				pipeline = []bson.D{}
			}
			command = bson.D{{Key: "aggregate", Value: parsed.Collection}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{}}}
		}
		cursor, err := client.Database(database).RunCommandCursor(ctx, command)
		if err != nil {
			return model.ExportCounts{}, upstream(err)
		}
		defer cursor.Close(ctx)
		sink := exporter.NewSink(writer, format)
		columns := []string{}
		headerWritten := false
		n := uint64(0)
		for cursor.Next(ctx) {
			if maxRows != nil && n >= *maxRows {
				break
			}
			var document bson.D
			if err = cursor.Decode(&document); err != nil {
				return model.ExportCounts{}, upstream(err)
			}
			typed := format == model.JSON || format == model.NDJSON
			if !headerWritten || typed {
				columns = firstDocColumns(document)
				metadata := make([]model.Column, 0, len(columns))
				for _, column := range columns {
					metadata = append(metadata, model.NewColumn(column))
				}
				if err = sink.Header(metadata); err != nil {
					return model.ExportCounts{}, internalExportError("write export header", err)
				}
				headerWritten = true
			}
			row := make([]any, 0, len(columns))
			for _, column := range columns {
				value, _ := docValue(document, column)
				if typed {
					row = append(row, bsonToJSONTyped(value))
				} else {
					row = append(row, bsonToJSONPlain(value))
				}
			}
			if err = sink.Row(row); err != nil {
				return model.ExportCounts{}, internalExportError("write export row", err)
			}
			if err = sink.Pace(ctx); err != nil {
				return model.ExportCounts{}, internalExportError("write export row", err)
			}
			n++
		}
		if err = cursor.Err(); err != nil {
			return model.ExportCounts{}, upstream(err)
		}
		if !headerWritten {
			if err = sink.Header([]model.Column{}); err != nil {
				return model.ExportCounts{}, internalExportError("write export header", err)
			}
		}
		counts, err := sink.Finish(ctx)
		if err != nil {
			return counts, internalExportError("finish export file", err)
		}
		return counts, nil
	})
}
func genericJSON(value any) any {
	raw, err := rawJSON(value)
	if err != nil {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var generic any
	if decoder.Decode(&generic) != nil {
		return nil
	}
	return generic
}
func (d *Driver) QueryPlan(ctx context.Context, cfg model.Config, statement string, node *string) (model.DBQueryPlan, error) {
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) (model.DBQueryPlan, error) {
		if looksLikeSQL(statement) {
			var err error
			statement, err = translateSQL(ctx,d.parser,statement)
			if err != nil { return model.DBQueryPlan{}, invalid(err.Error()) }
		}
		parsed, err := parseCommand(statement)
		if err != nil {
			return model.DBQueryPlan{}, invalid(err.Error())
		}
		if parsed.Op != "find" && parsed.Op != "aggregate" {
			return model.DBQueryPlan{}, invalid("query plan supports find / aggregate only")
		}
		inner, err := explainInner(parsed)
		if err != nil {
			return model.DBQueryPlan{}, invalid(err.Error())
		}
		database, err := selectedDatabase(cfg.ResolvedConfig, node)
		if err != nil {
			return model.DBQueryPlan{}, invalid(err.Error())
		}
		client, release, err := d.client(ctx, cfg)
		if err != nil {
			return model.DBQueryPlan{}, err
		}
		defer release()
		raw, err := runDocument(ctx, client.Database(database), bson.D{{Key: "explain", Value: inner}, {Key: "verbosity", Value: "queryPlanner"}})
		if err != nil {
			return model.DBQueryPlan{}, upstream(err)
		}
		value := genericJSON(bsonToJSONPlain(raw))
		return model.DBQueryPlan{Engine: "mongodb", Root: plan.FromMongoQueryPlanner(value), Raw: value}, nil
	})
}
