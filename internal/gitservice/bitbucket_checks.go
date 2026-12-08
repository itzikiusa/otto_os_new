package gitservice

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type bitbucketRules struct {
	Restrictions     []any      `json:"restrictions"`
	Model            any        `json:"model"`
	DefaultReviewers [][]string `json:"default_reviewers"`
	HasDefaults      bool       `json:"has_defaults"`
}

func isBitbucketCheckKind(kind string) bool {
	switch kind {
	case "require_approvals_to_merge",
		"require_default_reviewer_approvals_to_merge",
		"require_no_changes_requested",
		"require_tasks_to_be_completed",
		"require_passing_builds_to_merge":
		return true
	default:
		return false
	}
}

func (b *Bitbucket) mergeRules(ctx context.Context, r RemoteRef) *bitbucketRules {
	path := fmt.Sprintf("/repositories/%s/%s/branch-restrictions?pagelen=100", r.Owner, r.Repo)
	req, err := b.request(ctx, "GET", path, false, nil)
	if err != nil {
		return nil
	}
	key := "bitbucket-rules:" + providerPageKey(b.url(path), req.Header)
	if body, ok := b.http.cache.lookup.get(key); ok {
		if body == "none" {
			return nil
		}
		var cached bitbucketRules
		if json.Unmarshal([]byte(body), &cached) == nil {
			return &cached
		}
	}
	rows, err := b.rows(ctx, path, false)
	if err != nil {
		b.http.cache.lookup.put(key, "none")
		return nil
	}
	rules := &bitbucketRules{Restrictions: []any{}}
	usesModel := false
	usesDefaults := false
	for _, row := range rows {
		kind := valueString(row, "kind")
		if !isBitbucketCheckKind(kind) {
			continue
		}
		rules.Restrictions = append(rules.Restrictions, row)
		if valueString(row, "branch_match_kind") == "branching_model" {
			usesModel = true
		}
		if kind == "require_default_reviewer_approvals_to_merge" {
			usesDefaults = true
		}
	}
	if usesModel {
		if m, mErr := b.value(ctx, "GET", fmt.Sprintf("/repositories/%s/%s/branching-model", r.Owner, r.Repo), nil, false); mErr == nil {
			rules.Model = m
		}
	}
	if usesDefaults {
		if vals, dErr := b.rows(ctx, fmt.Sprintf("/repositories/%s/%s/effective-default-reviewers?pagelen=100", r.Owner, r.Repo), false); dErr == nil {
			rules.HasDefaults = true
			for _, v := range vals {
				u := valueAt(v, "user")
				if u == nil {
					u = v
				}
				keys := []string{}
				if uuid := strings.TrimSpace(valueString(u, "uuid")); uuid != "" {
					keys = append(keys, strings.ToLower(uuid))
				}
				if acct := strings.TrimSpace(valueString(u, "account_id")); acct != "" {
					keys = append(keys, acct)
				}
				if len(keys) > 0 {
					rules.DefaultReviewers = append(rules.DefaultReviewers, keys)
				}
			}
		}
	}
	if raw, mErr := json.Marshal(rules); mErr == nil {
		b.http.cache.lookup.put(key, string(raw))
	}
	return rules
}

func (b *Bitbucket) prOpenTasks(ctx context.Context, r RemoteRef, n uint64) *uint32 {
	rows, err := b.rows(ctx, bitbucketPRPath(r, fmt.Sprintf("/%d/tasks?pagelen=100", n)), true)
	if err != nil {
		return nil
	}
	var open uint32
	for _, row := range rows {
		if valueString(row, "state") != "RESOLVED" {
			open++
		}
	}
	return &open
}

func bitbucketGlobMatch(pattern, name string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == name
	}
	first, last := parts[0], parts[len(parts)-1]
	if !strings.HasPrefix(name, first) || len(name) < len(first)+len(last) || !strings.HasSuffix(name, last) {
		return false
	}
	rest := name[len(first) : len(name)-len(last)]
	for _, mid := range parts[1 : len(parts)-1] {
		idx := strings.Index(rest, mid)
		if idx < 0 {
			return false
		}
		rest = rest[idx+len(mid):]
	}
	return true
}

