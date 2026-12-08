package clickhouse

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sync/errgroup"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

type catalogueQueries interface {
	rows(context.Context, model.Config, string, queryOptions) (rawRows, error)
	text(context.Context, model.Config, string, queryOptions) (string, error)
}
type catalogue struct{ queries catalogueQueries }

func rowString(row []any, index int) string {
	if index < len(row) {
		s, _ := row[index].(string)
		return s
	}
	return ""
}
func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func objectKind(engine string) model.NodeKind {
	if strings.HasSuffix(engine, "View") {
		return model.NodeView
	}
	return model.NodeTable
}
func invalid(message string) error { return core.Error{Kind: core.Invalid, Detail: message} }
func (c catalogue) Test(ctx context.Context, cfg model.Config) (model.TestResult, error) {
	start := time.Now()
	rows, e := c.queries.rows(ctx, cfg, "SELECT version()", queryOptions{})
	if e != nil {
		return model.TestResult{Message: upstream(e).Error()}, nil
	}
	elapsed := uint64(time.Since(start).Milliseconds())
	var version *string
	if len(rows.Data) > 0 {
		version = optionalString(rowString(rows.Data[0], 0))
	}
	return model.TestResult{OK: true, LatencyMS: &elapsed, Message: "connected", ServerVersion: version}, nil
}
func (c catalogue) SchemaRoot(ctx context.Context, cfg model.Config) ([]model.SchemaNode, error) {
	rows, e := c.queries.rows(ctx, cfg, "SELECT name FROM system.databases ORDER BY name", queryOptions{})
	if e != nil {
		return nil, e
	}
	nodes := []model.SchemaNode{}
	for _, row := range rows.Data {
		if len(row) > 0 {
			if name, ok := row[0].(string); ok {
				nodes = append(nodes, model.NewSchemaNode("db:"+name, name, model.NodeDatabase).Expandable())
			}
		}
	}
	system := func(name string) bool {
		return name == "system" || name == "INFORMATION_SCHEMA" || name == "information_schema"
	}
	sort.SliceStable(nodes, func(i, j int) bool { return !system(nodes[i].Label) && system(nodes[j].Label) })
	return nodes, nil
}
func (c catalogue) SearchObjects(ctx context.Context, cfg model.Config, req model.ObjectSearchReq) (model.ObjectSearchResult, error) {
	limit := req.Capped()
	sql := "SELECT database, name, engine FROM system.tables WHERE positionCaseInsensitive(name, '" + escape(req.Q) + "') > 0 AND database NOT IN ('system','INFORMATION_SCHEMA','information_schema')"
	if !req.AllSchemas() {
		sql += " AND database = '" + escape(stringValue(req.Schema)) + "'"
	}
	sql += fmt.Sprintf(" ORDER BY database, name LIMIT %d", limit+1)
	rows, e := c.queries.rows(ctx, cfg, sql, queryOptions{})
	if e != nil {
		return model.ObjectSearchResult{}, e
	}
	result := model.ObjectSearchResult{Hits: []model.ObjectHit{}, Truncated: uint64(len(rows.Data)) > limit, Supported: true}
	schemas := map[string]bool{}
	for i, row := range rows.Data {
		if uint64(i) >= limit {
			break
		}
		db, name, engine := rowString(row, 0), rowString(row, 1), rowString(row, 2)
		if db == "" || name == "" {
			continue
		}
		kind := objectKind(engine)
		if !req.Wants(string(kind)) {
			continue
		}
		schemas[db] = true
		result.Hits = append(result.Hits, model.ObjectHit{Schema: db, Name: name, Kind: kind, Path: "db:" + db + "/table:" + name})
	}
	result.Scanned = uint64(len(schemas))
	return result, nil
}
func (c catalogue) SchemaChildren(ctx context.Context, cfg model.Config, parent model.NodePath, filter *string) ([]model.SchemaNode, error) {
	db := parent.Get("db")
	if db == nil {
		return nil, invalid("clickhouse: missing database in node path")
	}
	table := parent.Get("table")
	sql := ""
	if table != nil {
		sql = "SELECT name, type FROM system.columns WHERE database = '" + escape(*db) + "' AND table = '" + escape(*table) + "'"
	} else {
		sql = "SELECT name, engine FROM system.tables WHERE database = '" + escape(*db) + "'"
	}
	if filter != nil && *filter != "" {
		sql += " AND name ILIKE '%" + escape(*filter) + "%'"
	}
	if table != nil {
		sql += " ORDER BY position"
	} else {
		sql += " ORDER BY name"
	}
	rows, e := c.queries.rows(ctx, cfg, sql, queryOptions{})
	if e != nil {
		return nil, e
	}
	out := []model.SchemaNode{}
	for _, row := range rows.Data {
		if len(row) == 0 {
			continue
		}
		name, ok := row[0].(string)
		if !ok {
			continue
		}
		detail := rowString(row, 1)
		if table != nil {
			out = append(out, model.NewSchemaNode(parent.ID()+"/column:"+name, name, model.NodeColumn).WithDetail(detail))
		} else {
			out = append(out, model.NewSchemaNode("db:"+*db+"/table:"+name, name, objectKind(detail)).WithDetail(detail).Expandable())
		}
	}
	return out, nil
}
func sourceUnsigned(v any) (uint64, bool) {
	switch x := v.(type) {
	case uint64:
		return x, true
	case int64:
		return uint64(x), x >= 0
	case json.Number:
		n, e := strconv.ParseUint(string(x), 10, 64)
		return n, e == nil
	case float64:
		if x >= 0 && x <= math.MaxUint64 && math.Trunc(x) == x {
			return uint64(x), true
		}
	}
	return 0, false
}
func primaryCell(row []any, index int) bool {
	if index >= len(row) {
		return false
	}
	if row[index] == "1" {
		return true
	}
	n, ok := sourceUnsigned(row[index])
	return ok && n == 1
}
func signedCount(v any) *int64 {
	var n int64
	var e error
	switch x := v.(type) {
	case string:
		n, e = strconv.ParseInt(x, 10, 64)
	case json.Number:
		n, e = strconv.ParseInt(string(x), 10, 64)
	case int64:
		n = x
	case uint64:
		if x > math.MaxInt64 {
			return nil
		}
		n = int64(x)
	default:
		return nil
	}
	if e != nil {
		return nil
	}
	return &n
}
func (c catalogue) ObjectDetail(ctx context.Context, cfg model.Config, path model.NodePath) (model.ObjectDetail, error) {
	db, table := path.Get("db"), path.Get("table")
	if db == nil {
		return model.ObjectDetail{}, invalid("clickhouse: missing database in node path")
	}
	if table == nil {
		return model.ObjectDetail{}, invalid("clickhouse: missing table in node path")
	}
	columnsSQL := "SELECT name, type, default_kind, default_expression, comment, is_in_primary_key FROM system.columns WHERE database = '" + escape(*db) + "' AND table = '" + escape(*table) + "' ORDER BY position"
	tableSQL := "SELECT engine, partition_key, sorting_key, primary_key, total_rows FROM system.tables WHERE database = '" + escape(*db) + "' AND name = '" + escape(*table) + "'"
	ddlSQL := "SHOW CREATE TABLE `" + escapeIdentifier(*db) + "`.`" + escapeIdentifier(*table) + "` FORMAT TabSeparatedRaw"
	var columns, metadata rawRows
	var ddl *string
	group, run := errgroup.WithContext(ctx)
	group.Go(func() error { var e error; columns, e = c.queries.rows(run, cfg, columnsSQL, queryOptions{}); return e })
	group.Go(func() error { var e error; metadata, e = c.queries.rows(run, cfg, tableSQL, queryOptions{}); return e })
	group.Go(func() error {
		text, e := c.queries.text(run, cfg, ddlSQL, queryOptions{})
		if e == nil {
			ddl = optionalString(strings.TrimRightFunc(text, unicode.IsSpace))
		}
		return nil
	})
	if e := group.Wait(); e != nil {
		return model.ObjectDetail{}, e
	}
	row := []any{}
	if len(metadata.Data) > 0 {
		row = metadata.Data[0]
	}
	engine := rowString(row, 0)
	detail := model.NewObjectDetail(*table, objectKind(engine))
	detail.DDL = ddl
	if len(row) > 4 {
		detail.RowCount = signedCount(row[4])
	}
	detail.Extra = map[string]any{"engine": engine, "partition_key": rowString(row, 1), "sorting_key": rowString(row, 2), "primary_key": rowString(row, 3)}
	for _, row := range columns.Data {
		name, ty := rowString(row, 0), rowString(row, 1)
		pk := primaryCell(row, 5)
		var defaultValue, key *string
		if expression := rowString(row, 3); expression != "" {
			if kind := rowString(row, 2); kind != "" {
				expression = kind + " " + expression
			}
			defaultValue = &expression
		}
		if pk {
			detail.PrimaryKey = append(detail.PrimaryKey, name)
			pri := "PRI"
			key = &pri
		}
		detail.Columns = append(detail.Columns, model.ColumnDef{Name: name, DataType: ty, Nullable: strings.HasPrefix(ty, "Nullable("), Default: defaultValue, Key: key, Comment: optionalString(rowString(row, 4))})
	}
	return detail, nil
}
func (c catalogue) SchemaGraphBulk(ctx context.Context, cfg model.Config, schema string, maxTables int) (*model.SchemaGraph, error) {
	maximum := max(0, maxTables)
	plusOne := maximum
	if plusOne < math.MaxInt {
		plusOne++
	}
	db := escape(schema)
	tablesSQL := fmt.Sprintf("SELECT name, engine FROM system.tables WHERE database = '%s' ORDER BY name LIMIT %d", db, plusOne)
	columnsSQL := fmt.Sprintf("SELECT table, name, type, is_in_primary_key FROM system.columns WHERE database = '%s' AND table IN (SELECT name FROM system.tables WHERE database = '%s' ORDER BY name LIMIT %d) ORDER BY table, position", db, db, maximum)
	var tables, columns rawRows
	group, run := errgroup.WithContext(ctx)
	group.Go(func() error { var e error; tables, e = c.queries.rows(run, cfg, tablesSQL, queryOptions{}); return e })
	group.Go(func() error { var e error; columns, e = c.queries.rows(run, cfg, columnsSQL, queryOptions{}); return e })
	if e := group.Wait(); e != nil {
		return nil, e
	}
	graph := buildBulkGraph(schema, tables, columns, maximum)
	return &graph, nil
}
func buildBulkGraph(schema string, tables, columns rawRows, maximum int) model.SchemaGraph {
	byTable := map[string][]model.GraphColumn{}
	for _, row := range columns.Data {
		if len(row) < 2 {
			continue
		}
		table, a := row[0].(string)
		name, b := row[1].(string)
		if !a || !b {
			continue
		}
		ty := rowString(row, 2)
		byTable[table] = append(byTable[table], model.GraphColumn{Name: name, DataType: ty, Nullable: strings.HasPrefix(ty, "Nullable("), PrimaryKey: primaryCell(row, 3) || len(row) > 3 && row[3] == true})
	}
	graph := model.SchemaGraph{Schema: schema, Tables: []model.GraphTable{}, Edges: []model.GraphEdge{}, Relationships: true, Truncated: len(tables.Data) > maximum}
	for i, row := range tables.Data {
		if i >= maximum {
			break
		}
		if len(row) == 0 {
			continue
		}
		name, ok := row[0].(string)
		if !ok {
			continue
		}
		fields := byTable[name]
		if fields == nil {
			fields = []model.GraphColumn{}
		}
		delete(byTable, name)
		graph.Tables = append(graph.Tables, model.GraphTable{ID: "db:" + schema + "/table:" + name, Schema: schema, Name: name, Kind: objectKind(rowString(row, 1)), Columns: fields})
	}
	return graph
}

