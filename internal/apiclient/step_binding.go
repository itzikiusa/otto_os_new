package apiclient

import (
	"context"
	"fmt"
	"strings"
)

// StepSecretBinding captures the environment's original variables and Keychain
// secret blob before dataset overlay, script mutation, or chained extractions.
// Every run masks Keychain secrets as {{KEY}} placeholders in scripts and blocks
// cross-host credential redirects; only agent-started runs also enforce host
// binding (enforce == true).
type StepSecretBinding struct {
	enforce    bool
	envVars    map[string]any
	envBlob    map[string]string
	secretKeys []string
	boundHosts map[string]bool
}

func (e *Executor) stepBinding(ctx context.Context, wid string, agent bool, vars map[string]any, env *Environment, blob map[string]string) (*StepSecretBinding, error) {
	copied, _ := normalizeValue(vars)
	envVars, ok := copied.(map[string]any)
	if !ok || envVars == nil {
		envVars = map[string]any{}
	}
	binding := &StepSecretBinding{
		enforce:    agent,
		envVars:    envVars,
		envBlob:    map[string]string{},
		boundHosts: map[string]bool{},
	}
	for key, value := range blob {
		binding.envBlob[key] = value
	}
	if env != nil {
		binding.secretKeys = append([]string{}, env.SecretKeys...)
	}
	if !agent {
		return binding, nil
	}
	urls, err := e.repo.requestHostURLs(ctx, wid)
	if err != nil {
		return nil, err
	}
	for _, raw := range urls {
		if host := hostOf(Substitute(raw, vars)); host != "" {
			binding.boundHosts[host] = true
		}
	}
	return binding, nil
}

func (e *Executor) unboundStepHost(ctx context.Context, wid string, exec ExecuteRequest, vars map[string]any, binding *StepSecretBinding) (string, error) {
	target := hostOf(Substitute(exec.URL, vars))
	if target == "" {
		return "", nil
	}
	object, _ := exec.Auth.(map[string]any)
	for _, value := range object {
		ref, marked := MarkerRef(value)
		if !marked {
			continue
		}
		id, valid := strings.CutPrefix(ref, "otto.api.request.")
		if !valid || id == "" {
			continue
		}
		owner, err := e.repo.GetRequest(ctx, wid, id)
		if err != nil {
			continue
		} // Source ignores missing/foreign refs in binding.
		if hostOf(Substitute(owner.URL, binding.envVars)) != target {
			return target, nil
		}
	}
	if usesEnvironmentSecret(exec, vars, binding.envBlob, binding.secretKeys) && !binding.boundHosts[target] {
		return target, nil
	}
	return "", nil
}

// A step may resolve only its pinned request's own auth marker, even if another
// request is in the same workspace. This differs from caller-built execute.
func (e *Executor) resolveStepAuth(requestID string, auth any) (any, error) {
	object, ok := auth.(map[string]any)
	if !ok {
		return auth, nil
	}
	result := cloneObject(object)
	markedAny := false
	for field, value := range object {
		ref, marked := MarkerRef(value)
		if !marked {
			continue
		}
		markedAny = true
		id, valid := strings.CutPrefix(ref, "otto.api.request.")
		if !valid || id == "" {
			return nil, fmt.Errorf("auth member '%s' has an unsupported secret ref", field)
		}
		if id != requestID {
			return nil, fmt.Errorf("auth member '%s' references a secret outside this workspace", field)
		}
	}
	if !markedAny {
		return result, nil
	}
	blob := loadBlob(e.secrets, RequestSecretRef(requestID))
	for field, value := range object {
		if _, marked := MarkerRef(value); marked {
			result[field] = blob[field]
		}
	}
	return result, nil
}
