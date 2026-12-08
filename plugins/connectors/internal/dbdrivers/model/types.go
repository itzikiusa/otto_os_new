package model

import (
	"encoding/json"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
)

type Engine = dbconfig.Engine

const (
	Mysql      = dbconfig.Mysql
	Redis      = dbconfig.Redis
	Mongodb    = dbconfig.Mongodb
	Clickhouse = dbconfig.Clickhouse
	Postgres   = dbconfig.Postgres
)

type TLSConfig = dbconfig.TLSConfig
type TLSMode = dbconfig.TLSMode

const (
	TLSDisabled  = dbconfig.Disabled
	TLSPreferred = dbconfig.Preferred
	TLSRequired  = dbconfig.Required
)

type NodeKind string

const (
	NodeDatabase     NodeKind = "database"
	NodeSchema       NodeKind = "schema"
	NodeTable        NodeKind = "table"
	NodeView         NodeKind = "view"
	NodeProcedure    NodeKind = "procedure"
	NodeFunction     NodeKind = "function"
	NodeTrigger      NodeKind = "trigger"
	NodeColumn       NodeKind = "column"
	NodeIndex        NodeKind = "index"
	NodeCollection   NodeKind = "collection"
	NodeField        NodeKind = "field"
	NodeKeyspace     NodeKind = "keyspace"
	NodeKeyNamespace NodeKind = "key_namespace"
	NodeKey          NodeKind = "key"
	NodeFolder       NodeKind = "folder"
)

type SchemaNode struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Kind        NodeKind `json:"kind"`
	Detail      *string  `json:"detail,omitempty"`
	HasChildren bool     `json:"has_children"`
}

func NewSchemaNode(id, label string, kind NodeKind) SchemaNode {
	return SchemaNode{ID: id, Label: label, Kind: kind}
}
func (n SchemaNode) WithDetail(s string) SchemaNode { n.Detail = &s; return n }
func (n SchemaNode) Expandable() SchemaNode         { n.HasChildren = true; return n }

type ObjectSearchReq struct {
	Q      string   `json:"q"`
	Schema *string  `json:"schema"`
	Scope  string   `json:"scope"`
	Kinds  []string `json:"kinds"`
	Limit  uint64   `json:"limit"`
}
type ObjectHit struct {
	Schema string   `json:"schema"`
	Name   string   `json:"name"`
	Kind   NodeKind `json:"kind"`
	Path   string   `json:"path"`
}
type ObjectSearchResult struct {
	Hits      []ObjectHit `json:"hits"`
	Truncated bool        `json:"truncated"`
	Scanned   uint64      `json:"scanned"`
	Supported bool        `json:"supported"`
}
type ColumnDef struct {
	Name                                    string `json:"name"`
	DataType                                string `json:"data_type"`
	Nullable                                bool   `json:"nullable"`
	Default, Key, Extra, Comment, Collation *string
}

func (c ColumnDef) MarshalJSON() ([]byte, error) {
	type wire struct {
		Name      string  `json:"name"`
		DataType  string  `json:"data_type"`
		Nullable  bool    `json:"nullable"`
		Default   *string `json:"default,omitempty"`
		Key       *string `json:"key,omitempty"`
		Extra     *string `json:"extra,omitempty"`
		Comment   *string `json:"comment,omitempty"`
		Collation *string `json:"collation,omitempty"`
	}
	return json.Marshal(wire{c.Name, c.DataType, c.Nullable, c.Default, c.Key, c.Extra, c.Comment, c.Collation})
}