// SchemaNodeCounts pushes requested-label row estimates down to a single
// scoped system.tables lookup (capped at 64 unique labels), avoiding full scans.
func (c catalogue) SchemaNodeCounts(ctx context.Context, cfg model.Config, parent model.NodePath, labels []string) ([]model.SchemaCountEntry, error) {
	if len(labels) == 0 {
		return []model.SchemaCountEntry{}, nil
	}
	db := parent.Get("db")
	if db == nil || parent.Get("table") != nil {
		return []model.SchemaCountEntry{}, nil
	}
	limit := min(len(labels), 64)
	names := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	for _, label := range labels {
		if len(names) >= 64 {
			break
		}
		if label == "" {
			continue
		}
		if _, dup := seen[label]; dup {
			continue
		}
		seen[label] = struct{}{}
		names = append(names, label)
	}
	if len(names) == 0 {
		return []model.SchemaCountEntry{}, nil
	}
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, "'"+escape(name)+"'")
	}
	sql := "SELECT name, total_rows FROM system.tables WHERE database = '" + escape(*db) + "' AND name IN (" + strings.Join(quoted, ",") + ") AND total_rows IS NOT NULL"
	rows, e := c.queries.rows(ctx, cfg, sql, queryOptions{})
	if e != nil {
		return nil, e
	}
	counts := make(map[string]int64, len(rows.Data))
	for _, row := range rows.Data {
		if len(row) < 2 {
			continue
		}
		name, ok := row[0].(string)
		if !ok || name == "" {
			continue
		}
		if n := signedCount(row[1]); n != nil && *n >= 0 {
			counts[name] = *n
		}
	}
	out := make([]model.SchemaCountEntry, 0, len(counts))
	for _, name := range names {
		if est, ok := counts[name]; ok {
			out = append(out, model.SchemaCountEntry{Label: name, Detail: model.CompactCount(est)})
		}
	}
	return out, nil
}
