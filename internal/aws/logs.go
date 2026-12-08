package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/core"
	"strconv"
	"strings"
	"unicode"
)

const LogPageDefault = 200
const LogPageCap = 1000
const InsightsLimitCap = 10000
const InsightsMaxRangeMS int64 = 31 * 24 * 3600 * 1000
const InsightsMaxGroups = 50

type LogGroup struct {
	Name          string  `json:"name"`
	ARN           *string `json:"arn,omitempty"`
	CreatedMS     *int64  `json:"created_ms,omitempty"`
	RetentionDays *int64  `json:"retention_days,omitempty"`
	StoredBytes   *uint64 `json:"stored_bytes,omitempty"`
	Class         *string `json:"class,omitempty"`
}
type LogGroupsResponse struct {
	Groups    []LogGroup `json:"groups"`
	NextToken *string    `json:"next_token,omitempty"`
}
type LogStream struct {
	Name         string  `json:"name"`
	CreatedMS    *int64  `json:"created_ms,omitempty"`
	FirstEventMS *int64  `json:"first_event_ms,omitempty"`
	LastEventMS  *int64  `json:"last_event_ms,omitempty"`
	StoredBytes  *uint64 `json:"stored_bytes,omitempty"`
}
type LogStreamsResponse struct {
	Streams   []LogStream `json:"streams"`
	NextToken *string     `json:"next_token,omitempty"`
}
type LogEvent struct {
	ID            string `json:"id"`
	Stream        string `json:"stream"`
	Timestamp     int64  `json:"timestamp"`
	IngestionTime *int64 `json:"ingestion_time,omitempty"`
	Message       string `json:"message"`
}
type LogEventsResponse struct {
	Events    []LogEvent `json:"events"`
	NextToken *string    `json:"next_token,omitempty"`
}
type LogGroupsQuery struct {
	Prefix *string `json:"prefix"`
	Token  *string `json:"token"`
	Max    *uint32 `json:"max"`
	Region *string `json:"region"`
}
type LogStreamsQuery struct {
	Group  string  `json:"group"`
	Prefix *string `json:"prefix"`
	Token  *string `json:"token"`
	Max    *uint32 `json:"max"`
	Region *string `json:"region"`
}
type LogEventsQuery struct {
	Group   string  `json:"group"`
	Streams *string `json:"streams"`
	Pattern *string `json:"pattern"`
	Start   *int64  `json:"start"`
	End     *int64  `json:"end"`
	Token   *string `json:"token"`
	Max     *uint32 `json:"max"`
	Region  *string `json:"region"`
}
type InsightsRequest struct {
	Groups []string `json:"groups"`
	Query  string   `json:"query"`
	Start  int64    `json:"start"`
	End    int64    `json:"end"`
	Limit  *uint32  `json:"limit"`
}
type InsightsStartedResponse struct {
	QueryID string `json:"query_id"`
}
type InsightsResultsResponse struct {
	Status         string      `json:"status"`
	Done           bool        `json:"done"`
	Result         QueryResult `json:"result"`
	RecordsMatched *float64    `json:"records_matched,omitempty"`
	RecordsScanned *float64    `json:"records_scanned,omitempty"`
	BytesScanned   *float64    `json:"bytes_scanned,omitempty"`
}