type IndexDef struct {
	Name       string   `json:"name"`
	Columns    []string `json:"columns"`
	Unique     bool     `json:"unique"`
	Method     *string  `json:"method,omitempty"`
	Definition any      `json:"definition,omitempty"`
}
type ForeignKey struct {
	Name       string   `json:"name"`
	Columns    []string `json:"columns"`
	RefTable   string   `json:"ref_table"`
	RefColumns []string `json:"ref_columns"`
	RefSchema  *string  `json:"ref_schema,omitempty"`
}
type ObjectDetail struct {
	Name        string       `json:"name"`
	Kind        NodeKind     `json:"kind"`
	Columns     []ColumnDef  `json:"columns"`
	PrimaryKey  []string     `json:"primary_key"`
	Indexes     []IndexDef   `json:"indexes"`
	ForeignKeys []ForeignKey `json:"foreign_keys"`
	DDL         *string      `json:"ddl,omitempty"`
	RowCount    *int64       `json:"row_count,omitempty"`
	Extra       any          `json:"extra,omitempty"`
}

func NewObjectDetail(name string, kind NodeKind) ObjectDetail {
	return ObjectDetail{Name: name, Kind: kind, Columns: []ColumnDef{}, PrimaryKey: []string{}, Indexes: []IndexDef{}, ForeignKeys: []ForeignKey{}}
}

type GraphColumn struct {
	Name       string `json:"name"`
	DataType   string `json:"data_type"`
	Nullable   bool   `json:"nullable"`
	PrimaryKey bool   `json:"primary_key"`
	ForeignKey bool   `json:"foreign_key"`
}
type GraphTable struct {
	ID      string        `json:"id"`
	Schema  string        `json:"schema"`
	Name    string        `json:"name"`
	Kind    NodeKind      `json:"kind"`
	Columns []GraphColumn `json:"columns"`
}
type GraphEdge struct {
	Name        string   `json:"name"`
	FromTable   string   `json:"from_table"`
	FromColumns []string `json:"from_columns"`
	ToSchema    string   `json:"to_schema"`
	ToTable     string   `json:"to_table"`
	ToColumns   []string `json:"to_columns"`
}
type SchemaGraph struct {
	Schema        string       `json:"schema"`
	Tables        []GraphTable `json:"tables"`
	Edges         []GraphEdge  `json:"edges"`
	Relationships bool         `json:"relationships"`
	Truncated     bool         `json:"truncated"`
}
type QueryRequest struct {
	Statement    string  `json:"statement"`
	MaxRows      *uint64 `json:"max_rows"`
	Params       any     `json:"params"`
	Node         *string `json:"node"`
	Explain      bool    `json:"explain"`
	ConfirmWrite bool    `json:"confirm_write"`
	QueryID      *string `json:"query_id"`
	TimeoutMS    *uint64 `json:"timeout_ms"`
	Mask         *bool   `json:"mask"`
	Offset       *uint64 `json:"offset"`
	Cursor       any     `json:"cursor"`
	ReadOnly     bool    `json:"read_only"`
}
type Column struct {
	Name     string  `json:"name"`
	TypeHint *string `json:"type_hint,omitempty"`
	// Binary cells carry base64 bytes. Editing them as text would lose data.
	Binary bool `json:"binary,omitempty"`
}

func NewColumn(name string) Column { return Column{Name: name} }
func TypedColumn(name, hint string) Column {
	column := Column{Name: name, TypeHint: &hint}
	switch hint {
	case "BINARY", "VARBINARY", "TINYBLOB", "BLOB", "MEDIUMBLOB", "LONGBLOB", "GEOMETRY", "BYTEA":
		column.Binary = true
	}
	return column
}

type QueryStats struct {
	DurationMS uint64  `json:"duration_ms"`
	RowCount   uint64  `json:"row_count"`
	BytesRead  *uint64 `json:"bytes_read,omitempty"`
}
type TruncatedReason string

const TruncatedBytes TruncatedReason = "bytes"

