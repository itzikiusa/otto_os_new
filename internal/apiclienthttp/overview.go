package apiclienthttp

import (
	"net/http"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"strings"
)

func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 32
		}
		return r
	}, s)
}
func (h *handler) overview(r *http.Request, wid string) (apiclient.Overview, error) {
	ctx := r.Context()
	collections, e := h.repo.ListCollections(ctx, wid)
	if e != nil {
		return apiclient.Overview{}, e
	}
	requests, e := h.repo.ListRequestSummaries(ctx, wid, queryID(r, "collection_id"))
	if e != nil {
		return apiclient.Overview{}, e
	}
	envs, e := h.repo.ListEnvironments(ctx, wid)
	if e != nil {
		return apiclient.Overview{}, e
	}
	automations, e := h.repo.ListAutomations(ctx, wid)
	if e != nil {
		return apiclient.Overview{}, e
	}
	out := apiclient.Overview{Collections: []apiclient.OverviewCollection{}, Requests: []apiclient.OverviewRequest{}, Environments: []apiclient.OverviewEnvironment{}, Automations: []apiclient.OverviewAutomation{}}
	kind := r.URL.Query().Get("kind")
	if kind == "" {
		kind = "all"
	}
	needle := asciiLower(r.URL.Query().Get("q"))
	matches := func(values ...string) bool {
		for _, v := range values {
			if strings.Contains(asciiLower(v), needle) {
				return true
			}
		}
		return false
	}
	if kind == "all" || kind == "requests" {
		for _, c := range collections {
			if matches(c.Name) {
				out.Collections = append(out.Collections, apiclient.OverviewCollection{ID: c.ID, Name: c.Name, ParentID: c.ParentID})
			}
		}
		for _, q := range requests {
			if matches(q.Name, q.Method, q.URL) {
				out.Requests = append(out.Requests, q)
			}
		}
	}
	if kind == "all" || kind == "environments" {
		for _, env := range envs {
			if matches(env.Name) {
				out.Environments = append(out.Environments, apiclient.OverviewEnvironment{ID: env.ID, Name: env.Name, IsActive: env.IsActive, Variables: apiclient.MaskVariables(env.Variables), SecretKeys: env.SecretKeys})
			}
		}
	}
	if kind == "all" || kind == "automations" {
		for _, a := range automations {
			if matches(a.Name) {
				steps, _ := a.Steps.([]any)
				out.Automations = append(out.Automations, apiclient.OverviewAutomation{ID: a.ID, Name: a.Name, Steps: uint64(len(steps))})
			}
		}
	}
	return out, nil
}

// Source headers describe history attribution. They never grant permissions or
// replace the independently authenticated managed-session/agent authority.
func requestProvenance(r *http.Request) apiclient.RequestProvenance {
	// http 1.5 HeaderValue::to_str accepts visible ASCII plus HTAB; an
	// invalid hint is absent, not authority to alter caller classification.
	header := func(name string) string {
		raw := r.Header.Get(name)
		for i := 0; i < len(raw); i++ {
			if (raw[i] < 32 || raw[i] >= 127) && raw[i] != '\t' {
				return ""
			}
		}
		return strings.TrimSpace(raw)
	}
	session := header("X-Otto-Session")
	agent := header("X-Otto-Agent")
	if session != "" {
		return apiclient.RequestProvenance{Agent: true, SessionID: &session}
	}
	if agent != "" {
		return apiclient.RequestProvenance{Agent: true, Via: &agent}
	}
	return apiclient.RequestProvenance{}
}

func isAgentCredential(a auth.Context, provenance apiclient.RequestProvenance) bool {
	return a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPInternal || a.MCPOnly || provenance.Agent
}
