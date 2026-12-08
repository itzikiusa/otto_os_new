package mcphttp

import (
	"errors"
	"otto/internal/httpjson"
	"strconv"
	"strings"
)

type queryValues map[string]string

func query(c *call, known ...string) (queryValues, error) {
	values := queryValues{}
	set := map[string]bool{}
	for _, key := range known {
		set[key] = true
	}
	for _, pair := range strings.Split(c.r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		key, value, _ := strings.Cut(pair, "=")
		key, value = formDecode(key), formDecode(value)
		if !set[key] {
			continue
		}
		if _, ok := values[key]; ok {
			return nil, queryFailure(c, "duplicate field `"+key+"`")
		}
		values[key] = value
	}
	return values, nil
}
func queryFailure(c *call, detail string) error {
	httpjson.Text(c.w, 400, "Failed to deserialize query string: "+detail)
	return alreadyWritten
}
func (q queryValues) optional(key string) *string {
	value, ok := q[key]
	if !ok {
		return nil
	}
	return &value
}
func (q queryValues) integer(c *call, key string, fallback int64) (int64, error) {
	text := q.optional(key)
	if text == nil {
		return fallback, nil
	}
	value, err := strconv.ParseInt(*text, 10, 64)
	if err == nil {
		return value, nil
	}
	detail := "invalid digit found in string"
	if *text == "" {
		detail = "cannot parse integer from empty string"
	} else if errors.Is(err, strconv.ErrRange) {
		detail = "number too large to fit in target type"
		if strings.HasPrefix(*text, "-") {
			detail = "number too small to fit in target type"
		}
	}
	return 0, queryFailure(c, key+": "+detail)
}
func (q queryValues) boolean(c *call, key string) (bool, error) {
	text := q.optional(key)
	if text == nil || *text == "false" {
		return false, nil
	}
	if *text == "true" {
		return true, nil
	}
	return false, queryFailure(c, key+": provided string was not `true` or `false`")
}
