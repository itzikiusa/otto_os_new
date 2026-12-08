package memory

import "context"

// SearchKeywordRows exposes the local repository search used by the source
// palette, even when the optional remote Memory backend is selected. It does
// not run FTS/remote queries, rank by access usage or enqueue access writes.
// The borrowing caller owns request cancellation and joins before Store closes.
func (s *Service) SearchKeywordRows(ctx context.Context, workspace, query string, viewer *string, limit int) ([]Memory, error) {
	if limit <= 0 {
		limit = 50
	}
	return s.searchKeyword(ctx, workspace, query, searchFilter{viewer: viewer, limit: limit})
}
