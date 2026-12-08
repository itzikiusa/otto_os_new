package mcp

import (
	"bytes"
	"context"
	"encoding/json"

	"otto/internal/mcp/valuejson"
	"otto/internal/telemetry"
)

func (s *Service) projectCatalog(ctx context.Context, raw []any) []DiscoveredTool {
	if s.options.ProjectProviderCatalog != nil && ctx.Err() == nil {
		if catalog, ok := projectProviderCatalog(ctx, raw, s.options.ProjectProviderCatalog); ok {
			return catalog
		}
	}
	discovered := []DiscoveredTool{}
	for _, item := range raw {
		object := clientObject(item)
		name, ok := object["name"].(string)
		if ok {
			discovered = append(discovered, labeledProviderTool(name, toolText(object, "title"),
				toolText(object, "description"), toolValue(object, "inputSchema"), toolValue(object, "annotations")))
		}
	}
	return discovered
}

func toolText(object map[string]any, key string) *string {
	text, ok := object[key].(string)
	if !ok {
		return nil
	}
	return &text
}

func toolValue(object map[string]any, key string) any {
	if value, present := object[key]; present {
		return value
	}
	return map[string]any{}
}

func labeledProviderTool(name string, title, description *string, schema, annotations any) DiscoveredTool {
	text := ""
	if description != nil {
		text = *description
	}
	labels := LabelTool(name, text, annotations)
	return DiscoveredTool{
		Name: name, Title: title, Description: description, InputSchema: schema, Annotations: annotations,
		RiskLabel: labels.RiskLabel, InjectionRisk: labels.InjectionRisk, Mutating: labels.Mutating, SupportsDryRun: labels.SupportsDryRun,
	}
}

func projectProviderCatalog(ctx context.Context, raw []any, project func(context.Context, []byte) ([]byte, bool)) ([]DiscoveredTool, bool) {
	input := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		object := clientObject(item)
		if _, ok := object["name"].(string); !ok {
			continue
		}
		// CP7 has already admitted the configured caller and received these
		// definitions. Do not send server config, headers, args or other fields.
		fields := make(map[string]any, 5)
		for _, key := range [...]string{"name", "title", "description", "inputSchema", "annotations"} {
			if value, present := object[key]; present {
				if key == "title" || key == "description" {
					if _, ok := value.(string); !ok {
						continue
					}
				}
				fields[key] = value
			}
		}
		input = append(input, fields)
	}
	projected, ok := projectCatalogMetadata(ctx, input, project)
	if !ok {
		return nil, false
	}
	discovered := make([]DiscoveredTool, 0, len(input))
	for i, got := range projected {
		want := input[i]
		discovered = append(discovered, labeledProviderTool(*got.Name, got.Title, got.Description,
			toolValue(want, "inputSchema"), toolValue(want, "annotations")))
	}
	return discovered, true
}

type projectedCatalogTool struct {
	Name        *string         `json:"name"`
	Title       *string         `json:"title"`
	Description *string         `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	Annotations json.RawMessage `json:"annotations"`
}

func projectCatalogMetadata(ctx context.Context, input []map[string]any, project func(context.Context, []byte) ([]byte, bool)) ([]projectedCatalogTool, bool) {
	if len(input) == 0 {
		return nil, false
	}
	frame, err := valuejson.Marshal(map[string]any{"tools": input})
	if err != nil {
		return nil, false
	}
	finish := telemetry.StartClientSpan(ctx, "mcp.catalog.project")
	output, ok := project(ctx, frame)
	if !ok {
		return nil, false
	}
	var projected []projectedCatalogTool
	if err := json.Unmarshal(output, &projected); err != nil || len(projected) != len(input) {
		return nil, false
	}
	for i, got := range projected {
		want := input[i]
		schema, annotations := toolValue(want, "inputSchema"), toolValue(want, "annotations")
		if got.Name == nil || *got.Name != want["name"] ||
			!equalToolText(got.Title, toolText(want, "title")) ||
			!equalToolText(got.Description, toolText(want, "description")) ||
			!verifiedToolJSON(got.InputSchema, schema) || !verifiedToolJSON(got.Annotations, annotations) {
			return nil, false
		}
	}
	if finish != nil {
		finish("ok")
	}
	return projected, true
}

func equalToolText(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func verifiedToolJSON(got json.RawMessage, want any) bool {
	if len(got) == 0 {
		return false
	}
	raw, err := valuejson.Marshal(want)
	if err != nil {
		return false
	}
	// The worker uses encoding/json on RawMessage. Match that same escaping
	// and compaction with no lossy numeric reparse or null-to-empty coercion.
	expected, err := json.Marshal(json.RawMessage(raw))
	return err == nil && bytes.Equal(got, expected)
}
