package dbviewer

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/redis"
)

func multiRunTargetLabel(c connectionsrepo.Connection, node *string) string {
	scope := model.ParseScope(node)
	if scope == nil {
		return c.Name
	}
	if scope.Kind == model.ScopeKeyspace {
		return c.Name + " · db" + strconv.FormatInt(scope.Index, 10)
	}
	return c.Name + " · " + scope.Name
}

// MultiRunPlan preserves the source service layer: HTTP must authorize every
// distinct target before calling it. Native topology probes use the ordinary
// read-only execution policy with history disabled; this is never a write run.
func (s *Service) MultiRunPlan(ctx context.Context, user string, spec MultiRunSpec) (MultiRunPlan, error) {
	invalid := func(detail string) (MultiRunPlan, error) {
		return MultiRunPlan{}, core.Error{Kind: core.Invalid, Detail: detail}
	}
	if strings.TrimSpace(spec.Statement) == "" {
		return invalid("empty statement")
	}
	if len(spec.Targets) == 0 {
		return invalid("pick at least one target")
	}
	if len(spec.Targets) > MultiRunMaxTargets {
		return invalid(fmt.Sprintf("%d targets — a multi-run may address at most 50", len(spec.Targets)))
	}
	conns := make([]connectionsrepo.Connection, 0, len(spec.Targets))
	var engine model.Engine
	seen := map[string]bool{}
	for _, target := range spec.Targets {
		c, e := s.connections.Get(ctx, target.ConnectionID)
		if e != nil {
			return MultiRunPlan{}, e
		}
		current, ok := engineForKind(c.Kind)
		if !ok {
			return invalid(fmt.Sprintf("connection '%s' is not a queryable database", c.Name))
		}
		if len(conns) == 0 {
			engine = current
		} else if engine != current {
			return invalid(fmt.Sprintf("all targets must use the same engine — '%s' is %s but the first target is %s", c.Name, current, engine))
		}
		node := canonicalNode(target.Node)
		key := c.ID + "\x00"
		if node != nil {
			key += *node
		}
		if seen[key] {
			return invalid(fmt.Sprintf("target '%s' is listed twice", multiRunTargetLabel(c, node)))
		}
		seen[key] = true
		if target.ClusterMode == "custom" {
			name := ""
			if target.ClusterName != nil {
				name = strings.TrimSpace(*target.ClusterName)
			}
			if !validMultiRunClusterName(name) {
				return invalid(fmt.Sprintf("target '%s': cluster name must be letters, digits, _ - . { } (got `%s`)", c.Name, multiRunClip(name, 40)))
			}
		}
		conns = append(conns, c)
	}
	placeholders := MultiRunPlaceholderNames(spec.Statement, engine)
	missing := []string{}
	for _, name := range placeholders {
		found := false
		for _, p := range spec.Params {
			if p.Name == name {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, ":"+name)
		}
	}
	if len(missing) > 0 {
		return invalid("no value for placeholder(s) " + strings.Join(missing, ", "))
	}
	warnings := []string{}
	for _, p := range spec.Params {
		used := false
		for _, name := range placeholders {
			if p.Name == name {
				used = true
				break
			}
		}
		if !used {
			if len(p.Values) > 1 {
				return invalid(fmt.Sprintf("parameter `%s` is not used by the script — sweeping it would run the same statement %d times", p.Name, len(p.Values)))
			}
			warnings = append(warnings, fmt.Sprintf("parameter `%s` is not used by the script", p.Name))
		}
	}
	combos, e := ExpandMultiRunValues(spec.Params)
	if e != nil {
		return MultiRunPlan{}, e
	}
	total := len(combos) * len(spec.Targets)
	if total > MultiRunMaxRuns {
		return invalid(fmt.Sprintf("%d target(s) × %d value combination(s) = %d runs (max 200)", len(spec.Targets), len(combos), total))
	}
	rendered := make([]string, len(combos))
	hasDDL := false
	for i, combo := range combos {
		values := map[string]string{}
		for _, v := range combo {
			for _, p := range spec.Params {
				if p.Name == v.Name {
					rendered, e := RenderMultiRunValue(v.Name, v.Value, p.Type, p.Escape, engine)
					if e != nil {
						return MultiRunPlan{}, e
					}
					values[v.Name] = rendered
					break
				}
			}
		}
		rendered[i] = SubstituteMultiRun(spec.Statement, engine, values)
		if engine == model.Clickhouse && HasMultiRunClusterDDL(rendered[i]) {
			hasDDL = true
		}
	}
	probes := make([]*TargetCluster, len(spec.Targets))
	// Source batches at most four topology probes and waits for each chunk.
	for start := 0; start < len(spec.Targets); start += 4 {
		var group sync.WaitGroup
		for i := start; i < min(start+4, len(spec.Targets)); i++ {
			group.Add(1)
			go func(i int) {
				defer group.Done()
				probes[i] = s.planTargetCluster(ctx, spec.Targets[i], user, engine, hasDDL)
			}(i)
		}
		group.Wait()
	}
	targets := make([]PlannedTarget, len(conns))
	for i, c := range conns {
		node := canonicalNode(spec.Targets[i].Node)
		targets[i] = PlannedTarget{Index: i, ConnectionID: c.ID, ConnectionName: c.Name, Environment: c.Environment, ReadOnly: c.ReadOnly, Guarded: c.IsWriteGuarded(), Node: node, Label: multiRunTargetLabel(c, node), Cluster: probes[i]}
	}
	runs := make([]PlannedRun, 0, total)
	writeCount := 0
	needsConfirm := false
	for ti, target := range targets {
		for ci, combo := range combos {
			statement := rendered[ci]
			onCluster, skipped := []string{}, []string{}
			if target.Cluster != nil && target.Cluster.Applied != nil {
				r := RewriteMultiRunCluster(statement, *target.Cluster.Applied)
				statement, onCluster, skipped = r.Statement, r.Injected, r.Skipped
			}
			write := StatementIsWrite(ctx, s.parser, engine, statement)
			if write {
				writeCount++
			}
			confirm := !spec.ReadOnly && target.Guarded && (write || engine == model.Redis && redis.StatementUsesKeys(statement))
			needsConfirm = needsConfirm || confirm
			label := target.Label
			if text := MultiRunValuesLabel(combo); text != "" {
				label += " · " + text
			}
			values := make([]ParamValue, len(combo))
			copy(values, combo)
			runs = append(runs, PlannedRun{Index: len(runs), Target: ti, Values: values, Label: label, Statement: statement, OnCluster: onCluster, ClusterSkipped: skipped, IsWrite: write, NeedsConfirm: confirm})
		}
	}
	if spec.ReadOnly && writeCount > 0 {
		warnings = append(warnings, fmt.Sprintf("this multi-run is read-only, but %d run(s) are classified as writes/DDL — it will be refused", writeCount))
	}
	if !spec.ReadOnly {
		for ti, target := range targets {
			writes := false
			for _, run := range runs {
				if run.Target == ti && run.IsWrite {
					writes = true
					break
				}
			}
			if writes && target.Guarded {
				enforced, e := s.IsEnforced(ctx, target.ConnectionID)
				if e != nil {
					return MultiRunPlan{}, e
				}
				if enforced {
					kind := "production"
					if target.ReadOnly {
						kind = "read-only"
					}
					warnings = append(warnings, fmt.Sprintf("%s: access-enforced %s connection — its writes will be refused (production / read-only changes need an approved reviewed change)", target.Label, kind))
				}
			}
		}
	}
	for _, target := range targets {
		c := target.Cluster
		if c != nil && (c.Source == "ambiguous" || c.Source == "probe_failed") {
			note := ""
			if c.Note != nil {
				note = *c.Note
			}
			warnings = append(warnings, target.Label+": no ON CLUSTER — "+note)
		}
	}
	return MultiRunPlan{Engine: engine, Placeholders: placeholders, Targets: targets, Runs: runs, WriteCount: writeCount, NeedsConfirm: needsConfirm, Warnings: warnings, PlanHash: MultiRunPlanHash(targets, runs)}, nil
}
func (s *Service) planTargetCluster(ctx context.Context, target MultiRunTarget, user string, engine model.Engine, hasDDL bool) *TargetCluster {
	if engine != model.Clickhouse {
		return nil
	}
	mode := target.ClusterMode
	if mode == "" {
		mode = "auto"
	}
	out := &TargetCluster{Mode: mode, Source: "not_needed", Candidates: []string{}}
	pointer := func(s string) *string { return &s }
	switch mode {
	case "off":
		out.Note = pointer("ON CLUSTER turned off for this target")
	case "custom":
		if target.ClusterName != nil {
			out.Applied = pointer(strings.TrimSpace(*target.ClusterName))
		}
		out.Note = pointer("cluster chosen by you")
	default:
		if !hasDDL {
			return out
		}
		macro, rows, engine, e := s.probeClickhouseCluster(ctx, target.ConnectionID, user, canonicalNode(target.Node))
		if e != nil {
			out.Source = "probe_failed"
			out.Note = pointer("could not read the cluster topology: " + multiRunClip(e.Error(), 200))
			return out
		}
		decision := DecideMultiRunCluster(macro, rows, func() string {
			if engine != nil {
				return *engine
			}
			return ""
		}())
		out.Detected = clonePointer(decision.Cluster)
		out.Applied = clonePointer(decision.Cluster)
		out.Source = decision.Source
		out.Candidates = decision.Candidates
		out.DatabaseEngine = engine
		out.Note = decision.Note
	}
	return out
}
func multiRunCellString(value any) *string {
	if value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		var out strings.Builder
		if appendFingerprintJSON(&out, value) != nil {
			b, e := json.Marshal(value)
			if e != nil {
				return nil
			}
			text = string(b)
		} else {
			text = out.String()
		}
	}
	return &text
}
func multiRunCellUint(value any) uint64 {
	switch v := value.(type) {
	case string:
		n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		return n
	case json.Number:
		n, _ := strconv.ParseUint(string(v), 10, 64)
		return n
	case uint64:
		return v
	case int64:
		if v >= 0 {
			return uint64(v)
		}
	}
	return 0
}
func (s *Service) probeClickhouseCluster(ctx context.Context, id, user string, node *string) (string, []ClusterRow, *string, error) {
	probe := func(statement string) (model.QueryResult, error) {
		cap := uint64(1000)
		return s.runWith(ctx, id, user, model.QueryRequest{Statement: statement, Node: node, MaxRows: &cap}, true, false)
	}
	macros, e := probe("SELECT macro, substitution FROM system.macros")
	if e != nil {
		return "", nil, nil, e
	}
	macro := ""
	for _, r := range macros.Rows {
		if len(r) > 1 {
			key := multiRunCellString(r[0])
			if key != nil && *key == "cluster" {
				if value := multiRunCellString(r[1]); value != nil {
					macro = *value
				}
				break
			}
		}
	}
	clusters, e := probe("SELECT cluster, count() AS hosts, countIf(is_local) AS local_hosts, countIf(NOT (host_address LIKE '127.%' OR host_address = '::1' OR host_name = 'localhost')) AS remote_hosts FROM system.clusters GROUP BY cluster ORDER BY cluster")
	if e != nil {
		return "", nil, nil, e
	}
	cell := func(row []any, i int) any {
		if i < len(row) {
			return row[i]
		}
		return nil
	}
	rows := []ClusterRow{}
	for _, r := range clusters.Rows {
		if name := multiRunCellString(cell(r, 0)); name != nil {
			rows = append(rows, ClusterRow{*name, multiRunCellUint(cell(r, 1)), multiRunCellUint(cell(r, 2)), multiRunCellUint(cell(r, 3))})
		}
	}
	where := "currentDatabase()"
	if scope := model.ParseScope(node); scope != nil {
		if db := scope.Database(); db != nil {
			where = "'" + strings.ReplaceAll(strings.ReplaceAll(*db, `\`, `\\`), `'`, `\'`) + "'"
		}
	}
	engine, e := probe("SELECT engine FROM system.databases WHERE name = " + where)
	if e != nil {
		return "", nil, nil, e
	}
	var name *string
	if len(engine.Rows) > 0 {
		name = multiRunCellString(cell(engine.Rows[0], 0))
	}
	return macro, rows, name, nil
}
