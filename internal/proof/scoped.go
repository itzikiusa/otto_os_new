package proof

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
)

type WorkItemRef struct{ Kind, ID string }

func (r *Repository) ListPacksForWorkItems(ctx context.Context, workspace string, items []WorkItemRef) ([]Pack, error) {
	groups := map[string]map[string]bool{}
	for _, item := range items {
		if groups[item.Kind] == nil {
			groups[item.Kind] = map[string]bool{}
		}
		groups[item.Kind][item.ID] = true
	}
	kinds := []string{}
	for k := range groups {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	cols := strings.Split(packColumns, ",")
	for i := range cols {
		cols[i] = "p." + cols[i]
	}
	out := []Pack{}
	for _, kind := range kinds {
		ids := []string{}
		for id := range groups[kind] {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		raw, e := json.Marshal(ids)
		if e != nil {
			return nil, storageError("proof work items", e)
		}
		rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+strings.Join(cols, ",")+" FROM json_each(?2) AS j CROSS JOIN proof_packs p ON p.work_item_kind=?1 AND p.work_item_id=j.value WHERE +p.workspace_id=?3 AND p.archived_at IS NULL", kind, string(raw), workspace)
		if e != nil {
			return nil, storageError("list proof packs for work items", e)
		}
		for rows.Next() {
			p, e := scanPack(rows)
			if e != nil {
				rows.Close()
				return nil, e
			}
			out = append(out, p)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
	}
	return out, nil
}
func (r *Repository) ArtifactsMetaForPacks(ctx context.Context, ids []string) (map[string][]Artifact, error) {
	out := map[string][]Artifact{}
	for offset := 0; offset < len(ids); offset += 500 {
		chunk := ids[offset:min(offset+500, len(ids))]
		args := make([]any, len(chunk))
		marks := make([]string, len(chunk))
		for i, id := range chunk {
			args[i] = id
			marks[i] = "?"
		}
		rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+artifactMetaColumns+" FROM proof_artifacts WHERE proof_pack_id IN ("+strings.Join(marks, ",")+") ORDER BY proof_pack_id,created_at ASC", args...)
		if e != nil {
			return nil, storageError("proof artifact meta for packs", e)
		}
		for rows.Next() {
			a, e := scanArtifact(rows)
			if e != nil {
				rows.Close()
				return nil, e
			}
			out[a.ProofPackID] = append(out[a.ProofPackID], a)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
	}
	return out, nil
}
func (r *Repository) BadgeArtifacts(ctx context.Context, workspace string) (map[string][]Artifact, error) {
	cols := strings.Split(artifactMetaColumns, ",")
	for i, v := range cols {
		if v != "NULL" {
			cols[i] = "a." + v
		}
	}
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+strings.Join(cols, ",")+" FROM proof_packs p JOIN proof_artifacts a ON a.proof_pack_id=p.id WHERE p.workspace_id=? ORDER BY a.proof_pack_id,a.created_at ASC", workspace)
	if e != nil {
		return nil, storageError("proof badge artifacts", e)
	}
	defer rows.Close()
	out := map[string][]Artifact{}
	for rows.Next() {
		a, e := scanArtifact(rows)
		if e != nil {
			return nil, e
		}
		out[a.ProofPackID] = append(out[a.ProofPackID], a)
	}
	return out, rows.Err()
}