func ValidateLogGroup(g string) error {
	valid := g != "" && len(g) <= 512
	for _, c := range g {
		valid = valid && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-/#", c))
	}
	if !valid {
		return invalid(fmt.Sprintf("invalid log group name '%s' — pick one from the log group list", g))
	}
	return nil
}
func noControl(label, v string, max int) error {
	if len(v) > max || strings.ContainsFunc(v, func(c rune) bool { return unicode.IsControl(c) && c != '\t' }) {
		return invalid(fmt.Sprintf("%s must be at most %d chars without control characters", label, max))
	}
	return nil
}
func ParseLogStreams(raw *string) ([]string, error) {
	value := ""
	if raw != nil {
		value = *raw
	}
	list := []string{}
	for _, s := range strings.Split(value, ",") {
		if s = strings.TrimSpace(s); s != "" {
			list = append(list, s)
		}
	}
	if len(list) > 100 {
		return nil, invalid("at most 100 log streams per request — narrow the selection")
	}
	for _, s := range list {
		if len(s) > 512 || strings.ContainsAny(s, ":*") || strings.ContainsFunc(s, unicode.IsControl) {
			return nil, invalid(fmt.Sprintf("invalid log stream name '%s'", s))
		}
	}
	return list, nil
}
func ValidateInsights(req InsightsRequest) error {
	if len(req.Groups) == 0 {
		return invalid("pick at least one log group for the Insights query")
	}
	if len(req.Groups) > InsightsMaxGroups {
		return invalid("Insights queries take at most 50 log groups")
	}
	for _, g := range req.Groups {
		if e := ValidateLogGroup(g); e != nil {
			return e
		}
	}
	if strings.TrimSpace(req.Query) == "" {
		return invalid("the Insights query is empty — e.g. `fields @timestamp, @message | sort @timestamp desc | limit 100`")
	}
	if e := noControl("query", strings.NewReplacer("\n", " ", "\r", " ").Replace(req.Query), 10000); e != nil {
		return e
	}
	if req.End <= req.Start {
		return invalid("the time range is empty — the end must be after the start")
	}
	if uint64(req.End)-uint64(req.Start) > uint64(InsightsMaxRangeMS) {
		return invalid("the Insights time range is capped at 31 days — narrow it (every scanned byte is billed)")
	}
	return nil
}
func ValidateInsightsQueryID(q string) error {
	valid := q != "" && len(q) <= 256
	for _, c := range q {
		valid = valid && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-')
	}
	if !valid {
		return invalid(fmt.Sprintf("invalid Insights query id '%s'", q))
	}
	return nil
}
func numericI64(v any) *int64 {
	var n int64
	switch x := v.(type) {
	case json.Number:
		if string(x) == "-0" || strings.ContainsAny(string(x), ".eE") {
			return nil
		}
		v, e := strconv.ParseInt(string(x), 10, 64)
		if e != nil {
			return nil
		}
		n = v
	case int64:
		n = x
	case int:
		n = int64(x)
	case uint64:
		if x > math.MaxInt64 {
			return nil
		}
		n = int64(x)
	default:
		return nil
	}
	return &n
}
func nextLogToken(v any) *string {
	p := stringPtr(v, "NextToken")
	if p == nil {
		p = stringPtr(v, "nextToken")
	}
	if p != nil && *p == "" {
		return nil
	}
	return p
}
func NormalizeLogGroups(v any) LogGroupsResponse {
	groups := []LogGroup{}
	for _, g := range array(mapField(v, "logGroups")) {
		if name, ok := text(g, "logGroupName"); ok {
			groups = append(groups, LogGroup{name, stringPtr(g, "arn"), numericI64(mapField(g, "creationTime")), numericI64(mapField(g, "retentionInDays")), numericU64(mapField(g, "storedBytes")), stringPtr(g, "logGroupClass")})
		}
	}
	return LogGroupsResponse{groups, nextLogToken(v)}
}
func NormalizeLogStreams(v any) LogStreamsResponse {
	streams := []LogStream{}
	for _, s := range array(mapField(v, "logStreams")) {
		if name, ok := text(s, "logStreamName"); ok {
			streams = append(streams, LogStream{name, numericI64(mapField(s, "creationTime")), numericI64(mapField(s, "firstEventTimestamp")), numericI64(mapField(s, "lastEventTimestamp")), numericU64(mapField(s, "storedBytes"))})
		}
	}
	return LogStreamsResponse{streams, nextLogToken(v)}
}
func NormalizeLogEvents(v any) LogEventsResponse {
	events := []LogEvent{}
	for _, e := range array(mapField(v, "events")) {
		timestamp := numericI64(mapField(e, "timestamp"))
		if timestamp == nil {
			continue
		}
		stream := strDefault(e, "logStreamName", "")
		id := strDefault(e, "eventId", stream+":"+strconv.FormatInt(*timestamp, 10))
		events = append(events, LogEvent{id, stream, *timestamp, numericI64(mapField(e, "ingestionTime")), strDefault(e, "message", "")})
	}
	return LogEventsResponse{events, nextLogToken(v)}
}
func numericF64(v any) *float64 {
	var n float64
	switch x := v.(type) {
	case json.Number:
		f, e := strconv.ParseFloat(string(x), 64)
		if e != nil {
			return nil
		}
		n = f
	case float64:
		n = x
	case int:
		n = float64(x)
	case uint64:
		n = float64(x)
	case int64:
		n = float64(x)
	default:
		return nil
	}
	return &n
}
func floatToU64(v float64) uint64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= float64(^uint64(0)) {
		return ^uint64(0)
	}
	return uint64(v)
}
func NormalizeInsights(v any) InsightsResultsResponse {
	status := strDefault(v, "status", "Unknown")
	done := status == "Complete" || status == "Failed" || status == "Cancelled" || status == "Timeout"
	raw := [][]any{}
	columns := []QueryColumn{}
	seen := map[string]bool{}
	for _, r := range array(mapField(v, "results")) {
		if row, ok := r.([]any); ok {
			raw = append(raw, row)
			for _, cell := range row {
				if field, ok := text(cell, "field"); ok && field != "@ptr" && !seen[field] {
					seen[field] = true
					columns = append(columns, QueryColumn{Name: field})
				}
			}
		}
	}
	rows := [][]any{}
	for _, rawRow := range raw {
		row := make([]any, len(columns))
		for i, col := range columns {
			for _, cell := range rawRow {
				if field, ok := text(cell, "field"); ok && field == col.Name {
					row[i] = mapField(cell, "value")
					break
				}
			}
		}
		rows = append(rows, row)
	}
	stats := mapField(v, "statistics")
	bytes := numericF64(mapField(stats, "bytesScanned"))
	var read *uint64
	if bytes != nil {
		n := floatToU64(*bytes)
		read = &n
	}
	return InsightsResultsResponse{status, done, QueryResult{columns, rows, QueryStats{RowCount: len(rows), BytesRead: read}, false}, numericF64(mapField(stats, "recordsMatched")), numericF64(mapField(stats, "recordsScanned")), bytes}
}
func logPage(max *uint32) int {
	n := uint32(LogPageDefault)
	if max != nil {
		n = *max
	}
	if n < 1 {
		n = 1
	}
	if n > LogPageCap {
		n = LogPageCap
	}
	return int(n)
}
func (s *Service) LogGroups(ctx context.Context, a AccountRow, q LogGroupsQuery) (LogGroupsResponse, error) {
	args := []string{"logs", "describe-log-groups", "--max-items", strconv.Itoa(logPage(q.Max))}
	if prefix := trimmed(q.Prefix); prefix != nil {
		if e := ValidateLogGroup(*prefix); e != nil {
			return LogGroupsResponse{}, e
		}
		args = append(args, "--log-group-name-prefix", *prefix)
	}
	if q.Token != nil && *q.Token != "" {
		args = append(args, "--starting-token", *q.Token)
	}
	v, e := s.RunJSON(ctx, a, q.Region, args)
	if e != nil {
		return LogGroupsResponse{}, e
	}
	return NormalizeLogGroups(v), nil
}
func (s *Service) LogStreams(ctx context.Context, a AccountRow, q LogStreamsQuery) (LogStreamsResponse, error) {
	if e := ValidateLogGroup(q.Group); e != nil {
		return LogStreamsResponse{}, e
	}
	args := []string{"logs", "describe-log-streams", "--log-group-name", q.Group, "--max-items", strconv.Itoa(logPage(q.Max))}
	prefix := trimmed(q.Prefix)
	if prefix == nil {
		args = append(args, "--order-by", "LastEventTime", "--descending")
	} else {
		if e := noControl("stream prefix", *prefix, 512); e != nil {
			return LogStreamsResponse{}, e
		}
		args = append(args, "--log-stream-name-prefix", *prefix)
	}
	if q.Token != nil && *q.Token != "" {
		args = append(args, "--starting-token", *q.Token)
	}
	v, e := s.RunJSON(ctx, a, q.Region, args)
	if e != nil {
		return LogStreamsResponse{}, e
	}
	return NormalizeLogStreams(v), nil
}
func (s *Service) FilterLogEvents(ctx context.Context, a AccountRow, q LogEventsQuery) (LogEventsResponse, error) {
	if e := ValidateLogGroup(q.Group); e != nil {
		return LogEventsResponse{}, e
	}
	streams, e := ParseLogStreams(q.Streams)
	if e != nil {
		return LogEventsResponse{}, e
	}
	if q.Start != nil && q.End != nil && *q.End < *q.Start {
		return LogEventsResponse{}, invalid("the time range is empty — the end must be after the start")
	}
	pattern := trimmed(q.Pattern)
	if pattern != nil {
		if e := noControl("filter pattern", *pattern, 1024); e != nil {
			return LogEventsResponse{}, e
		}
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
	if token == nil || nativeToken {
		target, e := s.NativeTarget(ctx, a, q.Region)
		if e != nil {
			return LogEventsResponse{}, e
		}
		if target != nil {
			input := map[string]any{"logGroupName": q.Group}
			if len(streams) > 0 {
				input["logStreamNames"] = streams
			}
			if pattern != nil {
				input["filterPattern"] = *pattern
			}
			if q.Start != nil {
				input["startTime"] = *q.Start
			}
			if q.End != nil {
				input["endTime"] = *q.End
			}
			if token != nil {
				input["nextToken"] = rawToken
			}
			v, e := s.native.FilterLogEvents(ctx, *target, input, logPage(q.Max))
			if e == nil {
				s.touch(ctx, a.ID)
				return NormalizeLogEvents(v), nil
			}
			if !NativeFallback(e) {
				return LogEventsResponse{}, e
			}
		}
	}
	if nativeToken {
		return LogEventsResponse{}, ForeignTokenError()
	}
	args := []string{"logs", "filter-log-events", "--log-group-name", q.Group, "--max-items", strconv.Itoa(logPage(q.Max))}
	if len(streams) > 0 {
		args = append(args, "--log-stream-names")
		args = append(args, streams...)
	}
	if pattern != nil {
		args = append(args, "--filter-pattern", *pattern)
	}
	if q.Start != nil {
		args = append(args, "--start-time", strconv.FormatInt(*q.Start, 10))
	}
	if q.End != nil {
		args = append(args, "--end-time", strconv.FormatInt(*q.End, 10))
	}
	if token != nil {
		args = append(args, "--starting-token", *token)
	}
	v, e := s.RunJSON(ctx, a, q.Region, args)
	if e != nil {
		return LogEventsResponse{}, e
	}
	return NormalizeLogEvents(v), nil
}
func (s *Service) StartInsights(ctx context.Context, a AccountRow, req InsightsRequest, region *string) (InsightsStartedResponse, error) {
	if e := ValidateInsights(req); e != nil {
		return InsightsStartedResponse{}, e
	}
	start, end := req.Start/1000, req.End/1000
	if end < start+1 {
		end = start + 1
	}
	limit := uint32(1000)
	if req.Limit != nil {
		limit = *req.Limit
	}
	if limit < 1 {
		limit = 1
	}
	if limit > InsightsLimitCap {
		limit = InsightsLimitCap
	}
	args := append([]string{"logs", "start-query", "--log-group-names"}, req.Groups...)
	args = append(args, "--start-time", strconv.FormatInt(start, 10), "--end-time", strconv.FormatInt(end, 10), "--query-string", req.Query, "--limit", strconv.FormatUint(uint64(limit), 10))
	v, e := s.RunJSON(ctx, a, region, args)
	if e != nil {
		return InsightsStartedResponse{}, e
	}
	id, ok := text(v, "queryId")
	if !ok {
		return InsightsStartedResponse{}, core.Error{Kind: core.Upstream, Detail: "logs start-query returned no queryId"}
	}
	return InsightsStartedResponse{id}, nil
}
func (s *Service) InsightsResults(ctx context.Context, a AccountRow, qid string, region *string) (InsightsResultsResponse, error) {
	if e := ValidateInsightsQueryID(qid); e != nil {
		return InsightsResultsResponse{}, e
	}
	target, e := s.NativeTarget(ctx, a, region)
	if e != nil {
		return InsightsResultsResponse{}, e
	}
	if target != nil {
		v, e := s.native.JSONCall(ctx, *target, "logs", "Logs_20140328", "GetQueryResults", map[string]any{"queryId": qid})
		if e == nil {
			s.touch(ctx, a.ID)
			return NormalizeInsights(v), nil
		}
		if !NativeFallback(e) {
			return InsightsResultsResponse{}, e
		}
	}
	v, e := s.RunJSON(ctx, a, region, []string{"logs", "get-query-results", "--query-id", qid})
	if e != nil {
		return InsightsResultsResponse{}, e
	}
	return NormalizeInsights(v), nil
}
func (s *Service) StopInsights(ctx context.Context, a AccountRow, qid string, region *string) error {
	if e := ValidateInsightsQueryID(qid); e != nil {
		return e
	}
	_, e := s.Run(ctx, a, region, []string{"logs", "stop-query", "--query-id", qid})
	return e
}
