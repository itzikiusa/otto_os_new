package completion

import "github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"

func SnapshotFromGraph(graph model.SchemaGraph) model.SchemaSnapshot {
	s := model.SchemaSnapshot{Databases: []string{graph.Schema}, Objects: []model.ObjectSnap{}, Routines: []model.RoutineSnap{}}
	for _, t := range graph.Tables {
		pk, rest := []model.FieldSnap{}, []model.FieldSnap{}
		for _, c := range t.Columns {
			var ty *string
			if c.DataType != "" {
				v := c.DataType
				ty = &v
			}
			f := model.FieldSnap{Name: c.Name, Type: ty, Rank: model.RankPlain}
			if c.PrimaryKey {
				f.Rank = model.RankPK
				pk = append(pk, f)
			} else {
				rest = append(rest, f)
			}
		}
		kind := model.ObjTable
		if t.Kind == model.NodeView {
			kind = model.ObjView
		} else if t.Kind == model.NodeCollection {
			kind = model.ObjCollection
		}
		s.Objects = append(s.Objects, model.ObjectSnap{Name: t.Name, Kind: kind, Fields: append(pk, rest...)})
	}
	return s
}
