package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"otto/internal/serdejson"
	"otto/internal/usage/reportmodel"
)

// Typed usage rows retain production serde_json::Value's preserve_order map
// visitation. The public MonitorSink representation remains ordinary Go maps.
func parseValueRows(body string) ([]any, error) {
	out := []any{}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if _, err := serdejson.ParseValue([]byte(line)); err != nil {
			return nil, internal("parse clickhouse row: ", err)
		}
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.UseNumber()
		value, err := orderedValue(decoder)
		if err != nil {
			return nil, internal("parse clickhouse row: ", err)
		}
		out = append(out, value)
	}
	return out, nil
}
func orderedValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch v := token.(type) {
	case json.Number:
		return normalizeValue(v), nil
	case json.Delim:
		switch v {
		case '{':
			entries := []reportmodel.ObjectEntry{}
			for decoder.More() {
				key, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				value, err := orderedValue(decoder)
				if err != nil {
					return nil, err
				}
				entries = append(entries, reportmodel.ObjectEntry{Key: key.(string), Value: value})
			}
			_, err = decoder.Token()
			return reportmodel.NewOrderedObject(entries), err
		case '[':
			values := []any{}
			for decoder.More() {
				value, err := orderedValue(decoder)
				if err != nil {
					return nil, err
				}
				values = append(values, value)
			}
			_, err = decoder.Token()
			return values, err
		}
		return nil, fmt.Errorf("unexpected JSON delimiter")
	default:
		return v, nil
	}
}
func (c *ClickHouse) queryValues(ctx context.Context, sql string) ([]any, error) {
	body, err := c.post(ctx, sql+"\nFORMAT JSONEachRow", querySettings, 120*time.Second)
	if err != nil {
		return nil, err
	}
	return parseValueRows(body)
}
func (c *ClickHouse) queryValuesBackground(ctx context.Context, sql string, wake bool) ([]any, bool, error) {
	l, ran, err := c.acquire(ctx, false, wake, false)
	if err != nil || !ran {
		return nil, ran, err
	}
	defer l.Close()
	body, err := c.request(ctx, l.Endpoint, querySettings, sql+"\nFORMAT JSONEachRow", 120*time.Second, false)
	if err != nil {
		return nil, true, err
	}
	rows, err := parseValueRows(body)
	return rows, true, err
}
func (c *ClickHouse) queryValuesBatch(ctx context.Context, queries []string) ([][]any, error) {
	return c.queryBatch(ctx, queries, true)
}
