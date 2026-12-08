package sqlutil

import "github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"

type BulkRel struct {
	ID, Name string
	Kind     model.NodeKind
}
type BulkCol struct {
	Table, Name, DataType string
	Nullable, PrimaryKey  bool
}
type BulkFK struct {
	Table, Name, Column string
	RefSchema           *string
	RefTable, RefColumn string
}

func AssembleBulkGraph(schema string, rels []BulkRel, cols []BulkCol, pks [][2]string, fks []BulkFK, maxTables int) model.SchemaGraph {
	maxTables = max(0, maxTables)
	g := model.SchemaGraph{Schema: schema, Tables: []model.GraphTable{}, Edges: []model.GraphEdge{}, Relationships: true, Truncated: len(rels) > maxTables}
	kept := rels[:min(len(rels), maxTables)]
	names := map[string]bool{}
	for _, r := range kept {
		names[r.Name] = true
	}
	pk, fk := map[[2]string]bool{}, map[[2]string]bool{}
	for _, p := range pks {
		pk[p] = true
	}
	for _, f := range fks {
		fk[[2]string{f.Table, f.Column}] = true
	}
	byTable := map[string][]model.GraphColumn{}
	for _, c := range cols {
		if names[c.Table] {
			key := [2]string{c.Table, c.Name}
			byTable[c.Table] = append(byTable[c.Table], model.GraphColumn{Name: c.Name, DataType: c.DataType, Nullable: c.Nullable, PrimaryKey: c.PrimaryKey || pk[key], ForeignKey: fk[key]})
		}
	}
	for _, f := range fks {
		if !names[f.Table] {
			continue
		}
		n := len(g.Edges)
		if n > 0 && g.Edges[n-1].FromTable == f.Table && g.Edges[n-1].Name == f.Name {
			g.Edges[n-1].FromColumns = append(g.Edges[n-1].FromColumns, f.Column)
			g.Edges[n-1].ToColumns = append(g.Edges[n-1].ToColumns, f.RefColumn)
		} else {
			target := schema
			if f.RefSchema != nil {
				target = *f.RefSchema
			}
			g.Edges = append(g.Edges, model.GraphEdge{Name: f.Name, FromTable: f.Table, FromColumns: []string{f.Column}, ToSchema: target, ToTable: f.RefTable, ToColumns: []string{f.RefColumn}})
		}
	}
	for _, r := range kept {
		columns := byTable[r.Name]
		if columns == nil {
			columns = []model.GraphColumn{}
		}
		g.Tables = append(g.Tables, model.GraphTable{ID: r.ID, Schema: schema, Name: r.Name, Kind: r.Kind, Columns: columns})
		delete(byTable, r.Name)
	}
	return g
}