func bitbucketRuleApplies(rule any, dest string, model any) bool {
	if valueString(rule, "branch_match_kind") == "branching_model" {
		if model == nil {
			return false
		}
		bt := valueString(rule, "branch_type")
		if bt == "development" || bt == "production" {
			if enabled := valueBool(model, bt, "enabled"); enabled != nil && !*enabled {
				return false
			}
			target := valueString(model, bt, "branch", "name")
			return target != "" && target == dest
		}
		for _, item := range valueArray(model, "branch_types") {
			prefix := valueString(item, "prefix")
			if valueString(item, "kind") == bt && prefix != "" && strings.HasPrefix(dest, prefix) {
				return true
			}
		}
		return false
	}
	pattern := valueString(rule, "pattern")
	return pattern != "" && bitbucketGlobMatch(pattern, dest)
}

func bbPlural(n uint64, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func bitbucketMergeChecks(rules *bitbucketRules, dest string, pr any, ci CIStatus, openTasks *uint32) []PrMergeCheck {
	if rules == nil || len(rules.Restrictions) == 0 {
		return nil
	}
	required := func(kind string) (uint64, bool) {
		found := false
		var maxVal uint64
		for _, rule := range rules.Restrictions {
			if valueString(rule, "kind") != kind || !bitbucketRuleApplies(rule, dest, rules.Model) {
				continue
			}
			v := valueUint(rule, "value")
			if !found || v > maxVal {
				maxVal = v
				found = true
			}
		}
		return maxVal, found
	}
	participants := valueArray(pr, "participants")
	approved := []any{}
	for _, p := range participants {
		if v := valueBool(p, "approved"); v != nil && *v {
			approved = append(approved, p)
		}
	}
	out := []PrMergeCheck{}
	if n, ok := required("require_approvals_to_merge"); ok {
		if n < 1 {
			n = 1
		}
		have := uint64(len(approved))
		out = append(out, PrMergeCheck{
			Key: "approvals", Label: "At least " + bbPlural(n, "approval", "approvals"),
			Passed: have >= n, Detail: ptr(fmt.Sprintf("%d of %d", have, n)),
		})
	}
	if n, ok := required("require_default_reviewer_approvals_to_merge"); ok && rules.HasDefaults {
		if n < 1 {
			n = 1
		}
		var have uint64
		for _, p := range approved {
			u := valueAt(p, "user")
			uUUID := strings.ToLower(strings.TrimSpace(valueString(u, "uuid")))
			uAcct := strings.TrimSpace(valueString(u, "account_id"))
			matched := false
			for _, keys := range rules.DefaultReviewers {
				for _, k := range keys {
					if (uUUID != "" && k == uUUID) || (uAcct != "" && k == uAcct) {
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
			if matched {
				have++
			}
		}
		out = append(out, PrMergeCheck{
			Key: "default_reviewer_approvals", Label: "At least " + bbPlural(n, "approval", "approvals") + " from default reviewers",
			Passed: have >= n, Detail: ptr(fmt.Sprintf("%d of %d", have, n)),
		})
	}
	if _, ok := required("require_no_changes_requested"); ok {
		var asked uint64
		for _, p := range participants {
			if strings.EqualFold(valueString(p, "state"), "changes_requested") {
				asked++
			}
		}
		var detail *string
		if asked > 0 {
			detail = ptr(bbPlural(asked, "reviewer", "reviewers") + " requested changes")
		}
		out = append(out, PrMergeCheck{
			Key: "no_changes_requested", Label: "No changes requested",
			Passed: asked == 0, Detail: detail,
		})
	}
	if _, ok := required("require_tasks_to_be_completed"); ok {
		open := valueUint(pr, "task_count")
		if openTasks != nil {
			open = uint64(*openTasks)
		}
		var detail *string
		if open > 0 {
			detail = ptr(bbPlural(open, "open task", "open tasks"))
		}
		out = append(out, PrMergeCheck{
			Key: "tasks", Label: "All tasks resolved",
			Passed: open == 0, Detail: detail,
		})
	}
	if n, ok := required("require_passing_builds_to_merge"); ok {
		if n < 1 {
			n = 1
		}
		passed, failed := uint64(ci.Passed), uint64(ci.Failed)
		var running uint64
		if uint64(ci.Total) > passed+failed {
			running = uint64(ci.Total) - passed - failed
		}
		detail := fmt.Sprintf("%d of %d successful", passed, n)
		if failed > 0 {
			detail += fmt.Sprintf(", %d failed", failed)
		}
		if running > 0 {
			detail += fmt.Sprintf(", %d in progress", running)
		}
		out = append(out, PrMergeCheck{
			Key: "builds", Label: "At least " + bbPlural(n, "successful build", "successful builds"),
			Passed: passed >= n && failed == 0 && running == 0, Detail: ptr(detail),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
