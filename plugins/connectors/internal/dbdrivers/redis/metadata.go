package redis

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func globEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`*?[]\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
func one(ctx context.Context, c *connection, parts ...string) (value, error) {
	v, e := c.pipeline(ctx, [][][]byte{command(parts...)})
	if e != nil {
		return value{}, e
	}
	if e = v[0].serverError(); e != nil {
		return value{}, e
	}
	return v[0].unwrap(), nil
}
func scanParts(v value) (uint64, []value, error) {
	v = v.unwrap()
	if v.kind != '*' || len(v.items) != 2 {
		return 0, nil, errFraming
	}
	cursor, ok := v.items[0].stringValue()
	if !ok {
		if n, yes := v.items[0].integer(); yes {
			cursor = strconv.FormatInt(n, 10)
		} else {
			return 0, nil, errFraming
		}
	}
	n, e := strconv.ParseUint(cursor, 10, 64)
	if e != nil {
		return 0, nil, errFraming
	}
	items := v.items[1].unwrap()
	if items.kind != '*' {
		return 0, nil, errFraming
	}
	return n, items.items, nil
}

const scanMaxRounds = 24

func scanKeys(ctx context.Context, c *connection, pattern *string, cap int) ([]string, bool, error) {
	cursor := uint64(0)
	keys := []string{}
	count, maxRounds := "200", scanMaxRounds
	if pattern != nil {
		count, maxRounds = "500", 16
	}
	deadline := time.Now().Add(750 * time.Millisecond)
	for round := 0; round < maxRounds; round++ {
		p := []string{"SCAN", strconv.FormatUint(cursor, 10)}
		if pattern != nil {
			p = append(p, "MATCH", *pattern)
		}
		p = append(p, "COUNT", count)
		v, e := one(ctx, c, p...)
		if e != nil {
			return nil, false, e
		}
		next, batch, e := scanParts(v)
		if e != nil {
			return nil, false, e
		}
		for _, item := range batch {
			s, ok := item.stringValue()
			if !ok || !utf8.ValidString(s) {
				return nil, false, fmt.Errorf("redis: SCAN key is not valid UTF-8")
			}
			keys = append(keys, s)
		}
		cursor = next
		if len(keys) >= cap {
			return keys[:cap], true, nil
		}
		if cursor == 0 {
			return keys, false, nil
		}
		if time.Now().After(deadline) {
			break
		}
	}
	return keys, true, nil
}
func keyHeader(ctx context.Context, c *connection, key string) (string, int64, *string) {
	values, e := c.pipeline(ctx, [][][]byte{command("TYPE", key), command("TTL", key), command("OBJECT", "ENCODING", key)})
	if e != nil {
		return "unknown", -2, nil
	}
	ty, ok := values[0].stringValue()
	if !ok {
		ty = "unknown"
	}
	ttl, ok := values[1].integer()
	if !ok {
		ttl = -2
	}
	encoding, ok := values[2].stringValue()
	if !ok {
		return ty, ttl, nil
	}
	return ty, ttl, &encoding
}
func lengthCommand(ty string) string {
	switch ty {
	case "string":
		return "STRLEN"
	case "list":
		return "LLEN"
	case "hash":
		return "HLEN"
	case "set":
		return "SCARD"
	case "zset":
		return "ZCARD"
	case "stream":
		return "XLEN"
	}
	return ""
}
func rangeCommand(key, ty string) []string {
	switch ty {
	case "string":
		return []string{"GETRANGE", key, "0", "1048575"}
	case "list":
		return []string{"LRANGE", key, "0", "50"}
	case "zset":
		return []string{"ZRANGE", key, "0", "50", "WITHSCORES"}
	case "stream":
		return []string{"XRANGE", key, "-", "+", "COUNT", "50"}
	case "ReJSON-RL":
		return []string{"JSON.GET", key}
	case "TSDB-TYPE":
		return []string{"TS.GET", key}
	}
	return nil
}
func lengthPreview(ctx context.Context, c *connection, key, ty string) (*int64, any) {
	lenCmd := lengthCommand(ty)
	rangeCmd := rangeCommand(key, ty)
	if lenCmd != "" && rangeCmd != nil {
		values, e := c.pipeline(ctx, [][][]byte{command(lenCmd, key), command(rangeCmd...)})
		if e != nil {
			return nil, nil
		}
		var length *int64
		if n, ok := values[0].integer(); ok {
			length = &n
		}
		return length, valueJSON(values[1])
	}
	var length *int64
	if lenCmd != "" {
		v, e := one(ctx, c, lenCmd, key)
		if e == nil {
			if n, ok := v.integer(); ok {
				length = &n
			}
		}
	}
	if ty == "hash" || ty == "set" {
		return length, scanPreview(ctx, c, key, ty == "hash")
	}
	if rangeCmd != nil {
		v, e := one(ctx, c, rangeCmd...)
		if e == nil {
			if ty == "ReJSON-RL" {
				return length, model.CapCell(valueJSON(v))
			}
			return length, valueJSON(v)
		}
	}
	return length, nil
}
func scanPreview(ctx context.Context, c *connection, key string, pairs bool) any {
	cursor := uint64(0)
	cmd := "SSCAN"
	want := 50
	if pairs {
		cmd = "HSCAN"
		want = 100
	}
	items := []value{}
	for round := 0; round < scanMaxRounds; round++ {
		v, e := one(ctx, c, cmd, key, strconv.FormatUint(cursor, 10), "COUNT", "200")
		if e != nil {
			return nil
		}
		next, batch, e := scanParts(v)
		if e != nil {
			return nil
		}
		items = append(items, batch...)
		cursor = next
		if cursor == 0 || len(items) >= want {
			break
		}
	}
	return previewItems(items, pairs)
}

func previewItems(items []value, pairs bool) any {
	if pairs {
		out := map[string]any{}
		for i := 0; i+1 < len(items) && i < 100; i += 2 {
			out[jsonKey(valueJSON(items[i]))] = valueJSON(items[i+1])
		}
		return out
	}
	out := make([]any, 0, min(50, len(items)))
	for _, item := range items[:min(50, len(items))] {
		out = append(out, valueJSON(item))
	}
	return out
}
func jsonKey(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}
func valueJSON(v value) any {
	v = v.unwrap()
	switch v.kind {
	case '_':
		return nil
	case ':':
		n, _ := strconv.ParseInt(string(v.text), 10, 64)
		return model.I64ToJSON(n)
	case ',':
		f, _ := strconv.ParseFloat(string(v.text), 64)
		if math.IsNaN(f) {
			return "nan"
		}
		if math.IsInf(f, 1) {
			return "inf"
		}
		if math.IsInf(f, -1) {
			return "-inf"
		}
		return f
	case '#':
		return string(v.text) == "t"
	case '-', '!':
		return "(error) " + serverErrorDisplay(string(v.text))
	case '*', '~', '>':
		out := make([]any, 0, len(v.items))
		for _, item := range v.items {
			out = append(out, valueJSON(item))
		}
		return out
	case '%':
		out := map[string]any{}
		for i := 0; i+1 < len(v.items); i += 2 {
			out[jsonKey(valueJSON(v.items[i]))] = valueJSON(v.items[i+1])
		}
		return out
	default:
		if !utf8.Valid(v.text) {
			return base64.StdEncoding.EncodeToString(v.text)
		}
		return string(v.text)
	}
}
func infoField(info, field string) *string {
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		if s, ok := strings.CutPrefix(line, field+":"); ok {
			v := strings.TrimSpace(s)
			return &v
		}
	}
	return nil
}
