package adoptionqualify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
)

var errSecretInventory = errors.New("copied credential reference inventory could not be verified")

// CollectSecretReferences reads the source's fixed reference-bearing SQL fields.
// The returned references are sorted and unique; occurrence counts deliberately
// retain duplicate direct fields and count one environment blob per configured
// row. Provider files and unreferenced encrypted entries are outside this SQL
// inventory; credential assessment separately unions the encrypted generation.
// Missing known schema, invalid auth JSON, or unsupported used references fail closed. No user SQL,
// secret value, account material, or filesystem path is accepted or returned.
func CollectSecretReferences(ctx context.Context, db *sql.DB) ([]string, int, int, error) {
	if ctx == nil || db == nil {
		return nil, 0, 0, errSecretInventory
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, 0, err
	}
	refs := map[string]struct{}{}
	direct, embedded := 0, 0
	// Every identifier is fixed by source migrations, never caller interpolation.
	for _, query := range []string{
		`SELECT secret_ref FROM connections`,
		`SELECT token_ref FROM git_accounts`,
		`SELECT token_ref FROM issue_accounts`,
		`SELECT bot_token_ref FROM workspace_integrations UNION ALL SELECT app_token_ref FROM workspace_integrations`,
		`SELECT secret_ref FROM broker_clusters UNION ALL SELECT sr_secret_ref FROM broker_clusters`,
		`SELECT secret_ref FROM email_senders`,
		`SELECT secret_ref FROM mcp_servers`,
		`SELECT secret_ref FROM aws_accounts`,
		`SELECT secret_ref FROM web_logins`,
		`SELECT keychain_ref FROM browser_credentials`,
	} {
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return nil, 0, 0, errSecretInventory
		}
		for rows.Next() {
			var ref sql.NullString
			if err = rows.Scan(&ref); err != nil {
				rows.Close()
				return nil, 0, 0, errSecretInventory
			}
			if ref.Valid && ref.String != "" {
				refs[ref.String] = struct{}{}
				direct++
			}
		}
		err = rows.Err()
		closeErr := rows.Close()
		if err != nil || closeErr != nil {
			return nil, 0, 0, errSecretInventory
		}
	}
	// Gather first, then close the original rows before any workspace lookup.
	// Read-only Snapshot uses one connection, so nested queries would deadlock.
	type markerUse struct{ owner, ref string }
	var uses []markerUse
	foreign := false
	rows, err := db.QueryContext(ctx, `SELECT id,auth_json FROM api_requests`)
	if err != nil {
		return nil, 0, 0, errSecretInventory
	}
	for rows.Next() {
		var id string
		var raw sql.NullString
		if err = rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return nil, 0, 0, errSecretInventory
		}
		if !raw.Valid {
			continue
		}
		var auth any
		if err = json.Unmarshal([]byte(raw.String), &auth); err != nil {
			rows.Close()
			return nil, 0, 0, errSecretInventory
		}
		object, ok := auth.(map[string]any)
		if !ok {
			continue
		}
		// Match both original Rust marker_ref/resolve_auth_markers and normal Go
		// MarkerRef/Executor.resolveAuth exactly: immediate members, one-key object,
		// string-valued $secret. Nested metadata and malformed marker SHAPES are data.
		for _, value := range object {
			marker, ok := value.(map[string]any)
			if !ok || len(marker) != 1 {
				continue
			}
			ref, ok := marker["$secret"].(string)
			if !ok {
				continue
			}
			requestID, valid := strings.CutPrefix(ref, "otto.api.request.")
			if !valid || requestID == "" {
				rows.Close()
				return nil, 0, 0, errSecretInventory
			}
			uses = append(uses, markerUse{owner: id, ref: ref})
			if requestID != id {
				foreign = true
			}
		}
	}
	err = rows.Err()
	closeErr := rows.Close()
	if err != nil || closeErr != nil {
		return nil, 0, 0, errSecretInventory
	}
	workspace := map[string]string{}
	if foreign {
		// Ordinary execution accepts another request's ref within the same workspace;
		// saved-step execution is narrower. Inventory must cover either actual use.
		rows, err = db.QueryContext(ctx, `SELECT id,workspace_id FROM api_requests`)
		if err != nil {
			return nil, 0, 0, errSecretInventory
		}
		for rows.Next() {
			var id, wid string
			if err = rows.Scan(&id, &wid); err != nil {
				rows.Close()
				return nil, 0, 0, errSecretInventory
			}
			if _, duplicate := workspace[id]; duplicate {
				rows.Close()
				return nil, 0, 0, errSecretInventory
			}
			workspace[id] = wid
		}
		err = rows.Err()
		closeErr = rows.Close()
		if err != nil || closeErr != nil {
			return nil, 0, 0, errSecretInventory
		}
	}
	for _, use := range uses {
		target, _ := strings.CutPrefix(use.ref, "otto.api.request.")
		if target != use.owner {
			ownerWorkspace, ownerExists := workspace[use.owner]
			targetWorkspace, targetExists := workspace[target]
			if !ownerExists || !targetExists || ownerWorkspace != targetWorkspace {
				return nil, 0, 0, errSecretInventory
			}
		}
		refs[use.ref] = struct{}{}
		embedded++
	}
	rows, err = db.QueryContext(ctx, `SELECT id,secret_keys_json FROM api_environments`)
	if err != nil {
		return nil, 0, 0, errSecretInventory
	}
	for rows.Next() {
		var id string
		var raw sql.NullString
		if err = rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return nil, 0, 0, errSecretInventory
		}
		if !raw.Valid || raw.String == "" {
			continue
		}
		var decoded any
		// Source row_to_environment uses from_str::<Vec<String>>().unwrap_or_default().
		// An invalid document/type means no configured keys, never a partial list.
		if err = json.Unmarshal([]byte(raw.String), &decoded); err != nil {
			continue
		}
		keys, isArray := decoded.([]any)
		if !isArray {
			continue
		}
		valid := true
		for _, key := range keys {
			if _, isString := key.(string); !isString {
				valid = false
				break
			}
		}
		if valid && len(keys) > 0 {
			refs["otto.api.env."+id] = struct{}{}
			embedded++
		}
	}
	err = rows.Err()
	closeErr = rows.Close()
	if err != nil || closeErr != nil {
		return nil, 0, 0, errSecretInventory
	}
	if err = ctx.Err(); err != nil {
		return nil, 0, 0, err
	}
	ordered := make([]string, 0, len(refs))
	for ref := range refs {
		ordered = append(ordered, ref)
	}
	sort.Strings(ordered)
	return ordered, direct, embedded, nil
}
