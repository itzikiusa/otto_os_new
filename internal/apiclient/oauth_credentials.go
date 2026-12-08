package apiclient

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/secrets"
	"otto/internal/serdejson"
	"reflect"
	"strings"
)

// OAuthCredentialSnapshot is the source browser flow's guarded request snapshot.
// It is internal authority, never an external request or status DTO.
type OAuthCredentialSnapshot struct {
	Request               Request `json:"-"`
	Revision, Fingerprint string  `json:"-"`
}

func (OAuthCredentialSnapshot) String() string { return "OAuthCredentialSnapshot(<redacted>)" }

type OAuthTokenSet struct {
	AccessToken, TokenType string
	RefreshToken           *string
}

func (OAuthTokenSet) String() string { return "OAuthTokenSet(<redacted>)" }
func OAuthCredentialFingerprint(blob map[string]string) string {
	raw, _ := orderedjson.Marshal(blob)
	digest := sha256.Sum256(raw)
	return base64.RawURLEncoding.EncodeToString(digest[:])
}
func (r *Repository) SnapshotOAuthCredentials(ctx context.Context, wid, id string, store secrets.SecretStore) (OAuthCredentialSnapshot, error) {
	unlock := guardRequest(id)
	defer unlock()
	q, e := r.oauthRequestByID(ctx, id)
	if e != nil {
		return OAuthCredentialSnapshot{}, e
	}
	if q.WorkspaceID != wid {
		return OAuthCredentialSnapshot{}, core.Error{Kind: core.NotFound, Detail: "request"}
	}
	blob, e := loadBlobChecked(store, RequestSecretRef(id))
	if e != nil {
		return OAuthCredentialSnapshot{}, e
	}
	return OAuthCredentialSnapshot{q, q.UpdatedAt.RFC3339(), OAuthCredentialFingerprint(blob)}, nil
}
func (r *Repository) ResolveOAuthCredentials(ctx context.Context, snapshot OAuthCredentialSnapshot, store secrets.SecretStore) (map[string]any, error) {
	id := snapshot.Request.ID
	unlock := guardRequest(id)
	defer unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	blob, e := loadBlobChecked(store, RequestSecretRef(id))
	if e != nil {
		return nil, e
	}
	if OAuthCredentialFingerprint(blob) != snapshot.Fingerprint {
		return nil, errors.New("Request credentials changed. Start authorization again.")
	}
	auth, ok := snapshot.Request.Auth.(map[string]any)
	if !ok {
		return nil, errors.New("Invalid stored auth")
	}
	out := cloneObject(auth)
	for _, member := range secretMembers("oauth2") {
		if reference, marked := MarkerRef(out[member]); marked {
			if reference != RequestSecretRef(id) {
				return nil, errors.New("Invalid request secret reference")
			}
			v, ok := blob[member]
			if !ok {
				return nil, errors.New("A stored credential is missing from Keychain")
			}
			out[member] = v
		}
	}
	return out, nil
}

// Equality preserves source Number integer/float variants and floating signed-zero
// equality without reparsing the already materialized canonical float decimal.
func oauthComparable(v any) any {
	switch x := v.(type) {
	case json.Number:
		if x == "-0.0" {
			return json.Number("0.0")
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, v := range x {
			out[k] = oauthComparable(v)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = oauthComparable(v)
		}
		return out
	default:
		return v
	}
}
func UnchangedOAuthAuth(current, expected any) error {
	if reflect.DeepEqual(oauthComparable(current), oauthComparable(expected)) {
		return nil
	}
	return errors.New("Request authorization changed while the browser was open. Start again to avoid overwriting it.")
}
func (r *Repository) CommitOAuthTokens(ctx context.Context, snapshot OAuthCredentialSnapshot, store secrets.SecretStore, tokens OAuthTokenSet) error {
	return r.CommitOAuthTokensAuthorized(ctx, snapshot, store, tokens, nil)
}

// CommitOAuthTokensAuthorized rechecks the concrete browser actor under the
// shared credential guard, before acquiring SQLite's writer lock. The neutral
// DAO wrapper above has no user policy; browser exchanges must supply it here.
func (r *Repository) CommitOAuthTokensAuthorized(ctx context.Context, snapshot OAuthCredentialSnapshot, store secrets.SecretStore, tokens OAuthTokenSet, authorize func(context.Context) error) error {
	id, wid := snapshot.Request.ID, snapshot.Request.WorkspaceID
	unlock := guardRequest(id)
	defer unlock()
	if authorize != nil {
		if err := authorize(ctx); err != nil {
			return err
		}
	}
	own := RequestSecretRef(id)
	var old map[string]string
	storedBlob := false
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		changed, e := tx.ExecContext(ctx, "UPDATE api_requests SET updated_at=updated_at WHERE id=? AND workspace_id=?", id, wid)
		if e != nil {
			return e
		}
		n, e := changed.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return errors.New("Saved request was removed.")
		}
		var raw, revision string
		if e = tx.QueryRowContext(ctx, "SELECT auth_json,updated_at FROM api_requests WHERE id=?", id).Scan(&raw, &revision); e != nil {
			return e
		}
		order, parseErr := captureRequestValues(map[string]json.RawMessage{"auth": json.RawMessage(raw)})
		if parseErr != nil {
			return errors.New("Invalid stored auth")
		}
		current := publicRequestValue(order.auth)
		if e = UnchangedOAuthAuth(current, snapshot.Request.Auth); e != nil {
			return e
		}
		if revision != snapshot.Revision {
			return errors.New("Saved request changed while authorization was in progress. Start again.")
		}
		old, e = loadBlobChecked(store, own)
		if e != nil {
			return e
		}
		if OAuthCredentialFingerprint(old) != snapshot.Fingerprint {
			return errors.New("Request credentials changed. Start authorization again.")
		}
		auth, ok := current.(map[string]any)
		if !ok {
			return errors.New("Invalid stored auth")
		}
		updated := cloneObject(auth)
		updated["access_token"], updated["token_type"] = tokens.AccessToken, tokens.TokenType
		authOrder := appendRequestFieldKeys(order.auth, "access_token", "token_type")
		if tokens.RefreshToken != nil {
			authOrder = appendRequestFieldKeys(authOrder, "refresh_token")
			updated["refresh_token"] = *tokens.RefreshToken
		}
		marked, blob, e := SplitAuthSecrets(updated, own, old)
		if e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "UPDATE api_requests SET auth_json=?,updated_at=? WHERE id=?", requestValueText(marked, authOrder), chronotime.Now().RFC3339(), id); e != nil {
			return e
		}
		if e = storeBlob(store, own, blob); e != nil {
			return e
		}
		storedBlob = true
		return nil
	})
	if e != nil && storedBlob {
		_ = storeBlob(store, own, old)
	}
	return e
}

