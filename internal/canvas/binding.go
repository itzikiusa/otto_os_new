package canvas

import "otto/internal/state"

// UsesStore reports the borrowed selected state authority, not liveness.
func (r *Repo) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && store.Reader != nil && store.Writer != nil && r.store == store && r.reader != nil
}
