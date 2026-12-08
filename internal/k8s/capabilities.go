package k8s

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"strings"
	"sync"
	"time"
)

func parseCapabilities(raw []byte) (Capabilities, bool) {
	// The source repo first parses serde_json::Value (last duplicate wins), then
	// from_value deserializes this struct. Validate in that same order.
	value, e := strictGatewayJSON(raw, "")
	if e != nil {
		return Capabilities{}, false
	}
	canonical := []byte(actionJSON(value))
	schema := serdejson.Schema{Name: "K8sCapabilities", Fields: []serdejson.Field{{Name: "server_version", Kind: serdejson.String, Nullable: true}, {Name: "metrics_server", Kind: serdejson.Bool, Required: true}, {Name: "argo_rollouts", Kind: serdejson.Bool, Required: true}, {Name: "argocd", Kind: serdejson.Bool, Required: true}, {Name: "checked_at", Kind: serdejson.String, Required: true, Validate: func(raw json.RawMessage) error { var t chronotime.Time; return json.Unmarshal(raw, &t) }}}}
	fields, parseErr := serdejson.Parse(canonical, schema)
	if parseErr != nil {
		return Capabilities{}, false
	}
	wire, e := json.Marshal(fields)
	if e != nil {
		return Capabilities{}, false
	}
	var result Capabilities
	if e = json.Unmarshal(wire, &result); e != nil {
		return Capabilities{}, false
	}
	return result, true
}
func ProbeCapabilities(ctx context.Context, k *Kubectl) (Capabilities, error) {
	args := [][]string{{"version", "-o", "json"}, {"get", "--raw", "/apis/metrics.k8s.io/v1beta1"}, {"api-resources", "--api-group=argoproj.io", "-o", "name"}}
	budgets := []time.Duration{15 * time.Second, 15 * time.Second, 20 * time.Second}
	var results [3]CLIOutput
	var failures [3]error
	var wg sync.WaitGroup
	for n := range args {
		wg.Add(1)
		go func(n int) { defer wg.Done(); results[n], failures[n] = k.RunTimeout(ctx, args[n], budgets[n]) }(n)
	}
	wg.Wait()
	var d core.Error
	if errors.As(failures[0], &d) && d.Kind == core.Invalid && strings.Contains(d.Detail, "not installed") {
		return Capabilities{}, d
	}
	var version *string
	if failures[0] == nil {
		if v, e := ParseJSON(results[0].Stdout); e == nil {
			version = stringAt(v, "/serverVersion/gitVersion")
		}
	}
	rollouts, argocd := false, false
	if failures[2] == nil {
		rollouts, argocd = ParseArgoResources(results[2].Stdout)
	}
	return Capabilities{ServerVersion: version, MetricsServer: failures[1] == nil, ArgoRollouts: rollouts, ArgoCD: argocd, CheckedAt: chronotime.Now()}, nil
}
