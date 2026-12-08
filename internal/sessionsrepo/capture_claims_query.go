package sessionsrepo

import (
	"context"
	"encoding/json"
)

// ClaimedProviderSessionIDs returns the durable claims among the supplied
// candidates, without restricting provider, workspace, archive or status. One
// JSON parameter keeps this a single indexed batch even for many candidates.
func (r *Repo) ClaimedProviderSessionIDs(ctx context.Context, candidates []string) ([]string, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(candidates)
	if err != nil {
		return nil, err
	}
	return r.strings(ctx, "sessions", "SELECT DISTINCT provider_session_id FROM sessions WHERE provider_session_id IN (SELECT value FROM json_each(?))", string(raw))
}
