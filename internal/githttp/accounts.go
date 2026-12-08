package githttp

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"otto/internal/netguard"
	"strings"
)

var providerField = httpjson.Field{Name: "provider", Kind: httpjson.Enum, Required: true, Variants: []string{"github", "bitbucket", "gitlab"}}

func (h *Handler) listAccounts(w http.ResponseWriter, r *http.Request, a auth.Context, _ map[string]string) {
	accounts, err := h.o.Store.ListAccounts(r.Context(), a.EffectiveUser.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, accounts)
}
func (h *Handler) createAccount(w http.ResponseWriter, r *http.Request, a auth.Context, _ map[string]string) {
	type request struct {
		Provider, Label, Username, Token string
		APIBaseURL                       *string          `json:"api_base_url"`
		Namespace                        *string          `json:"namespace"`
		TokenExpiresAt                   *chronotime.Time `json:"token_expires_at"`
	}
	schema := httpjson.Schema{Name: "CreateGitAccountReq", Fields: []httpjson.Field{providerField, stringField("label", true), stringField("username", true), stringField("token", true), stringField("api_base_url", false), stringField("namespace", false), timestampField("token_expires_at")}}
	value, ok := decode[request](w, r, schema)
	if !ok {
		return
	}
	if strings.TrimSpace(value.Token) == "" {
		problem(w, r, invalid("token must not be empty"))
		return
	}
	if value.APIBaseURL != nil {
		if err := checkAPIBase(r.Context(), *value.APIBaseURL); err != nil {
			problem(w, r, err)
			return
		}
	}
	if strings.TrimSpace(value.Username) == "" {
		problem(w, r, invalid("username must not be empty"))
		return
	}
	key := "gitacct-" + newID()
	if err := h.o.Secrets.Put(key, value.Token); err != nil {
		problem(w, r, err)
		return
	}
	account, err := h.o.Store.CreateAccount(r.Context(), gitservice.NewAccount{UserID: a.EffectiveUser.ID, Provider: value.Provider, Label: value.Label, Username: value.Username, TokenRef: key, APIBaseURL: value.APIBaseURL, Namespace: value.Namespace, TokenExpiresAt: value.TokenExpiresAt})
	if err != nil {
		_ = h.o.Secrets.Delete(key)
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, account)
}
func (h *Handler) updateAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	type request struct {
		Label, Username, Token *string
		APIBaseURL             *string          `json:"api_base_url"`
		Namespace              *string          `json:"namespace"`
		TokenExpiresAt         *chronotime.Time `json:"token_expires_at"`
	}
	schema := httpjson.Schema{Name: "UpdateGitAccountReq", Fields: []httpjson.Field{stringField("label", false), stringField("username", false), stringField("token", false), stringField("api_base_url", false), stringField("namespace", false), timestampField("token_expires_at")}}
	value, ok := decode[request](w, r, schema)
	if !ok {
		return
	}
	account, err := h.o.Store.GetAccount(r.Context(), p["id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	if account.UserID != a.EffectiveUser.ID && !a.EffectiveUser.IsRoot {
		problem(w, r, forbidden("not the account owner"))
		return
	}
	oldKey := account.TokenRef
	if value.Label != nil {
		account.Label = *value.Label
	}
	if value.Username != nil {
		account.Username = *value.Username
	}
	if value.Namespace != nil {
		account.Namespace = blankOption(*value.Namespace)
	}
	if value.APIBaseURL != nil {
		changed := account.APIBaseURL == nil || *account.APIBaseURL != *value.APIBaseURL
		account.APIBaseURL = blankOption(*value.APIBaseURL)
		if changed && account.APIBaseURL != nil {
			if err := checkAPIBase(r.Context(), *account.APIBaseURL); err != nil {
				problem(w, r, err)
				return
			}
		}
	}
	if value.TokenExpiresAt != nil {
		account.TokenExpiresAt = value.TokenExpiresAt
	}
	rotated := value.Token != nil && *value.Token != ""
	if rotated {
		account.TokenRef = "gitacct-" + newID()
		if err := h.o.Secrets.Put(account.TokenRef, *value.Token); err != nil {
			problem(w, r, err)
			return
		}
	}
	updated, err := h.o.Store.UpdateAccount(r.Context(), account)
	if err != nil {
		if rotated {
			_ = h.o.Secrets.Delete(account.TokenRef)
		}
		problem(w, r, err)
		return
	}
	if rotated {
		_ = h.o.Secrets.Delete(oldKey)
	}
	writeJSON(w, r, 200, updated)
}
func (h *Handler) deleteAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	account, err := h.o.Store.GetAccount(r.Context(), p["id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	if account.UserID != a.EffectiveUser.ID && !a.EffectiveUser.IsRoot {
		problem(w, r, forbidden("not the account owner"))
		return
	}
	_ = h.o.Secrets.Delete(account.TokenRef)
	if err := h.o.Store.DeleteAccount(r.Context(), account.ID); err != nil {
		problem(w, r, err)
		return
	}
	w.WriteHeader(204)
}
func timestampField(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Nullable: true, Default: true, Validate: func(raw json.RawMessage) error {
		var value string
		if err := decodeJSON(raw, &value); err != nil {
			return err
		}
		_, err := chronotime.ParseRFC3339(value)
		return err
	}}
}
func apiBaseURLShape(value string, allowHTTP bool) (*url.URL, error) {
	bad := func(reason string) error { return invalid("api_base_url " + reason) }
	parsed, err := netguard.ParseURL(strings.TrimSpace(value))
	if err != nil {
		return nil, bad("is not a URL: " + err.Error())
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "https":
	case "http":
		if !allowHTTP {
			return nil, bad("must use https — the token would travel unencrypted (set OTTO_GIT_ALLOW_HTTP_API=1 to allow plain http for a self-hosted forge)")
		}
	default:
		return nil, bad("has an unsupported scheme: " + scheme)
	}
	if parsed.User != nil {
		username := parsed.User.Username()
		_, password := parsed.User.Password()
		if username != "" || password {
			return nil, bad("must not carry credentials")
		}
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.ContainsAny(value, "?#") {
		return nil, bad("must not have a query or fragment")
	}
	host := parsed.Hostname()
	if host == "" {
		return nil, bad("has no host")
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return nil, bad("must not point at this machine")
	}
	if ip := net.ParseIP(host); ip != nil {
		if internalOnlyIP(ip) {
			return nil, bad("must not point at " + ip.String() + " (loopback / link-local / metadata)")
		}
		return parsed, nil
	}
	return parsed, nil
}
func checkAPIBase(ctx context.Context, value string) error {
	allow := os.Getenv("OTTO_GIT_ALLOW_HTTP_API") == "1" || os.Getenv("OTTO_GIT_ALLOW_HTTP_API") == "true"
	parsed, err := apiBaseURLShape(value, allow)
	if err != nil {
		return err
	}
	host := parsed.Hostname()
	if net.ParseIP(host) != nil {
		return nil
	}
	if addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host); err == nil {
		for _, address := range addresses {
			if internalOnlyIP(address.IP) {
				return invalid("api_base_url host " + host + " resolves to " + address.IP.String() + " (loopback / link-local / metadata)")
			}
		}
	}
	return nil
}
func internalOnlyIP(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil {
		return ip4[0] == 0 || ip4[0] == 255 && ip4[1] == 255 && ip4[2] == 255 && ip4[3] == 255 || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsUnspecified() || ip4.IsMulticast()
	}
	return ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast()
}
