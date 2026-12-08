package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type ActionRequest struct {
	Action string          `json:"action"`
	Kind   string          `json:"kind"`
	NS     string          `json:"ns"`
	Name   string          `json:"name"`
	Params json.RawMessage `json:"params,omitempty"`
}
type ActionResponse struct {
	OK      bool    `json:"ok"`
	Message string  `json:"message"`
	Output  *string `json:"output,omitempty"`
}
type ActionPlan struct {
	Steps           [][]string
	Message         string
	TolerateNonzero bool
}

// A nonnil pointer containing nil is a present JSON null manifest.
type ActionInputs struct{ Application *any }

func NeedsApplication(action string) bool {
	return action == "argocd_sync" || action == "argocd_app_restart"
}
func actionJSON(value any) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(value)
	return strings.TrimSuffix(b.String(), "\n")
}
func actionPatch(kind Kind, name, ns string, body any, status bool) []string {
	args := []string{"patch", kind.KubectlResource() + "/" + name, "-n", ns}
	if status {
		args = append(args, "--subresource=status")
	}
	return append(args, "--type", "merge", "-p", actionJSON(body))
}
func unsupportedAction(action string, kind Kind) error {
	return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("action '%s' does not apply to %s", action, kind)}
}
func restartStep(kind Kind, name, ns string, now time.Time) ([]string, error) {
	switch kind {
	case Deployments, StatefulSets, DaemonSets:
		return []string{"rollout", "restart", kind.KubectlResource() + "/" + name, "-n", ns}, nil
	case Rollouts:
		return actionPatch(kind, name, ns, map[string]any{"spec": map[string]any{"restartAt": now.UTC().Format("2006-01-02T15:04:05Z")}}, false), nil
	}
	return nil, unsupportedAction("restart", kind)
}
func ManualJobName(cronjob string, now time.Time) string {
	suffix := "-manual-" + strconv.FormatInt(now.Unix(), 10)
	max := 63 - len(suffix)
	if max < 0 {
		max = 0
	}
	runes := []rune(cronjob)
	if len(runes) > max {
		runes = runes[:max]
	}
	return strings.TrimRight(string(runes), "-") + suffix
}

func actionParams(req ActionRequest) (any, error) {
	if len(req.Params) == 0 {
		return nil, nil
	}
	return ParseJSON(string(req.Params))
}

func actionBoolParam(params any, key string) bool {
	v, _ := valueAt(params, "/"+key)
	switch v := v.(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1" || v == "yes"
	}
	return false
}

func requireActionConfirm(name string, confirmation *string, reason string) error {
	if confirmation != nil && *confirmation == name {
		return nil
	}
	return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("confirmation required: %s — set params.confirm_name to \"%s\"", reason, name)}
}

// CheckActionConfirmation applies the environment and request credential rules
// after action scope is authorized and before preparing the supplier.
func CheckActionConfirmation(ctx context.Context, req ActionRequest, environment connectionsrepo.Environment) error {
	params, err := actionParams(req)
	if err != nil {
		return err
	}
	confirmation := cleanOptional(stringAt(params, "/confirm_name"))
	action := strings.TrimSpace(req.Action)
	mutating := action != "rollout_status" && (action != "argocd_refresh" || actionBoolParam(params, "hard"))
	if environment.IsProduction() && mutating {
		if err := requireActionConfirm(req.Name, confirmation, "this is a production cluster"); err != nil {
			return err
		}
	}
	if confirmation != nil && auth.RequestIsAgent(ctx) {
		return core.Error{Kind: core.Forbidden, Detail: "an agent session's credential cannot confirm a change to a cluster — a person signed in to Otto must run it, or approve the agent's tool call"}
	}
	return nil
}

