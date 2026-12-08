package mcp

import "context"

// ProjectSavedToolView projects metadata of already-authorized saved tools.
// The stored IDs, permission settings and activity state stay with the host.
func (s *Service) ProjectSavedToolView(ctx context.Context, serverEnabled bool, tools []Tool) []Tool {
	project := s.options.ProjectProviderCatalog
	if !serverEnabled || project == nil || ctx.Err() != nil {
		return tools
	}
	fields := make([]map[string]any, 0, len(tools))
	indices := make([]int, 0, len(tools))
	for i, tool := range tools {
		if !tool.Enabled {
			continue
		}
		metadata := map[string]any{
			"name": tool.Name, "title": nil, "description": nil,
			"inputSchema": tool.InputSchema, "annotations": tool.Annotations,
		}
		if tool.Title != nil {
			metadata["title"] = *tool.Title
		}
		if tool.Description != nil {
			metadata["description"] = *tool.Description
		}
		fields = append(fields, metadata)
		indices = append(indices, i)
	}
	projected, ok := projectCatalogMetadata(ctx, fields, project)
	if !ok {
		return tools
	}
	// Keep the original saved JSON values after validating their projection.
	view := append([]Tool(nil), tools...)
	for i, metadata := range projected {
		tool := &view[indices[i]]
		tool.Name, tool.Title, tool.Description = *metadata.Name, metadata.Title, metadata.Description
	}
	return view
}
