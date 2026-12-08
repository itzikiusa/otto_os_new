package workgraph

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func (r *Repo) AddEdge(ctx context.Context, workspace, from, to string, relation EdgeRelation) (WorkEdge, error) {
	_, e := r.write(ctx, "add work edge", "INSERT OR IGNORE INTO work_edges(id,workspace_id,from_item_id,to_item_id,relation,created_at) VALUES(?,?,?,?,?,?)", core.NewID(), workspace, from, to, relation, chronotime.Now().RFC3339())
	if e != nil {
		return WorkEdge{}, e
	}
	v, e := scanEdge(r.reader.QueryRowContext(ctx, "SELECT id,workspace_id,from_item_id,to_item_id,relation,created_at FROM work_edges WHERE from_item_id=? AND to_item_id=? AND relation=?", from, to, relation))
	return v, dbError("get work edge", e)
}
func (r *Repo) EdgesForDetail(ctx context.Context, id string) ([]EdgeView, error) {
	return readList(ctx, r, "list edges for item", "SELECT e.relation,'out',i.id,i.kind,i.title,i.status FROM work_edges e JOIN work_items i ON i.id=e.to_item_id WHERE e.from_item_id=? UNION ALL SELECT e.relation,'in',i.id,i.kind,i.title,i.status FROM work_edges e JOIN work_items i ON i.id=e.from_item_id WHERE e.to_item_id=?", scanEdgeView, id, id)
}