// PlanAction preserves the source's validation and exact command order. It
// intentionally does not strengthen names/namespace checks beyond actions.rs.
func PlanAction(req ActionRequest, now time.Time, inputs ActionInputs) (ActionPlan, error) {
	var application any
	if inputs.Application != nil {
		application = *inputs.Application
	}
	invalid := func(s string) (ActionPlan, error) { return ActionPlan{}, core.Error{Kind: core.Invalid, Detail: s} }
	kind, ok := ParseKind(req.Kind)
	if !ok {
		return invalid(fmt.Sprintf("unknown kind '%s'", req.Kind))
	}
	name, ns := strings.TrimSpace(req.Name), strings.TrimSpace(req.NS)
	if name == "" {
		return invalid("name is required")
	}
	if ns == "" && kind.Namespaced() {
		return invalid("ns is required")
	}
	if strings.HasPrefix(name, "-") || strings.ContainsFunc(name, unicode.IsSpace) {
		return invalid("invalid resource name")
	}
	params, e := actionParams(req)
	if e != nil {
		return ActionPlan{}, e
	}
	pString := func(key string) *string { return cleanOptional(stringAt(params, "/"+key)) }
	pBool := func(key string) bool { return actionBoolParam(params, key) }
	pInt := func(key string) *int64 {
		v, _ := valueAt(params, "/"+key)
		var i int64
		var e error
		switch v := v.(type) {
		case json.Number:
			i, e = v.Int64()
		case string:
			i, e = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		default:
			return nil
		}
		if e != nil {
			return nil
		}
		return &i
	}
	confirm := func(what string) error {
		return requireActionConfirm(req.Name, pString("confirm_name"), what)
	}
	one := func(step []string, msg string) ActionPlan { return ActionPlan{Steps: [][]string{step}, Message: msg} }
	action := strings.TrimSpace(req.Action)
	target := kind.KubectlResource() + "/" + name
	workload := kind == Deployments || kind == StatefulSets || kind == DaemonSets
	switch action {
	case "restart":
		step, e := restartStep(kind, name, ns, now)
		if e != nil {
			return ActionPlan{}, e
		}
		return one(step, fmt.Sprintf("restart requested for %s/%s", kind, name)), nil
	case "scale":
		if kind != Deployments && kind != StatefulSets && kind != Rollouts && kind != ReplicaSets {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		replicas := pInt("replicas")
		if replicas == nil {
			return invalid("params.replicas (integer ≥ 0) is required")
		}
		if *replicas < 0 || *replicas > 10000 {
			return invalid("params.replicas must be between 0 and 10000")
		}
		if *replicas == 0 {
			if e := confirm("scaling to 0 stops every pod"); e != nil {
				return ActionPlan{}, e
			}
		}
		return one([]string{"scale", target, "-n", ns, fmt.Sprintf("--replicas=%d", *replicas)}, fmt.Sprintf("%s/%s scaled to %d", kind, name, *replicas)), nil
	case "delete_pod":
		if kind != Pods {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		if e := confirm("deleting a pod"); e != nil {
			return ActionPlan{}, e
		}
		args := []string{"delete", target, "-n", ns}
		if grace := pInt("grace"); grace != nil {
			if *grace < 0 {
				return invalid("params.grace must be ≥ 0")
			}
			args = append(args, fmt.Sprintf("--grace-period=%d", *grace))
			if *grace == 0 {
				args = append(args, "--force")
			}
		}
		return one(args, "pod "+name+" deleted"), nil
	case "rollout_status":
		if !workload {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		p := one([]string{"rollout", "status", target, "-n", ns, "--timeout=5s"}, fmt.Sprintf("rollout status of %s/%s", kind, name))
		p.TolerateNonzero = true
		return p, nil
	case "rollout_undo":
		if !workload {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		if e := confirm("rolling back"); e != nil {
			return ActionPlan{}, e
		}
		args := []string{"rollout", "undo", target, "-n", ns}
		if revision := pInt("to_revision"); revision != nil {
			args = append(args, fmt.Sprintf("--to-revision=%d", *revision))
		}
		return one(args, fmt.Sprintf("%s/%s rolled back", kind, name)), nil
	case "rollout_pause", "rollout_resume":
		pause, verb := action == "rollout_pause", "resumed"
		if pause {
			verb = "paused"
		}
		switch kind {
		case Deployments:
			command := "resume"
			if pause {
				command = "pause"
			}
			return one([]string{"rollout", command, target, "-n", ns}, "deployment "+name+" "+verb), nil
		case Rollouts:
			return one(actionPatch(kind, name, ns, map[string]any{"spec": map[string]any{"paused": pause}}, false), "rollout "+name+" "+verb), nil
		}
		return ActionPlan{}, unsupportedAction(action, kind)
	case "rollout_promote":
		if kind != Rollouts {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		steps := [][]string{actionPatch(kind, name, ns, map[string]any{"status": map[string]any{"pauseConditions": nil}}, true)}
		full := pBool("full")
		suffix := ""
		if full {
			steps = append(steps, actionPatch(kind, name, ns, map[string]any{"status": map[string]any{"promoteFull": true}}, true))
			suffix = " (full)"
		}
		steps = append(steps, actionPatch(kind, name, ns, map[string]any{"spec": map[string]any{"paused": false}}, false))
		return ActionPlan{Steps: steps, Message: "rollout " + name + " promoted" + suffix}, nil
	case "rollout_abort", "rollout_retry":
		if kind != Rollouts {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		abort, verb := action == "rollout_abort", "retrying"
		if abort {
			verb = "aborted"
		}
		return one(actionPatch(kind, name, ns, map[string]any{"status": map[string]any{"abort": abort}}, true), "rollout "+name+" "+verb), nil
	case "argocd_sync":
		if kind != Applications {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		prune := pBool("prune")
		if prune {
			if e := confirm("sync with prune deletes resources"); e != nil {
				return ActionPlan{}, e
			}
		}
		revision := pString("revision")
		if revision == nil {
			revision = stringAt(application, "/spec/source/targetRevision")
		}
		if revision == nil {
			value := "HEAD"
			revision = &value
		}
		body := map[string]any{"operation": map[string]any{"initiatedBy": map[string]any{"username": "otto"}, "sync": map[string]any{"revision": *revision, "prune": prune, "syncStrategy": map[string]any{"hook": map[string]any{}}}}}
		suffix := ""
		if prune {
			suffix = " (prune)"
		}
		return one(actionPatch(kind, name, ns, body, false), fmt.Sprintf("sync requested for application %s @ %s%s", name, *revision, suffix)), nil
	case "argocd_refresh":
		if kind != Applications {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		value, prefix := "normal", ""
		if pBool("hard") {
			value, prefix = "hard", "hard "
		}
		return one([]string{"annotate", target, "-n", ns, "argocd.argoproj.io/refresh=" + value, "--overwrite"}, prefix+"refresh requested for application "+name), nil
	case "argocd_terminate_op":
		if kind != Applications {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		return one([]string{"patch", target, "-n", ns, "--type", "json", "-p", `[{"op":"remove","path":"/operation"}]`}, "operation terminated on application "+name), nil
	case "argocd_app_restart":
		if kind != Applications {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		if inputs.Application == nil {
			return ActionPlan{}, core.Error{Kind: core.Internal, Detail: "application manifest required to plan a restart"}
		}
		wantKind, wantName := pString("resource_kind"), pString("resource_name")
		destNS := strDefault(application, "/spec/destination/namespace", ns)
		steps := [][]string{}
		restarted := []string{}
		for _, r := range arrAt(application, "/status/resources") {
			rk := strAt(r, "/kind")
			k, ok := KindFromK8s(rk)
			if !ok || k != Deployments && k != StatefulSets && k != DaemonSets && k != Rollouts {
				continue
			}
			if wantKind != nil {
				w := asciiLower(*wantKind)
				if w != asciiLower(rk) && w != string(k) {
					continue
				}
			}
			rn := strAt(r, "/name")
			if rn == "" || wantName != nil && *wantName != rn {
				continue
			}
			rns := strDefault(r, "/namespace", destNS)
			step, e := restartStep(k, rn, rns, now)
			if e != nil {
				return ActionPlan{}, e
			}
			steps = append(steps, step)
			restarted = append(restarted, rk+"/"+rn)
		}
		if len(steps) == 0 {
			return invalid("application has no Deployment/StatefulSet/DaemonSet/Rollout resources to restart")
		}
		return ActionPlan{Steps: steps, Message: "restarted " + strings.Join(restarted, ", ")}, nil
	case "cronjob_trigger":
		if kind != CronJobs {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		job := ManualJobName(name, now)
		return one([]string{"create", "job", "--from=cronjob/" + name, job, "-n", ns}, "job "+job+" created from cronjob "+name), nil
	case "cronjob_suspend", "cronjob_resume":
		if kind != CronJobs {
			return ActionPlan{}, unsupportedAction(action, kind)
		}
		suspend, verb := action == "cronjob_suspend", "resumed"
		if suspend {
			verb = "suspended"
		}
		return one(actionPatch(kind, name, ns, map[string]any{"spec": map[string]any{"suspend": suspend}}, false), "cronjob "+name+" "+verb), nil
	}
	return invalid(fmt.Sprintf("unknown action '%s'", action))
}

func ExecuteAction(ctx context.Context, k *Kubectl, req ActionRequest) (ActionResponse, error) {
	return executeAction(ctx, k, req, nil)
}
func ExecuteActionAuthorized(ctx context.Context, k *Kubectl, req ActionRequest, access *Access, user identity.User, clusterID string) (ActionResponse, error) {
	if access == nil {
		return ActionResponse{}, core.Error{Kind: core.Internal, Detail: "Kubernetes action access not configured"}
	}
	return executeAction(ctx, k, req, func(ctx context.Context, req ActionRequest) error {
		return access.CheckAction(ctx, user, clusterID, req)
	})
}

// CheckAction applies the same resource scope before preparing kubectl and
// again before execution, so an action cannot resolve credentials on denial.
func (a *Access) CheckAction(ctx context.Context, user identity.User, clusterID string, req ActionRequest) error {
	operation, err := ActionOperation(req.Action)
	if err != nil {
		return err
	}
	kind, ok := ParseKind(req.Kind)
	if !ok {
		return core.Error{Kind: core.Invalid, Detail: "unknown resource kind"}
	}
	var ns *string
	if !strings.HasPrefix(strings.TrimSpace(req.Action), "argocd_") && kind.Namespaced() {
		ns = &req.NS
	}
	return a.Check(ctx, user, clusterID, operation, ns)
}
func executeAction(ctx context.Context, k *Kubectl, req ActionRequest, authorize func(context.Context, ActionRequest) error) (ActionResponse, error) {
	if authorize != nil {
		if e := authorize(ctx, req); e != nil {
			return ActionResponse{}, e
		}
	}
	now := time.Now().UTC()
	var app *any
	if NeedsApplication(strings.TrimSpace(req.Action)) {
		var e error
		var manifest any
		manifest, e = GetOne(ctx, k, Applications, &req.NS, strings.TrimSpace(req.Name))
		if e != nil {
			return ActionResponse{}, e
		}
		app = &manifest
	}
	plan, e := PlanAction(req, now, ActionInputs{Application: app})
	if e != nil {
		return ActionResponse{}, e
	}
	outputs := []string{}
	ok := true
	for _, step := range plan.Steps {
		if authorize != nil {
			if e := authorize(ctx, req); e != nil {
				return ActionResponse{}, e
			}
		}
		var out CLIOutput
		var e error
		if plan.TolerateNonzero {
			out, e = k.RunTolerant(ctx, step, DefaultTimeout)
		} else {
			out, e = k.Run(ctx, step...)
		}
		if e != nil {
			return ActionResponse{}, e
		}
		text := out.Stdout
		if plan.TolerateNonzero {
			if out.Status != 0 {
				ok = false
			}
			if stderr := strings.TrimSpace(out.Stderr); stderr != "" {
				text += Redact(stderr)
			}
		}
		if text = strings.TrimSpace(text); text != "" {
			outputs = append(outputs, text)
		}
	}
	message := plan.Message
	if !ok {
		message += " — not complete"
	}
	var output *string
	if len(outputs) > 0 {
		v := strings.Join(outputs, "\n")
		output = &v
	}
	return ActionResponse{OK: ok, Message: message, Output: output}, nil
}
