// Package catalog projects provider tools for Otto's governed MCP registry.
package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

type Tool struct {
	Name        string          `json:"name"`
	Title       *string         `json:"title"`
	Description *string         `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	Annotations json.RawMessage `json:"annotations"`
}

func Project(input json.RawMessage) ([]Tool, error) {
	var request map[string]json.RawMessage
	if err := json.Unmarshal(input, &request); err != nil {
		return nil, fmt.Errorf("decode MCP catalog input: %w", err)
	}
	var advertised []json.RawMessage
	if err := json.Unmarshal(request["tools"], &advertised); err != nil || advertised == nil {
		return nil, errors.New("MCP catalog input requires a tools array")
	}
	rows := make([]Tool, 0, len(advertised))
	for _, raw := range advertised {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			continue
		}
		name := stringField(fields["name"])
		if name == nil {
			continue
		}
		rows = append(rows, Tool{
			Name:        *name,
			Title:       stringField(fields["title"]),
			Description: stringField(fields["description"]),
			InputSchema: objectDefault(fields["inputSchema"]),
			Annotations: objectDefault(fields["annotations"]),
		})
	}
	return rows, nil
}

func stringField(raw json.RawMessage) *string {
	if raw = bytes.TrimSpace(raw); len(raw) == 0 || raw[0] != '"' {
		return nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return &value
}

func objectDefault(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	return raw
}