// ResolveOAuthMarker preserves direct-token's lenient missing-secret semantics;
// browser snapshots use the separate checked read above.
func (r *Repository) ResolveOAuthMarker(ctx context.Context, wid string, v any, field string, store secrets.SecretStore) (string, error) {
	if v == nil {
		return "", nil
	}
	if text, ok := v.(string); ok {
		return text, nil
	}
	ref, ok := MarkerRef(v)
	if !ok {
		return "", invalid(field + " must be a string or a $secret marker")
	}
	id := strings.TrimPrefix(ref, "otto.api.request.")
	if id == ref || id == "" {
		return "", invalid(field + " has an unsupported secret ref")
	}
	q, e := r.oauthRequestByID(ctx, id)
	if e != nil {
		return "", invalid(field + " references an unknown request")
	}
	if q.WorkspaceID != wid {
		return "", core.Error{Kind: core.NotFound, Detail: "not in this workspace"}
	}
	return loadBlob(store, ref)[field], nil
}
func (r *Repository) UnboundOAuthSecretHost(ctx context.Context, wid, target string, values ...any) *string {
	for _, v := range values {
		ref, ok := MarkerRef(v)
		if !ok {
			continue
		}
		id := strings.TrimPrefix(ref, "otto.api.request.")
		if id == ref || id == "" {
			continue
		}
		owner, e := r.oauthRequestByID(ctx, id)
		if e != nil || owner.WorkspaceID != wid {
			continue
		}
		auth, _ := owner.Auth.(map[string]any)
		saved, _ := auth["token_url"].(string)
		if !OAuthTokenURLBound(saved, target) {
			h := oauthHost(target)
			if h == "" {
				h = target
			}
			return &h
		}
	}
	return nil
}
func OAuthTokenURLBound(saved, requested string) bool {
	if saved == requested {
		return true
	}
	a, b := oauthHost(saved), oauthHost(requested)
	return a != "" && b != "" && a == b
}
func oauthHost(raw string) string {
	u, err := netguard.ParseURL(raw)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, host)
}
func (r *Repository) OAuthAllowsLocal(ctx context.Context, wid string) bool {
	allowed, _ := (&Executor{repo: r}).localAllowed(ctx, wid)
	return allowed
}

func (r *Repository) oauthRequestByID(ctx context.Context, id string) (Request, error) {
	q, e := scanRequest(oauthJSONScanner{r.store.Reader.QueryRowContext(ctx, "SELECT "+requestColumns+" FROM api_requests WHERE id=?", id)})
	if e != nil {
		var typed core.Error
		if errors.As(e, &typed) {
			return q, e
		}
		return q, repoError("api request", e)
	}
	return q, nil
}

// Validate the source JSON columns before the shared row materializer consumes them.
// The same single SQLite scan supplies both validation and materialization.
type oauthJSONScanner struct{ scanner }

func (r oauthJSONScanner) Scan(dest ...any) error {
	if err := r.scanner.Scan(dest...); err != nil {
		return err
	}
	for _, i := range []int{6, 7, 10, 12} {
		var raw string
		switch v := dest[i].(type) {
		case *string:
			raw = *v
		case *sql.NullString:
			if !v.Valid {
				continue
			}
			raw = v.String
		}
		if _, err := serdejson.ParseValue([]byte(raw)); err != nil {
			return core.Error{Kind: core.Internal, Detail: "bad json column: " + err.Error()}
		}
	}
	return nil
}
