package adoptionqualify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionaccess"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	identityrepo "otto/internal/identity"
	"otto/internal/k8s"
	"otto/internal/state"
	"sort"
)

type scopedEntity struct {
	ID, Owner string
	Workspace *string
}

func validOrigin(origin string) bool {
	u, e := url.Parse(origin)
	if e != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Port() == "" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}
func listIDs(ctx context.Context, db *sql.DB, query string) ([]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errQualification
	}
	defer rows.Close()
	ids := []string{}
	seen := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil || id == "" || seen[id] {
			return nil, errQualification
		}
		ids = append(ids, id)
		seen[id] = true
	}
	if rows.Err() != nil {
		return nil, errQualification
	}
	sort.Strings(ids)
	return ids, nil
}
func readPairs(ctx context.Context, db *sql.DB, query string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errQualification
	}
	defer rows.Close()
	result := map[string]string{}
	for rows.Next() {
		var key, value string
		if err = rows.Scan(&key, &value); err != nil || key == "" {
			return nil, errQualification
		}
		if _, ok := result[key]; ok {
			return nil, errQualification
		}
		result[key] = value
	}
	if rows.Err() != nil {
		return nil, errQualification
	}
	return result, nil
}
func scopedRows(ctx context.Context, db *sql.DB, query string) ([]scopedEntity, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errQualification
	}
	defer rows.Close()
	result := []scopedEntity{}
	for rows.Next() {
		var value scopedEntity
		var ws sql.NullString
		if err = rows.Scan(&value.ID, &ws, &value.Owner); err != nil {
			return nil, errQualification
		}
		if ws.Valid {
			copy := ws.String
			value.Workspace = &copy
		}
		result = append(result, value)
	}
	if rows.Err() != nil {
		return nil, errQualification
	}
	return result, nil
}
func denied(err error) bool {
	var domain core.Error
	return errors.As(err, &domain) && (domain.Kind == core.Forbidden || domain.Kind == core.NotFound || domain.Kind == core.Unauthorized)
}
func visibility(ctx context.Context, db *sql.DB) (map[string][]string, map[string][]string, error) {
	// Both pools intentionally point at the SAME immutable/query_only/authorizer
	// connection. Existing policy repositories are reused only for reads; any
	// accidental policy write fails, rather than constructing a live state store.
	pool := &state.Store{Reader: db, Writer: db}
	resources, err := connectionaccess.New(pool)
	if err != nil {
		return nil, nil, err
	}
	grants := access.NewGrantsRepo(pool)
	roles := access.NewRoleChecker(pool)
	connections, err := scopedRows(ctx, db, "SELECT id,workspace_id,created_by FROM connections ORDER BY id")
	if err != nil {
		return nil, nil, err
	}
	clusters, err := listIDs(ctx, db, "SELECT id FROM k8s_clusters ORDER BY id")
	if err != nil {
		return nil, nil, err
	}
	kubernetes := k8s.NewAccess(pool)
	users := []identityrepo.User{}
	rows, err := db.QueryContext(ctx, "SELECT id,is_root,disabled FROM users ORDER BY id")
	if err != nil {
		return nil, nil, errQualification
	}
	for rows.Next() {
		var user identityrepo.User
		if err = rows.Scan(&user.ID, &user.IsRoot, &user.Disabled); err != nil {
			rows.Close()
			return nil, nil, errQualification
		}
		users = append(users, user)
	}
	scanErr := rows.Err()
	closeErr := rows.Close()
	if scanErr != nil || closeErr != nil {
		return nil, nil, errQualification
	}
	var raw string
	private := false
	err = db.QueryRowContext(ctx, "SELECT value_json FROM settings WHERE key='connections.owner_private'").Scan(&raw)
	if err == nil {
		var value any
		if json.Unmarshal([]byte(raw), &value) != nil {
			return nil, nil, errQualification
		}
		private, _ = value.(bool)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, errQualification
	}
	connectionMap, clusterMap := map[string][]string{}, map[string][]string{}
	for _, user := range users {
		connectionMap[user.ID] = []string{}
		clusterMap[user.ID] = []string{}
		if user.Disabled {
			continue
		}
		featureErr := grants.CheckGlobal(ctx, user, access.Connections, access.View, "Connections feature access required")
		if featureErr != nil && !denied(featureErr) {
			return nil, nil, errQualification
		}
		if featureErr == nil {
			for _, entry := range connections {
				if entry.Workspace != nil {
					if e := roles.Check(ctx, user, *entry.Workspace, auth.Viewer); e != nil {
						if denied(e) {
							continue
						}
						return nil, nil, errQualification
					}
				}
				enforced, e := resources.Enforced(ctx, entry.ID)
				if e != nil {
					return nil, nil, errQualification
				}
				if !enforced {
					if private && !user.IsRoot && entry.Owner != user.ID {
						continue
					}
				} else {
					conn := connectionsrepo.Connection{ID: entry.ID, WorkspaceID: entry.Workspace, CreatedBy: entry.Owner}
					if e = resources.Check(ctx, conn, user.ID, "discover"); e != nil {
						if denied(e) {
							continue
						}
						return nil, nil, errQualification
					}
				}
				connectionMap[user.ID] = append(connectionMap[user.ID], entry.ID)
			}
		}
		for _, id := range clusters {
			allowed, e := kubernetes.Allowed(ctx, user, id, "discover", nil)
			if e != nil {
				return nil, nil, errQualification
			}
			if allowed {
				clusterMap[user.ID] = append(clusterMap[user.ID], id)
			}
		}

	}
	return connectionMap, clusterMap, nil
}
func (s *Snapshot) Authority(ctx context.Context, native NativeSelection) (json.RawMessage, error) {
	if len(native.Windows) == 0 || !validOrigin(native.SourceAPIOrigin) || !validOrigin(native.TargetAPIOrigin) {
		return nil, errQualification
	}
	seen := map[string]bool{}
	for _, label := range native.Windows {
		if label == "" || seen[label] {
			return nil, errQualification
		}
		seen[label] = true
	}
	if !seen["main"] {
		return nil, errQualification
	}
	var raw json.RawMessage
	err := s.WithReadOnly(ctx, func(db *sql.DB) error {
		ids := map[string][]string{}
		// These are source-defined tables, never identifiers supplied by a page or
		// extracted from UI drafts. No document/query/config/credential body is read.
		queries := map[string]string{
			"workspaces": "SELECT id FROM workspaces ORDER BY id", "sessions": "SELECT id FROM sessions ORDER BY id", "repos": "SELECT id FROM repos ORDER BY id", "connections": "SELECT id FROM connections ORDER BY id", "users": "SELECT id FROM users ORDER BY id",
			"api_requests": "SELECT id FROM api_requests ORDER BY id", "api_collections": "SELECT id FROM api_collections ORDER BY id", "workbench_docs": "SELECT id FROM workbench_docs WHERE deleted_at IS NULL ORDER BY id", "vaults": "SELECT CAST(id AS TEXT) FROM vaults ORDER BY id", "clusters": "SELECT id FROM k8s_clusters ORDER BY id", "broker_clusters": "SELECT id FROM broker_clusters ORDER BY id",
			"saved_queries": "SELECT id FROM db_saved_queries ORDER BY id", "db_dashboards": "SELECT id FROM db_dashboards ORDER BY id", "workflows": "SELECT id FROM workflows ORDER BY id", "swarms": "SELECT id FROM swarms ORDER BY id", "product_stories": "SELECT id FROM product_stories ORDER BY id", "assistant_threads": "SELECT id FROM assistant_threads ORDER BY id", "goal_loops": "SELECT id FROM goal_loops ORDER BY id", "scheduled_tasks": "SELECT id FROM scheduled_tasks ORDER BY id", "work_items": "SELECT id FROM work_items ORDER BY id", "proof_packs": "SELECT id FROM proof_packs ORDER BY id", "canvas_scenes": "SELECT id FROM canvas_scenes ORDER BY id",
		}
		for kind, query := range queries {
			values, e := listIDs(ctx, db, query)
			if e != nil {
				return e
			}
			ids[kind] = values
		}
		// One shared source collector serves credential qualification and UI
		// authority. Never synthesize a reference from a draft or maintain a
		// second, inevitably divergent list of credential-bearing columns.
		referenceIDs, _, _, e := CollectSecretReferences(ctx, db)
		if e != nil {
			return e
		}
		ids["secret_refs"] = referenceIDs

		sessionWorkspaces, e := readPairs(ctx, db, "SELECT id,workspace_id FROM sessions ORDER BY id")
		if e != nil {
			return e
		}
		documentWorkspaces, e := readPairs(ctx, db, "SELECT id,workspace_id FROM workbench_docs WHERE deleted_at IS NULL ORDER BY id")
		if e != nil {
			return e
		}
		documentScopes, e := readPairs(ctx, db, "SELECT id,scope FROM workbench_docs WHERE deleted_at IS NULL ORDER BY id")
		if e != nil {
			return e
		}
		requestWorkspaces, e := readPairs(ctx, db, "SELECT id,workspace_id FROM api_requests ORDER BY id")
		if e != nil {
			return e
		}
		userConnections, userClusters, e := visibility(ctx, db)
		if e != nil {
			return e
		}
		paths := map[string][]string{}
		for _, vault := range ids["vaults"] {
			paths[vault] = []string{}
		}
		rows, e := db.QueryContext(ctx, "SELECT CAST(n.vault_id AS TEXT),n.path FROM vault_notes n JOIN vaults v ON v.id=n.vault_id UNION SELECT CAST(f.vault_id AS TEXT),f.path FROM vault_files f JOIN vaults v ON v.id=f.vault_id ORDER BY 1,2")
		if e != nil {
			return errQualification
		}
		for rows.Next() {
			var vault, path string
			if e = rows.Scan(&vault, &path); e != nil {
				rows.Close()
				return errQualification
			}
			if _, ok := paths[vault]; !ok {
				rows.Close()
				return errQualification
			}
			paths[vault] = append(paths[vault], path)
		}
		scanErr := rows.Err()
		closeErr := rows.Close()
		if scanErr != nil || closeErr != nil {
			return errQualification
		}
		// Real source generic producers only. Remote/file-backed producers retain
		// their opaque values under separately proven copied parent scopes; they
		// are not fabricated as relational entities by this database adapter.
		selections := map[string]any{}
		for page, kind := range map[string]string{"workflows": "workflows", "swarm": "swarms", "product": "product_stories", "assistant": "assistant_threads", "loops": "goal_loops", "scheduled-tasks": "scheduled_tasks", "mission-control": "work_items", "proof": "proof_packs", "canvas": "canvas_scenes", "brokers": "broker_clusters", "aws.sqs": "aws_sqs", "aws.logs": "aws_logs", "skills-lab": "skills", "context-library.skills": "context_skills", "context-library.souls": "context_souls", "context-library.context": "context_files", "history": "history_entries", "insights": "insight_reports", "run-with-otto": "run_with_otto"} {
			selections[page] = map[string]string{"kind": kind}
		}
		authority := map[string]any{"generation": s.Generation(), "windows": append([]string(nil), native.Windows...), "source_api_origin": native.SourceAPIOrigin, "target_api_origin": native.TargetAPIOrigin, "ids": ids, "session_workspaces": sessionWorkspaces, "doc_workspaces": documentWorkspaces, "doc_scopes": documentScopes, "request_workspaces": requestWorkspaces, "user_connections": userConnections, "user_clusters": userClusters, "vault_paths": paths, "selection_entities": selections}
		encoded, e := json.Marshal(authority)
		if e != nil {
			return e
		}
		raw = encoded
		return nil
	})
	if err != nil {
		return nil, errQualification
	}
	return raw, nil
}