type QueryResult struct {
	Columns         []Column         `json:"columns"`
	Rows            [][]any          `json:"rows"`
	RowsAffected    *uint64          `json:"rows_affected,omitempty"`
	Stats           QueryStats       `json:"stats"`
	Message         *string          `json:"message,omitempty"`
	Truncated       bool             `json:"truncated"`
	TruncatedReason *TruncatedReason `json:"truncated_reason,omitempty"`
	Masked          bool             `json:"masked,omitempty"`
	CellsTruncated  bool             `json:"cells_truncated,omitempty"`
	MoreResults     []QueryResult    `json:"more_results,omitempty"`
	Statement       *string          `json:"statement,omitempty"`
	Errored         bool             `json:"errored,omitempty"`
	AutoLimited     *uint64          `json:"auto_limited,omitempty"`
	NextCursor      *any             `json:"next_cursor,omitempty"`
}

func EmptyResult() QueryResult {
	return QueryResult{Columns: []Column{}, Rows: [][]any{}, MoreResults: []QueryResult{}}
}
func MessageResult(s string) QueryResult {
	r := EmptyResult()
	r.Columns = []Column{NewColumn("result")}
	r.Rows = [][]any{{s}}
	r.Message = &s
	return r
}

type CompletionKind string

const (
	CompletionKeyword    CompletionKind = "keyword"
	CompletionFunction   CompletionKind = "function"
	CompletionTable      CompletionKind = "table"
	CompletionView       CompletionKind = "view"
	CompletionColumn     CompletionKind = "column"
	CompletionDatabase   CompletionKind = "database"
	CompletionCollection CompletionKind = "collection"
	CompletionField      CompletionKind = "field"
	CompletionCommand    CompletionKind = "command"
	CompletionOperator   CompletionKind = "operator"
)

type CompletionItem struct {
	Label      string         `json:"label"`
	Kind       CompletionKind `json:"kind"`
	Detail     *string        `json:"detail,omitempty"`
	InsertText *string        `json:"insert_text,omitempty"`
	Score      *int32         `json:"score,omitempty"`
}
type CompletionContext struct {
	Prefix   string  `json:"prefix"`
	Suffix   string  `json:"suffix"`
	Database *string `json:"database"`
	Node     *string `json:"node"`
}
type CompletionResponse struct {
	Items     []CompletionItem `json:"items"`
	Truncated bool             `json:"truncated,omitempty"`
}
type Rank uint8

const (
	RankPK Rank = iota
	RankUnique
	RankIndex
	RankPlain
)

type ObjKind uint8

const (
	ObjTable ObjKind = iota
	ObjView
	ObjCollection
)

type FieldSnap struct {
	Name string
	Type *string
	Rank Rank
}
type ObjectSnap struct {
	Name   string
	Kind   ObjKind
	Fields []FieldSnap
}
type RoutineSnap struct {
	Name       string
	IsFunction bool
}
type SchemaSnapshot struct {
	Databases []string
	Objects   []ObjectSnap
	Routines  []RoutineSnap
}
type TestResult struct {
	OK            bool    `json:"ok"`
	LatencyMS     *uint64 `json:"latency_ms,omitempty"`
	Message       string  `json:"message"`
	ServerVersion *string `json:"server_version,omitempty"`
}
type Capabilities struct {
	Engine         Engine   `json:"engine"`
	SQL            bool     `json:"sql"`
	Joins          bool     `json:"joins"`
	Transactions   bool     `json:"transactions"`
	MultiStatement bool     `json:"multi_statement"`
	Cancel         bool     `json:"cancel"`
	Explain        bool     `json:"explain"`
	DefaultPort    uint16   `json:"default_port"`
	SchemaLevels   []string `json:"schema_levels"`
	QueryLanguage  string   `json:"query_language"`
}
type DBQueryPlan struct {
	Engine string   `json:"engine"`
	Root   PlanNode `json:"root"`
	Raw    any      `json:"raw"`
}
type PlanNode struct {
	Op       string     `json:"op"`
	Object   *string    `json:"object,omitempty"`
	Detail   *string    `json:"detail,omitempty"`
	EstRows  *float64   `json:"est_rows,omitempty"`
	Warnings []string   `json:"warnings,omitempty"`
	Children []PlanNode `json:"children,omitempty"`
}
