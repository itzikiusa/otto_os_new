package workgraph

import (
	"context"
	"database/sql"
	"sort"
)

func (r *Repo) FindBySources(ctx context.Context, workspace string, keys []SourceKey, artifact ArtifactKind) (map[SourceKey]SourceFound, error) {
	out := make(map[SourceKey]SourceFound, len(keys))
	wanted := map[SourceKey]bool{}
	ks := map[string]bool{}
	ss := map[string]bool{}
	for _, key := range keys {
		wanted[key] = true
		ks[string(key.Kind)] = true
		ss[key.SourceID] = true
	}
	kinds, sources := []string{}, []string{}
	for k := range ks {
		kinds = append(kinds, k)
	}
	for v := range ss {
		sources = append(sources, v)
	}
	sort.Strings(kinds)
	sort.Strings(sources)
	for offset := 0; offset < len(sources); offset += 400 {
		chunk := sources[offset:min(offset+400, len(sources))]
		args := []any{artifact, workspace}
		for _, k := range kinds {
			args = append(args, k)
		}
		for _, v := range chunk {
			args = append(args, v)
		}
		rows, e := r.reader.QueryContext(ctx, "SELECT "+itemColumns+",EXISTS(SELECT 1 FROM work_artifacts a WHERE a.work_item_id=work_items.id AND a.kind=?) FROM work_items WHERE workspace_id=? AND kind IN ("+marks(len(kinds))+") AND source_id IN ("+marks(len(chunk))+")", args...)
		if e != nil {
			return nil, dbError("find work items by source", e)
		}
		for rows.Next() {
			var has bool
			item, e := scanItem(tailScanner{rows, []any{&has}})
			if e != nil {
				rows.Close()
				return nil, dbError("find work items by source", e)
			}
			key := SourceKey{item.Kind, item.SourceID}
			if wanted[key] {
				out[key] = SourceFound{item, has}
			}
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, dbError("find work items by source", e)
		}
	}
	return out, nil
}

type tailScanner struct {
	row  scanner
	tail []any
}

func (s tailScanner) Scan(args ...any) error { return s.row.Scan(append(args, s.tail...)...) }
func (r *Repo) pendingApprovalCount(ctx context.Context, id string) (int64, error) {
	var n int64
	e := r.reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM work_approvals WHERE work_item_id=? AND status='pending'", id).Scan(&n)
	return n, dbError("count pending approvals", e)
}
func (r *Repo) pendingApprovalCounts(ctx context.Context, workspace string) (map[string]int64, error) {
	rows, e := r.reader.QueryContext(ctx, "SELECT work_item_id,COUNT(*) FROM work_approvals WHERE workspace_id=? AND status='pending' GROUP BY work_item_id", workspace)
	if e != nil {
		return nil, dbError("count pending approvals", e)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var n int64
		if e = rows.Scan(&id, &n); e != nil {
			return nil, dbError("count pending approvals", e)
		}
		out[id] = n
	}
	return out, dbError("count pending approvals", rows.Err())
}
func (r *Repo) ItemDetail(ctx context.Context, workspace, id string) (WorkItemDetail, error) {
	var d WorkItemDetail
	var e error
	d.WorkItem, e = r.GetItem(ctx, workspace, id)
	if e != nil {
		return d, e
	}
	d.Edges, e = r.EdgesForDetail(ctx, id)
	if e != nil {
		return d, e
	}
	d.Events, e = r.EventsFor(ctx, id, 200)
	if e != nil {
		return d, e
	}
	d.Artifacts, e = r.ArtifactsFor(ctx, id)
	if e != nil {
		return d, e
	}
	d.Approvals, e = r.ApprovalsFor(ctx, id)
	if e != nil {
		return d, e
	}
	d.PendingApprovals, e = r.pendingApprovalCount(ctx, id)
	d.NeedsApproval = d.PendingApprovals > 0
	return d, e
}
func (r *Repo) countBuckets(ctx context.Context, workspace, col string) ([]CountBucket, error) {
	return readList(ctx, r, "count buckets", "SELECT "+col+",COUNT(*) FROM work_items WHERE workspace_id=? GROUP BY "+col+" ORDER BY COUNT(*) DESC", func(row scanner) (CountBucket, error) {
		var v CountBucket
		e := row.Scan(&v.Key, &v.Count)
		return v, e
	}, workspace)
}
func (r *Repo) Summary(ctx context.Context, workspace string) (MissionSummary, error) {
	var s MissionSummary
	var active sql.NullInt64
	e := r.reader.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(cost_so_far),0.0),SUM(CASE WHEN status IN ('pending','running','waiting','blocked') THEN 1 ELSE 0 END) FROM work_items WHERE workspace_id=?", workspace).Scan(&s.Total, &s.TotalCost, &active)
	if e != nil {
		return s, dbError("work summary", e)
	}
	s.Active = active.Int64
	e = r.reader.QueryRowContext(ctx, "SELECT COUNT(DISTINCT a.work_item_id) FROM work_approvals a JOIN work_items i ON i.id=a.work_item_id WHERE a.workspace_id=? AND a.status='pending'", workspace).Scan(&s.NeedsApproval)
	if e != nil {
		return s, dbError("needs-approval count", e)
	}
	s.ByKind, e = r.countBuckets(ctx, workspace, "kind")
	if e != nil {
		return s, e
	}
	s.ByStatus, e = r.countBuckets(ctx, workspace, "status")
	if e != nil {
		return s, e
	}
	s.ByRisk, e = r.countBuckets(ctx, workspace, "risk_level")
	return s, e
}
func (r *Repo) Graph(ctx context.Context, workspace string, f MissionFilter) (GraphView, error) {
	g := GraphView{Nodes: []GraphNode{}, Edges: []GraphEdge{}}
	items, e := r.ListItems(ctx, workspace, f)
	if e != nil {
		return g, e
	}
	pending, e := r.pendingApprovalCounts(ctx, workspace)
	if e != nil {
		return g, e
	}
	ids := map[string]bool{}
	for _, it := range items {
		ids[it.ID] = true
		g.Nodes = append(g.Nodes, GraphNode{ID: it.ID, Kind: it.Kind, Title: it.Title, Status: it.Status, RiskLevel: it.RiskLevel, CostSoFar: it.CostSoFar, OwnerKind: it.OwnerKind, NeedsApproval: pending[it.ID] > 0})
	}
	for offset := 0; offset < len(items); offset += 500 {
		chunk := items[offset:min(offset+500, len(items))]
		args := []any{workspace}
		for _, it := range chunk {
			args = append(args, it.ID)
		}
		rows, e := r.reader.QueryContext(ctx, "SELECT from_item_id,to_item_id,relation FROM work_edges WHERE workspace_id=? AND from_item_id IN ("+marks(len(chunk))+")", args...)
		if e != nil {
			return g, dbError("list edges", e)
		}
		for rows.Next() {
			var edge GraphEdge
			if e = rows.Scan(&edge.FromItemID, &edge.ToItemID, &edge.Relation); e != nil {
				rows.Close()
				return g, dbError("list edges", e)
			}
			if ids[edge.FromItemID] && ids[edge.ToItemID] {
				if _, ok := ParseEdgeRelation(string(edge.Relation)); !ok {
					rows.Close()
					return g, internal("bad relation value '" + string(edge.Relation) + "'")
				}
				g.Edges = append(g.Edges, edge)
			}
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return g, dbError("list edges", e)
		}
	}
	return g, nil
}
