package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"strconv"
	"strings"
	"unicode"
)

type QueryColumn struct {
	Name     string  `json:"name"`
	TypeHint *string `json:"type_hint,omitempty"`
}
type QueryStats struct {
	DurationMS uint64  `json:"duration_ms"`
	RowCount   int     `json:"row_count"`
	BytesRead  *uint64 `json:"bytes_read,omitempty"`
}
type QueryResult struct {
	Columns   []QueryColumn `json:"columns"`
	Rows      [][]any       `json:"rows"`
	Stats     QueryStats    `json:"stats"`
	Truncated bool          `json:"truncated"`
}
type AthenaWorkgroup struct {
	Name           string  `json:"name"`
	State          string  `json:"state"`
	OutputLocation *string `json:"output_location,omitempty"`
	DetailsLoaded  bool    `json:"details_loaded,omitempty"`
}
type AthenaWorkgroupsResponse struct {
	Workgroups []AthenaWorkgroup `json:"workgroups"`
}
type AthenaDatabasesResponse struct {
	Databases []string `json:"databases"`
}
type AthenaTableColumn struct {
	Name string `json:"name"`
	Type string `json:"type"`
}
type AthenaTable struct {
	Name    string              `json:"name"`
	Type    string              `json:"type"`
	Columns []AthenaTableColumn `json:"columns"`
}
type AthenaTablesResponse struct {
	Tables []AthenaTable `json:"tables"`
}
type AthenaExecution struct {
	ID               string  `json:"id"`
	Query            string  `json:"query"`
	State            string  `json:"state"`
	SubmittedAt      *string `json:"submitted_at"`
	CompletedAt      *string `json:"completed_at,omitempty"`
	DataScannedBytes *uint64 `json:"data_scanned_bytes,omitempty"`
	ExecutionMS      *uint64 `json:"execution_ms,omitempty"`
}
type AthenaHistoryResponse struct {
	Executions []AthenaExecution `json:"executions"`
}
type AthenaQueryRequest struct {
	SQL            string  `json:"sql"`
	Database       *string `json:"database"`
	Workgroup      *string `json:"workgroup"`
	OutputLocation *string `json:"output_location"`
	Confirm        bool    `json:"confirm"`
}
type AthenaStartedResponse struct {
	QueryExecutionID string `json:"query_execution_id"`
}
type AthenaExecStats struct {
	DataScannedBytes uint64 `json:"data_scanned_bytes"`
	ExecutionMS      uint64 `json:"execution_ms"`
}
type AthenaQueryStatus struct {
	State     string          `json:"state"`
	Reason    *string         `json:"reason,omitempty"`
	Stats     AthenaExecStats `json:"stats"`
	Result    *QueryResult    `json:"result,omitempty"`
	NextToken *string         `json:"next_token,omitempty"`
}
type AthenaCatalogQuery struct {
	Catalog  *string `json:"catalog"`
	Database *string `json:"database"`
	Region   *string `json:"region"`
}
type AthenaHistoryQuery struct {
	Workgroup *string `json:"workgroup"`
	Max       *uint64 `json:"max"`
	Region    *string `json:"region"`
}
type AthenaStatusQuery struct {
	Token  *string `json:"token"`
	Max    *uint32 `json:"max"`
	Region *string `json:"region"`
}

