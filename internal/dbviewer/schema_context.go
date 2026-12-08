package dbviewer

import (
	"context"
	"fmt"
	"otto/internal/dbdrivers/model"
	"strings"
)

func nodeToSchema(node *string) string {
	if child := accessChild(node); child != nil {
		return *child
	}
	return ""
}
func (s *Service) SchemaSummary(ctx context.Context, id, user string, node *string, maxTables int) (string, error) {
	graph, e := s.SchemaGraph(ctx, id, user, nodeToSchema(node), maxTables)
	if e != nil {
		return "", e
	}
	var out strings.Builder
	for _, table := range graph.Tables {
		columns := make([]string, len(table.Columns))
		for i, column := range table.Columns {
			columns[i] = column.Name + " " + column.DataType
		}
		fmt.Fprintf(&out, "%s(%s)\n", table.Name, strings.Join(columns, ", "))
	}
	if out.Len() == 0 {
		return "(no tables introspected)", nil
	}
	return out.String(), nil
}
func (s *Service) SchemaContext(ctx context.Context, id, user string, node *string) (string, error) {
	graph, e := s.SchemaGraph(ctx, id, user, nodeToSchema(node), 300)
	if e != nil {
		return "", e
	}
	return formatSchemaContext(graph), nil
}
func formatSchemaContext(graph model.SchemaGraph) string {
	label := graph.Schema
	if strings.TrimSpace(label) == "" {
		label = "(default)"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# Database schema: %s\n%d table(s)/collection(s).", label, len(graph.Tables))
	if graph.Truncated {
		out.WriteString(" (list truncated — more tables exist than shown)")
	}
	if !graph.Relationships {
		out.WriteString(" (this engine exposes no foreign-key relationships)")
	}
	out.WriteString("\n\n")
	for _, table := range graph.Tables {
		fmt.Fprintf(&out, "## %s\n", table.Name)
		if len(table.Columns) == 0 {
			out.WriteString("(no columns introspected)\n\n")
			continue
		}
		for _, column := range table.Columns {
			flags := []string{}
			if column.PrimaryKey {
				flags = append(flags, "PK")
			}
			if column.ForeignKey {
				flags = append(flags, "FK")
			}
			if !column.Nullable {
				flags = append(flags, "NOT NULL")
			}
			suffix := ""
			if len(flags) > 0 {
				suffix = " [" + strings.Join(flags, ", ") + "]"
			}
			fmt.Fprintf(&out, "- %s %s%s\n", column.Name, column.DataType, suffix)
		}
		out.WriteByte('\n')
	}
	if len(graph.Edges) > 0 {
		out.WriteString("## Foreign keys\n")
		for _, edge := range graph.Edges {
			fmt.Fprintf(&out, "- %s(%s) -> %s.%s(%s)\n", edge.FromTable, strings.Join(edge.FromColumns, ", "), edge.ToSchema, edge.ToTable, strings.Join(edge.ToColumns, ", "))
		}
		out.WriteByte('\n')
	}
	return out.String()
}
