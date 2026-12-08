// Package model defines the complete source DB Explorer driver boundary. It
// contains no native client, network dial, persistence or authorization grant.
package model

import (
	"context"
	"io"
	"time"
)

// Driver preserves all25 source methods. Required operations have no generic
// success fallback; defaults.Base implements only actual source defaults.
type Driver interface {
	Engine() Engine
	Capabilities() Capabilities
	Test(context.Context, Config) (TestResult, error)
	NativeGrants(context.Context, Config) ([]NativeGrant, error)
	SchemaRoot(context.Context, Config) ([]SchemaNode, error)
	SchemaChildren(context.Context, Config, NodePath, *string) ([]SchemaNode, error)
	SchemaChildrenWithCounts(context.Context, Config, NodePath, *string, bool) ([]SchemaNode, error)
	SearchObjects(context.Context, Config, ObjectSearchReq) (ObjectSearchResult, error)
	ObjectDetail(context.Context, Config, NodePath) (ObjectDetail, error)
	ObjectDetailWithOpts(context.Context, Config, NodePath, bool) (ObjectDetail, error)
	Run(context.Context, Config, QueryRequest) (QueryResult, error)
	RunTracked(context.Context, Config, QueryRequest, *CancelToken) (QueryResult, error)
	Cancel(context.Context, Config, QueryHandle) error
	Close(context.Context, string)
	Detach(string) Driver
	QueryPlan(context.Context, Config, string, *string) (DBQueryPlan, error)
	ImportRows(context.Context, Config, string, []string, [][]any, int, *string) (uint64, uint64, error)
	Completion(context.Context, Config, CompletionContext) (CompletionResponse, error)
	InvalidateCompletionCache(context.Context, Config)
	CachedCompletionSnapshot(Config, string) *SchemaSnapshot
	AssembleCompletion(*SchemaSnapshot, CompletionContext) []CompletionItem
	ExportToWriter(context.Context, Config, string, *string, ExportFormat, *uint64, ExportWriter) (ExportCounts, error)
	ExportToPath(context.Context, Config, string, *string, ExportFormat, *uint64, string) (ExportCounts, error)
	SchemaGraphBulk(context.Context, Config, string, int) (*SchemaGraph, error)
	EvictIdle(context.Context, time.Duration) int
}

// SchemaCountEntry carries one lazy count badge for SchemaNodeCounter.
type SchemaCountEntry struct {
	Label  string `json:"label"`
	Detail string `json:"detail"`
}

// SchemaNodeCounter is an optional Driver extension allowing drivers such as
// MongoDB to compute counts strictly for requested labels without listing all
// sibling collections.
type SchemaNodeCounter interface {
	SchemaNodeCounts(context.Context, Config, NodePath, []string) ([]SchemaCountEntry, error)
}

type ExportWriter interface {
	io.Writer
	Pace(context.Context) error
	Close() error
}
type ExportFormat string

const (
	CSV          ExportFormat = "csv"
	CSVWithNames ExportFormat = "csv_with_names"
	TSV          ExportFormat = "tsv"
	TSVWithNames ExportFormat = "tsv_with_names"
	JSON         ExportFormat = "json"
	NDJSON       ExportFormat = "ndjson"
)

type ExportCounts struct {
	Rows  uint64 `json:"rows"`
	Bytes uint64 `json:"bytes"`
}
type NativeGrant struct {
	Child     string
	Operation string
}
