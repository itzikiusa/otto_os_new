package settings

import (
	"context"
	"database/sql"
	"fmt"

	"otto/internal/core"
)

// FirstPartyDistributionKey matches crates/otto-state/src/settings.rs
// (`FIRST_PARTY_DISTRIBUTION_KEY`) for durable Full/Basic profile choices.
const FirstPartyDistributionKey = "first_party_distribution_v1"

var canonicalFirstPartySlugSet = map[string]struct{}{
	"agents":          {},
	"api":             {},
	"aws":             {},
	"browser":         {},
	"ci":              {},
	"connectors":      {},
	"containers":      {},
	"git":             {},
	"home":            {},
	"ide":             {},
	"insights":        {},
	"kubernetes":      {},
	"mcp":             {},
	"personal-agents": {},
	"product":         {},
	"rooms":           {},
	"skills-lab":      {},
	"threads":         {},
	"usage":           {},
	"vault":           {},
	"workflows":       {},
}

// SelectInstalledFirstParty mirrors crates/otto-state/src/settings.rs
// `SettingsRepo::select_installed_first_party`: atomically sets ONLY
// `$.choices."<slug>" = true` inside an already-completed
// `first_party_distribution_v1` settings row, leaving every sibling choice,
// explicit `false` disable, `profile_existed`, `seed_complete`, and
// `default_route` untouched.
//
// Missing or incomplete (`seed_complete != true`) rows are left unchanged and
// return (false, nil).
func (r *SettingsRepo) SelectInstalledFirstParty(ctx context.Context, slug string) (bool, error) {
	if _, ok := canonicalFirstPartySlugSet[slug]; !ok {
		return false, core.Error{Kind: core.Invalid, Detail: "Unknown first-party plugin"}
	}
	path := fmt.Sprintf(`$.choices."%s"`, slug)
	r.invalidate(FirstPartyDistributionKey)
	defer r.invalidate(FirstPartyDistributionKey)

	var updated int64
	err := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		res, execErr := tx.ExecContext(
			ctx,
			`UPDATE settings
			 SET value_json = json_set(value_json, ?, json('true'))
			 WHERE key = ?
			   AND json_valid(value_json) = 1
			   AND json_type(value_json, '$.choices') = 'object'
			   AND json_extract(value_json, '$.seed_complete') = 1`,
			path,
			FirstPartyDistributionKey,
		)
		if execErr != nil {
			return execErr
		}
		n, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return rowsErr
		}
		updated = n
		return nil
	})
	if err != nil {
		return false, dbError("select installed first-party plugin", err)
	}
	return updated != 0, nil
}
