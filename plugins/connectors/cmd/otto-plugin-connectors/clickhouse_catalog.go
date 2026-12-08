package main

import (
	"context"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/clickhouse"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

type clickHouseSchemaRoot struct {
	Nodes         []model.SchemaNode `json:"nodes"`
	ServerVersion *string            `json:"server_version"`
}

type clickHouseCompletionField struct {
	Name string  `json:"name"`
	Type *string `json:"type"`
	Rank string  `json:"rank"`
}

type clickHouseCompletionObject struct {
	Name   string                      `json:"name"`
	Kind   string                      `json:"kind"`
	Fields []clickHouseCompletionField `json:"fields"`
}

type clickHouseCompletionSnapshot struct {
	Databases []string                     `json:"databases"`
	Objects   []clickHouseCompletionObject `json:"objects"`
}

func encodeClickHouseCompletion(snapshot *model.SchemaSnapshot) clickHouseCompletionSnapshot {
	objects := make([]clickHouseCompletionObject, 0, len(snapshot.Objects))
	for _, object := range snapshot.Objects {
		kind := "table"
		if object.Kind == model.ObjView {
			kind = "view"
		}
		fields := make([]clickHouseCompletionField, 0, len(object.Fields))
		for _, field := range object.Fields {
			rank := "plain"
			switch field.Rank {
			case model.RankPK:
				rank = "pk"
			case model.RankUnique:
				rank = "unique"
			case model.RankIndex:
				rank = "index"
			}
			fields = append(fields, clickHouseCompletionField{Name: field.Name, Type: field.Type, Rank: rank})
		}
		objects = append(objects, clickHouseCompletionObject{Name: object.Name, Kind: kind, Fields: fields})
	}
	return clickHouseCompletionSnapshot{Databases: snapshot.Databases, Objects: objects}
}

func clickHouseInvalid(detail string) error {
	return core.Error{Kind: core.Invalid, Detail: detail}
}

func runClickHouseRequest(ctx context.Context, driver *clickhouse.Driver, job *clickHouseQuery, req clickHouseRequest) (any, error) {
	config := job.config
	switch req.Operation {
	case "run":
		if req.QueryKey == 0 || req.Query == nil {
			return nil, clickHouseInvalid("missing resolved ClickHouse query")
		}
		return driver.RunTracked(ctx, config, *req.Query, &job.token)
	case "export":
		return streamClickHouseExport(ctx, driver, config, req.Export)
	case "schema_root":
		nodes, version, err := driver.SchemaRootWithVersion(ctx, config)
		return clickHouseSchemaRoot{Nodes: nodes, ServerVersion: version}, err
	case "schema_children":
		return driver.SchemaChildren(ctx, config, model.ParseNodePath(req.Path), req.Filter)
	case "search_objects":
		if req.Search == nil {
			return nil, clickHouseInvalid("missing ClickHouse object search")
		}
		return driver.SearchObjects(ctx, config, *req.Search)
	case "object_detail":
		return driver.ObjectDetail(ctx, config, model.ParseNodePath(req.Path))
	case "schema_graph_bulk":
		if req.Schema == nil || req.MaxTables == nil || *req.MaxTables < 0 {
			return nil, clickHouseInvalid("invalid ClickHouse schema graph request")
		}
		graph, err := driver.SchemaGraphBulk(ctx, config, *req.Schema, *req.MaxTables)
		return struct {
			Graph *model.SchemaGraph `json:"graph"`
		}{Graph: graph}, err
	case "completion_snapshot":
		if req.Schema == nil {
			return nil, clickHouseInvalid("missing ClickHouse completion scope")
		}
		snapshot, err := driver.CompletionSnapshot(ctx, config, *req.Schema)
		if err != nil {
			return nil, err
		}
		return encodeClickHouseCompletion(snapshot), nil
	default:
		return nil, clickHouseInvalid("unsupported ClickHouse worker operation")
	}
}
