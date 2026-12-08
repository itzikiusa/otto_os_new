package apiclient

import (
	"context"
	"database/sql"
	"net/url"
	"otto/internal/core"
	"strings"
)

// Actor is trusted host metadata, never decoded from an ExecuteRequest body.
type Actor struct {
	UserID     string
	Agent      bool
	Provenance *RequestProvenance
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
func (r *Repository) environmentState(ctx context.Context, wid string, id *string, storeValues bool, e *Executor) (map[string]any, *Environment, map[string]string, error) {
	var env Environment
	var err error
	if id != nil {
		env, err = r.GetEnvironment(ctx, wid, *id)
	} else {
		env, err = scanEnvironment(r.store.Reader.QueryRowContext(ctx, "SELECT "+environmentColumns+" FROM api_environments WHERE workspace_id=? AND is_active=1 LIMIT 1", wid))
		if err == sql.ErrNoRows {
			return map[string]any{}, nil, map[string]string{}, nil
		}
	}
	if err != nil {
		return nil, nil, nil, err
	}
	vars := map[string]any{}
	if m, ok := env.Variables.(map[string]any); ok {
		vars = cloneObject(m)
	}
	blob := map[string]string{}
	if storeValues && len(env.SecretKeys) > 0 {
		blob = loadBlob(e.secrets, EnvironmentSecretRef(env.ID))
		for _, k := range env.SecretKeys {
			if v, ok := blob[k]; ok {
				vars[k] = v
			}
		}
	}
	return vars, &env, blob, nil
}
func usesEnvironmentSecret(req ExecuteRequest, vars map[string]any, blob map[string]string, keys []string) bool {
	const probe = "\x01otto-secret-probe\x01"
	copy := cloneObject(vars)
	anyUsed := false
	for _, k := range keys {
		secret, exists := blob[k]
		current, isString := vars[k].(string)
		if exists && isString && current == secret {
			copy[k] = probe
			anyUsed = true
		}
	}
	if !anyUsed {
		return false
	}
	body := req.Body
	if req.BodyMode == "form" {
		body = PercentDecode(body)
	}
	serialized := jsonText([]any{req.URL, req.Query, req.Headers, body, req.Auth})
	return strings.Contains(Substitute(serialized, copy), probe)
}
func (r *Repository) requestHostURLs(ctx context.Context, wid string) ([]string, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT url FROM api_requests WHERE workspace_id=? AND (CASE WHEN json_valid(extras_json) THEN json_type(extras_json,'$.agent') END) IS NOT 'object'`, wid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}
func hostConflict(host string, agent bool) error {
	how := "re-send with confirm_new_host:true"
	if agent {
		how = "a person must send it from the Otto UI (agent credentials cannot confirm)"
	}
	return core.Error{Kind: core.Conflict, Detail: "needs_confirm=new_host: a stored secret would be sent to host '" + host + "', which it is not bound to; " + how}
}
func (e *Executor) authorizeSecrets(ctx context.Context, wid string, actor Actor, req ExecuteRequest, vars, bindVars map[string]any, env *Environment, envBlob map[string]string) error {
	target := hostOf(Substitute(req.URL, vars))
	unbound := false
	if auth, ok := req.Auth.(map[string]any); ok {
		for field, v := range auth {
			ref, marked := MarkerRef(v)
			if !marked {
				continue
			}
			id := strings.TrimPrefix(ref, "otto.api.request.")
			if id == "" || id == ref {
				return invalid("auth member '" + field + "' has an unsupported secret ref")
			}
			owner, err := e.repo.GetRequest(ctx, wid, id)
			if err != nil {
				return invalid("auth member '" + field + "' references a secret outside this workspace")
			}
			if target != "" && hostOf(Substitute(owner.URL, bindVars)) != target {
				unbound = true
			}
		}
	}
	if !unbound && target != "" && env != nil && usesEnvironmentSecret(req, vars, envBlob, env.SecretKeys) {
		urls, err := e.repo.requestHostURLs(ctx, wid)
		if err != nil {
			return err
		}
		known := false
		for _, saved := range urls {
			if hostOf(Substitute(saved, bindVars)) == target {
				known = true
				break
			}
		}
		unbound = !known
	}
	if unbound && (actor.Agent || !req.ConfirmNewHost) {
		return hostConflict(target, actor.Agent)
	}
	return nil
}
func (e *Executor) resolveAuth(ctx context.Context, wid string, auth any) (any, []string, error) {
	m, ok := auth.(map[string]any)
	if !ok {
		return auth, nil, nil
	}
	out := cloneObject(m)
	blobs := map[string]map[string]string{}
	for field, v := range m {
		ref, marked := MarkerRef(v)
		if !marked {
			continue
		}
		id := strings.TrimPrefix(ref, "otto.api.request.")
		if id == ref || id == "" {
			return nil, nil, invalid("auth member '" + field + "' has an unsupported secret ref")
		}
		if _, err := e.repo.GetRequest(ctx, wid, id); err != nil {
			return nil, nil, invalid("auth member '" + field + "' references a secret outside this workspace")
		}
		blob, loaded := blobs[ref]
		if !loaded {
			blob = loadBlob(e.secrets, ref)
			blobs[ref] = blob
		}
		out[field] = blob[field]
	}
	return out, authValues(out), nil
}