func stringPtr(v any, key string) *string {
	if s, ok := text(v, key); ok {
		return &s
	}
	return nil
}
func strDefault(v any, key, fallback string) string {
	if s, ok := text(v, key); ok {
		return s
	}
	return fallback
}
func numericU64(v any) *uint64 {
	var n uint64
	switch x := v.(type) {
	case json.Number:
		if strings.ContainsAny(string(x), "-.eE") {
			return nil
		}
		v, e := strconv.ParseUint(string(x), 10, 64)
		if e != nil {
			return nil
		}
		n = v
	case uint64:
		n = x
	case uint:
		n = uint64(x)
	case int:
		if x < 0 {
			return nil
		}
		n = uint64(x)
	case int64:
		if x < 0 {
			return nil
		}
		n = uint64(x)
	default:
		return nil
	}
	return &n
}
func u64Default(v any) uint64 {
	if n := numericU64(v); n != nil {
		return *n
	}
	return 0
}
func AthenaSQLIsRead(sql string) bool {
	s := strings.TrimLeftFunc(sql, unicode.IsSpace)
	for {
		if strings.HasPrefix(s, "--") {
			_, rest, ok := strings.Cut(s[2:], "\n")
			if !ok {
				s = ""
			} else {
				s = strings.TrimLeftFunc(rest, unicode.IsSpace)
			}
		} else if strings.HasPrefix(s, "/*") {
			_, rest, ok := strings.Cut(s[2:], "*/")
			if !ok {
				s = ""
			} else {
				s = strings.TrimLeftFunc(rest, unicode.IsSpace)
			}
		} else if strings.HasPrefix(s, "(") {
			s = strings.TrimLeftFunc(s[1:], unicode.IsSpace)
		} else {
			break
		}
	}
	words := strings.FieldsFunc(s, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_')
	})
	if len(words) == 0 {
		return false
	}
	switch strings.ToUpper(words[0]) {
	case "SELECT", "WITH", "SHOW", "DESCRIBE", "DESC", "VALUES", "TABLE":
		return true
	case "EXPLAIN":
		for _, w := range words[1:] {
			if strings.EqualFold(w, "ANALYZE") {
				return false
			}
		}
		return true
	}
	return false
}
func EnsureAthenaProdConfirmed(env Environment, sql string, confirm, agent bool) error {
	if env != connectionsrepo.Prod || AthenaSQLIsRead(sql) {
		return nil
	}
	if confirm && agent {
		return core.Error{Kind: core.Forbidden, Detail: "an agent session's credential cannot confirm DDL/DML on a production account — a person signed in to Otto must run it"}
	}
	if !confirm {
		return invalid("confirm_required: this is a production account and the statement is not a read (DDL/DML) — confirm to run it")
	}
	return nil
}
func NormalizeAthenaWorkgroups(v any) []AthenaWorkgroup {
	out := []AthenaWorkgroup{}
	for _, w := range array(mapField(v, "WorkGroups")) {
		if name, ok := text(w, "Name"); ok {
			out = append(out, AthenaWorkgroup{Name: name, State: strDefault(w, "State", "ENABLED")})
		}
	}
	return out
}
func WorkgroupOutputLocation(v any) *string {
	return stringPtr(mapField(mapField(mapField(v, "WorkGroup"), "Configuration"), "ResultConfiguration"), "OutputLocation")
}
func NormalizeAthenaDatabases(v any) []string {
	out := []string{}
	for _, d := range array(mapField(v, "DatabaseList")) {
		if name, ok := text(d, "Name"); ok {
			out = append(out, name)
		}
	}
	return out
}
func NormalizeAthenaTables(v any) []AthenaTable {
	out := []AthenaTable{}
	for _, t := range array(mapField(v, "TableMetadataList")) {
		name, ok := text(t, "Name")
		if !ok {
			continue
		}
		cols := []AthenaTableColumn{}
		for _, key := range []string{"Columns", "PartitionKeys"} {
			for _, c := range array(mapField(t, key)) {
				if name, ok := text(c, "Name"); ok {
					cols = append(cols, AthenaTableColumn{name, strDefault(c, "Type", "")})
				}
			}
		}
		out = append(out, AthenaTable{name, strDefault(t, "TableType", "EXTERNAL_TABLE"), cols})
	}
	return out
}
func NormalizeAthenaExecutions(v any) []AthenaExecution {
	out := []AthenaExecution{}
	for _, e := range array(mapField(v, "QueryExecutions")) {
		id, ok := text(e, "QueryExecutionId")
		if !ok {
			continue
		}
		status, stats := mapField(e, "Status"), mapField(e, "Statistics")
		out = append(out, AthenaExecution{id, strDefault(e, "Query", ""), strDefault(status, "State", "UNKNOWN"), stringPtr(status, "SubmissionDateTime"), stringPtr(status, "CompletionDateTime"), numericU64(mapField(stats, "DataScannedInBytes")), numericU64(mapField(stats, "TotalExecutionTimeInMillis"))})
	}
	return out
}
func NormalizeAthenaStatus(v any) AthenaQueryStatus {
	e := mapField(v, "QueryExecution")
	status, stats := mapField(e, "Status"), mapField(e, "Statistics")
	return AthenaQueryStatus{State: strDefault(status, "State", "UNKNOWN"), Reason: stringPtr(status, "StateChangeReason"), Stats: AthenaExecStats{u64Default(mapField(stats, "DataScannedInBytes")), u64Default(mapField(stats, "TotalExecutionTimeInMillis"))}}
}
func AthenaResults(v any, firstPage bool, duration, bytes uint64) (QueryResult, *string) {
	rs := mapField(v, "ResultSet")
	columns := []QueryColumn{}
	for _, c := range array(mapField(mapField(rs, "ResultSetMetadata"), "ColumnInfo")) {
		name, ok := text(c, "Name")
		if !ok {
			name, _ = text(c, "Label")
		}
		columns = append(columns, QueryColumn{name, stringPtr(c, "Type")})
	}
	rows := [][]any{}
	for _, row := range array(mapField(rs, "Rows")) {
		cells := []any{}
		for _, c := range array(mapField(row, "Data")) {
			cells = append(cells, mapField(c, "VarCharValue"))
		}
		rows = append(rows, cells)
	}
	if firstPage && len(rows) > 0 && len(rows[0]) == len(columns) {
		header := true
		for i, c := range columns {
			s, ok := rows[0][i].(string)
			header = header && ok && s == c.Name
		}
		if header {
			rows = rows[1:]
		}
	}
	next := stringPtr(v, "NextToken")
	return QueryResult{columns, rows, QueryStats{duration, len(rows), &bytes}, next != nil}, next
}
func validateAthenaIdent(kind, v string) error {
	valid := v != "" && len(v) <= 256
	for _, c := range v {
		valid = valid && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_-.@:/", c))
	}
	if !valid {
		return invalid(fmt.Sprintf("invalid %s '%s'", kind, v))
	}
	return nil
}
func ValidateAthenaQueryID(q string) error {
	valid := q != "" && len(q) <= 64
	for _, c := range q {
		valid = valid && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-')
	}
	if !valid {
		return invalid(fmt.Sprintf("invalid query execution id '%s'", q))
	}
	return nil
}
func (s *Service) AthenaWorkgroups(ctx context.Context, a AccountRow, region *string) (AthenaWorkgroupsResponse, error) {
	v, e := s.RunJSON(ctx, a, region, []string{"athena", "list-work-groups"})
	if e != nil {
		return AthenaWorkgroupsResponse{}, e
	}
	groups := NormalizeAthenaWorkgroups(v)
	for i := 0; i < len(groups) && i < 20; i++ {
		if d, e := s.RunJSON(ctx, a, region, []string{"athena", "get-work-group", "--work-group", groups[i].Name}); e == nil {
			groups[i].OutputLocation = WorkgroupOutputLocation(d)
		}
	}
	return AthenaWorkgroupsResponse{groups}, nil
}
func (s *Service) AthenaDatabases(ctx context.Context, a AccountRow, q AthenaCatalogQuery) (AthenaDatabasesResponse, error) {
	catalog := "AwsDataCatalog"
	if q.Catalog != nil {
		catalog = *q.Catalog
	}
	if e := validateAthenaIdent("catalog", catalog); e != nil {
		return AthenaDatabasesResponse{}, e
	}
	v, e := s.RunJSON(ctx, a, q.Region, []string{"athena", "list-databases", "--catalog-name", catalog})
	if e != nil {
		return AthenaDatabasesResponse{}, e
	}
	return AthenaDatabasesResponse{NormalizeAthenaDatabases(v)}, nil
}
func (s *Service) AthenaTables(ctx context.Context, a AccountRow, q AthenaCatalogQuery) (AthenaTablesResponse, error) {
	catalog := "AwsDataCatalog"
	if q.Catalog != nil {
		catalog = *q.Catalog
	}
	if q.Database == nil {
		return AthenaTablesResponse{}, invalid("database is required")
	}
	for _, pair := range [][2]string{{"catalog", catalog}, {"database", *q.Database}} {
		if e := validateAthenaIdent(pair[0], pair[1]); e != nil {
			return AthenaTablesResponse{}, e
		}
	}
	v, e := s.RunJSON(ctx, a, q.Region, []string{"athena", "list-table-metadata", "--catalog-name", catalog, "--database-name", *q.Database})
	if e != nil {
		return AthenaTablesResponse{}, e
	}
	return AthenaTablesResponse{NormalizeAthenaTables(v)}, nil
}
func (s *Service) AthenaHistory(ctx context.Context, a AccountRow, q AthenaHistoryQuery) (AthenaHistoryResponse, error) {
	max := uint64(50)
	if q.Max != nil {
		max = *q.Max
	}
	if max < 1 {
		max = 1
	}
	if max > 50 {
		max = 50
	}
	args := []string{"athena", "list-query-executions", "--max-items", strconv.FormatUint(max, 10)}
	if q.Workgroup != nil && *q.Workgroup != "" {
		if e := validateAthenaIdent("workgroup", *q.Workgroup); e != nil {
			return AthenaHistoryResponse{}, e
		}
		args = append(args, "--work-group", *q.Workgroup)
	}
	v, e := s.RunJSON(ctx, a, q.Region, args)
	if e != nil {
		return AthenaHistoryResponse{}, e
	}
	ids := []string{}
	for _, id := range array(mapField(v, "QueryExecutionIds")) {
		if id, ok := id.(string); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return AthenaHistoryResponse{Executions: []AthenaExecution{}}, nil
	}
	if len(ids) > 50 {
		ids = ids[:50]
	}
	args = append([]string{"athena", "batch-get-query-execution", "--query-execution-ids"}, ids...)
	v, e = s.RunJSON(ctx, a, q.Region, args)
	if e != nil {
		return AthenaHistoryResponse{}, e
	}
	return AthenaHistoryResponse{NormalizeAthenaExecutions(v)}, nil
}
func (s *Service) StartAthena(ctx context.Context, a AccountRow, req AthenaQueryRequest, region *string) (AthenaStartedResponse, error) {
	sql := strings.TrimSpace(req.SQL)
	if sql == "" || len(sql) > 256*1024 {
		return AthenaStartedResponse{}, invalid("sql must be 1 byte .. 256 KiB")
	}
	if e := EnsureAthenaProdConfirmed(a.Environment, sql, req.Confirm, auth.RequestIsAgent(ctx)); e != nil {
		return AthenaStartedResponse{}, e
	}
	workgroup := trimmed(req.Workgroup)
	if workgroup != nil {
		if e := validateAthenaIdent("workgroup", *workgroup); e != nil {
			return AthenaStartedResponse{}, e
		}
	}
	output := trimmed(req.OutputLocation)
	if output != nil {
		if !strings.HasPrefix(*output, "s3://") {
			return AthenaStartedResponse{}, invalid("output_location must be an s3:// URI")
		}
	} else {
		wg := "primary"
		if workgroup != nil {
			wg = *workgroup
		}
		d, e := s.RunJSON(ctx, a, region, []string{"athena", "get-work-group", "--work-group", wg})
		if e != nil {
			return AthenaStartedResponse{}, e
		}
		if WorkgroupOutputLocation(d) == nil {
			return AthenaStartedResponse{}, invalid(fmt.Sprintf("workgroup '%s' has no query result location — pass output_location (s3://bucket/prefix/) or configure one on the workgroup", wg))
		}
	}
	args := []string{"athena", "start-query-execution", "--query-string", sql}
	if db := trimmed(req.Database); db != nil {
		if e := validateAthenaIdent("database", *db); e != nil {
			return AthenaStartedResponse{}, e
		}
		args = append(args, "--query-execution-context", "Database="+*db)
	}
	if workgroup != nil {
		args = append(args, "--work-group", *workgroup)
	}
	if output != nil {
		args = append(args, "--result-configuration", "OutputLocation="+*output)
	}
	v, e := s.RunJSON(ctx, a, region, args)
	if e != nil {
		return AthenaStartedResponse{}, e
	}
	id, ok := text(v, "QueryExecutionId")
	if !ok {
		return AthenaStartedResponse{}, core.Error{Kind: core.Upstream, Detail: "start-query-execution returned no QueryExecutionId"}
	}
	return AthenaStartedResponse{id}, nil
}
func (s *Service) AthenaStatus(ctx context.Context, a AccountRow, qid string, q AthenaStatusQuery) (AthenaQueryStatus, error) {
	if e := ValidateAthenaQueryID(qid); e != nil {
		return AthenaQueryStatus{}, e
	}
	var token *string
	if q.Token != nil && *q.Token != "" {
		token = q.Token
	}
	rawToken := ""
	nativeToken := false
	if token != nil {
		rawToken, nativeToken = NativeToken(*token)
	}
	max := uint32(1000)
	if q.Max != nil {
		max = *q.Max
	}
	if max < 1 {
		max = 1
	}
	if max > 1000 {
		max = 1000
	}
	if token == nil || nativeToken {
		t, e := s.NativeTarget(ctx, a, q.Region)
		if e != nil {
			return AthenaQueryStatus{}, e
		}
		if t != nil {
			status, e := s.nativeAthenaStatus(ctx, *t, qid, token, rawToken, max)
			if e == nil {
				s.touch(ctx, a.ID)
				return status, nil
			}
			if !NativeFallback(e) {
				return AthenaQueryStatus{}, e
			}
		}
	}
	if nativeToken {
		return AthenaQueryStatus{}, ForeignTokenError()
	}
	v, e := s.RunJSON(ctx, a, q.Region, []string{"athena", "get-query-execution", "--query-execution-id", qid})
	if e != nil {
		return AthenaQueryStatus{}, e
	}
	status := NormalizeAthenaStatus(v)
	if status.State == "SUCCEEDED" {
		args := []string{"athena", "get-query-results", "--query-execution-id", qid, "--max-items", strconv.FormatUint(uint64(max), 10)}
		if token != nil {
			args = append(args, "--starting-token", *token)
		}
		v, e = s.RunJSON(ctx, a, q.Region, args)
		if e != nil {
			return AthenaQueryStatus{}, e
		}
		result, next := AthenaResults(v, token == nil, status.Stats.ExecutionMS, status.Stats.DataScannedBytes)
		status.Result = &result
		status.NextToken = next
	}
	return status, nil
}
func (s *Service) nativeAthenaStatus(ctx context.Context, t NativeTarget, qid string, token *string, rawToken string, max uint32) (AthenaQueryStatus, error) {
	v, e := s.native.JSONCall(ctx, t, "athena", "AmazonAthena", "GetQueryExecution", map[string]any{"QueryExecutionId": qid})
	if e != nil {
		return AthenaQueryStatus{}, e
	}
	status := NormalizeAthenaStatus(v)
	if status.State == "SUCCEEDED" {
		input := map[string]any{"QueryExecutionId": qid, "MaxResults": max}
		if token != nil {
			input["NextToken"] = rawToken
		}
		v, e = s.native.JSONCall(ctx, t, "athena", "AmazonAthena", "GetQueryResults", input)
		if e != nil {
			return AthenaQueryStatus{}, e
		}
		if next, ok := text(v, "NextToken"); ok {
			v.(map[string]any)["NextToken"] = NativeTokenPrefix + next
		}
		result, next := AthenaResults(v, token == nil, status.Stats.ExecutionMS, status.Stats.DataScannedBytes)
		status.Result = &result
		status.NextToken = next
	}
	return status, nil
}
func (s *Service) CancelAthena(ctx context.Context, a AccountRow, qid string, region *string) error {
	if e := ValidateAthenaQueryID(qid); e != nil {
		return e
	}
	_, e := s.Run(ctx, a, region, []string{"athena", "stop-query-execution", "--query-execution-id", qid})
	return e
}
