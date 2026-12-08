package vault

import (
	"context"
	"database/sql"
)

// GraphProjector only receives derived persisted index rows from the host's
// authenticated Vault route. It never receives SQLite or filesystem authority.
type GraphProjector func(context.Context, GraphProjectionRows, GraphOpts) (*GraphPayload, error)

type GraphProjectionRows struct {
	Notes  []NoteSummary
	Edges  []EdgeRow
	Tags   []NoteTag
	Ghosts []LinkPair
}

func (s *Store) graphSnapshot(ctx context.Context, id int64, withGhosts bool) (GraphProjectionRows, error) {
	tx, err := s.pool.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return GraphProjectionRows{}, dbError("vault.graph_snapshot", err)
	}
	defer tx.Rollback()
	reader := Store{pool: s.pool, reader: tx}
	return reader.graphRows(ctx, id, withGhosts)
}

func (s *Store) graphRows(ctx context.Context, id int64, withGhosts bool) (rows GraphProjectionRows, err error) {
	rows.Notes, err = s.AllNotes(ctx, id)
	if err != nil {
		return rows, err
	}
	rows.Edges, err = s.AllEdges(ctx, id)
	if err != nil {
		return rows, err
	}
	rows.Tags, err = s.AllNoteTags(ctx, id)
	if err != nil {
		return rows, err
	}
	if withGhosts {
		rows.Ghosts, err = s.AllGhostEdges(ctx, id)
	}
	return rows, err
}

// The current host and the installed package break equal-degree ties
// differently on truncation. Use the worker only when even the pre-filter
// edge upper bound fits, including the optional synthetic edges.
func (r GraphProjectionRows) fitsUntruncatedGraph(opts GraphOpts) bool {
	budget := opts.EdgeBudget
	if budget == 0 {
		budget = 2_000_000
	}
	upper := uint64(len(r.Edges)) + uint64(len(r.Ghosts))
	if opts.Tags {
		upper += uint64(len(r.Tags))
	}
	return upper <= budget
}

func validGraphProjection(payload *GraphPayload, rows GraphProjectionRows) bool {
	if payload == nil || payload.Truncated {
		return false
	}
	n := len(payload.Paths)
	if n > len(rows.Notes)+len(rows.Tags)+len(rows.Ghosts) ||
		len(payload.Titles) != n || len(payload.Types) != n || len(payload.Services) != n || len(payload.Flags) != n ||
		len(payload.TagOff) != n+1 || payload.TagOff[0] != 0 ||
		uint64(payload.TagOff[n]) != uint64(len(payload.TagIDs)) ||
		len(payload.Edges)%2 != 0 {
		return false
	}
	for i := range n {
		if payload.TagOff[i+1] < payload.TagOff[i] ||
			int(payload.Types[i]) >= len(payload.TypeLabels) ||
			int(payload.Services[i]) >= len(payload.ServiceLabels) ||
			payload.Flags[i] & ^uint8(NodeGhost|NodeTag|NodeReserved) != 0 {
			return false
		}
	}
	for _, id := range payload.TagIDs {
		if int(id) >= len(payload.TagLabels) {
			return false
		}
	}
	for _, id := range payload.Edges {
		if uint64(id) >= uint64(n) {
			return false
		}
	}
	return true
}
