package dbviewer

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

func (s *Service) Capabilities(ctx context.Context, id, user string) (model.Capabilities, error) {
	if e := s.Authorize(ctx, id, user, nil, "discover"); e != nil {
		return model.Capabilities{}, e
	}
	c, e := s.connections.Get(ctx, id)
	if e != nil {
		return model.Capabilities{}, e
	}
	engine, ok := engineForKind(c.Kind)
	if !ok {
		return model.Capabilities{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("connection kind '%s' is not a browsable database", c.Kind.String())}
	}
	driver, e := s.registry.Get(engine)
	if e != nil {
		return model.Capabilities{}, e
	}
	return driver.Capabilities(), nil
}
func (s *Service) authorizeSnapshot(ctx context.Context, snap accessSnapshot, user string, node *string, operation string) error {
	return s.access.checkWith(ctx, snap.connection, snap.policy, user, accessChild(node), operation)
}
func (s *Service) authorizeNodes(ctx context.Context, snap accessSnapshot, user string, nodes []string, operation string) ([]bool, error) {
	children := make([]*string, len(nodes))
	for i, node := range nodes {
		children[i] = accessChild(&node)
	}
	return s.access.checkMany(ctx, snap.connection, snap.policy, user, children, operation)
}
func (s *Service) SchemaRoot(ctx context.Context, id, user string) ([]model.SchemaNode, error) {
	r, e := s.resolve(ctx, id, user, nil, "discover", false)
	if e != nil {
		return nil, e
	}
	defer r.release()
	nodes, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) ([]model.SchemaNode, error) { return r.driver.SchemaRoot(run, r.config) })
	if e != nil {
		return nil, e
	}
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return nil, e
	}
	ids := make([]string, len(nodes))
	for i, node := range nodes {
		ids[i] = node.ID
	}
	allowed, e := s.authorizeNodes(ctx, snap, user, ids, "db_browse")
	if e != nil {
		return nil, e
	}
	visible := []model.SchemaNode{}
	for i, node := range nodes {
		if allowed[i] {
			visible = append(visible, node)
		}
	}
	if e = s.authorizeSnapshot(ctx, snap, user, nil, "discover"); e != nil {
		return nil, e
	}
	return visible, nil
}
func (s *Service) SchemaChildren(ctx context.Context, id, user, path string, filter *string) ([]model.SchemaNode, error) {
	return s.SchemaChildrenWithCounts(ctx, id, user, path, filter, false)
}
func (s *Service) SchemaChildrenWithCounts(ctx context.Context, id, user, path string, filter *string, counts bool) ([]model.SchemaNode, error) {
	r, e := s.resolve(ctx, id, user, accessChild(&path), "db_browse", false)
	if e != nil {
		return nil, e
	}
	defer r.release()
	if filter != nil {
		value := strings.TrimSpace(*filter)
		if value == "" {
			filter = nil
		} else {
			filter = &value
		}
	}
	result, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) ([]model.SchemaNode, error) {
		return r.driver.SchemaChildrenWithCounts(run, r.config, model.ParseNodePath(path), filter, counts)
	})
	if e != nil {
		return nil, e
	}
	if e = s.Authorize(ctx, id, user, &path, "db_browse"); e != nil {
		return nil, e
	}
	return result, nil
}

// SchemaNodeCounts computes lazy count badges for requested labels under path,
// enforcing scoped db_browse authorization even when labels is empty and using
// optional driver pushdown (model.SchemaNodeCounter) when available.
func (s *Service) SchemaNodeCounts(ctx context.Context, id, user, path string, labels []string) ([]model.SchemaCountEntry, error) {
	if e := s.Authorize(ctx, id, user, &path, "db_browse"); e != nil {
		return nil, e
	}
	if len(labels) == 0 {
		return []model.SchemaCountEntry{}, nil
	}
	r, e := s.resolve(ctx, id, user, accessChild(&path), "db_browse", false)
	if e != nil {
		return nil, e
	}
	defer r.release()
	if counter, ok := r.driver.(model.SchemaNodeCounter); ok {
		entries, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) ([]model.SchemaCountEntry, error) {
			return counter.SchemaNodeCounts(run, r.config, model.ParseNodePath(path), labels)
		})
		if e != nil {
			return nil, e
		}
		if e = s.Authorize(ctx, id, user, &path, "db_browse"); e != nil {
			return nil, e
		}
		if entries == nil {
			return []model.SchemaCountEntry{}, nil
		}
		return entries, nil
	}
	nodes, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) ([]model.SchemaNode, error) {
		return r.driver.SchemaChildrenWithCounts(run, r.config, model.ParseNodePath(path), nil, true)
	})
	if e != nil {
		return nil, e
	}
	if e = s.Authorize(ctx, id, user, &path, "db_browse"); e != nil {
		return nil, e
	}
	wanted := make(map[string]struct{}, len(labels))
	for _, label := range labels {
		wanted[label] = struct{}{}
	}
	entries := []model.SchemaCountEntry{}
	for i := range nodes {
		if nodes[i].Detail == nil || *nodes[i].Detail == "" {
			continue
		}
		if _, ok := wanted[nodes[i].Label]; ok {
			entries = append(entries, model.SchemaCountEntry{Label: nodes[i].Label, Detail: *nodes[i].Detail})
		}
	}
	return entries, nil
}
func (s *Service) SearchObjects(ctx context.Context, id, user string, req model.ObjectSearchReq) (model.ObjectSearchResult, error) {
	if strings.TrimSpace(req.Q) == "" {
		return model.ObjectSearchResult{Supported: true, Hits: []model.ObjectHit{}}, nil
	}
	r, e := s.resolve(ctx, id, user, nil, "discover", false)
	if e != nil {
		return model.ObjectSearchResult{}, e
	}
	defer r.release()
	result, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) (model.ObjectSearchResult, error) {
		return r.driver.SearchObjects(run, r.config, req)
	})
	if e != nil {
		return model.ObjectSearchResult{}, e
	}
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return model.ObjectSearchResult{}, e
	}
	schemas := make([]string, len(result.Hits))
	for i, hit := range result.Hits {
		schemas[i] = hit.Schema
	}
	allowed, e := s.authorizeNodes(ctx, snap, user, schemas, "db_browse")
	if e != nil {
		return model.ObjectSearchResult{}, e
	}
	visible := []model.ObjectHit{}
	distinct := map[string]bool{}
	for i, hit := range result.Hits {
		if allowed[i] {
			visible = append(visible, hit)
			distinct[hit.Schema] = true
		}
	}
	result.Hits = visible
	result.Scanned = uint64(len(distinct))
	if e = s.authorizeSnapshot(ctx, snap, user, nil, "discover"); e != nil {
		return model.ObjectSearchResult{}, e
	}
	return result, nil
}

type optionalScope struct {
	present bool
	value   string
}

func scopeKey(value *string) optionalScope {
	if value == nil {
		return optionalScope{}
	}
	return optionalScope{true, *value}
}
func (k optionalScope) pointer() *string {
	if !k.present {
		return nil
	}
	value := k.value
	return &value
}
func (s *Service) ObjectDetail(ctx context.Context, id, user, path string, approxRowCount bool) (model.ObjectDetail, error) {
	child := accessChild(&path)
	r, e := s.resolve(ctx, id, user, child, "db_browse", false)
	if e != nil {
		return model.ObjectDetail{}, e
	}
	defer r.release()
	result, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) (model.ObjectDetail, error) {
		return r.driver.ObjectDetailWithOpts(run, r.config, model.ParseNodePath(path), approxRowCount)
	})
	if e != nil {
		return model.ObjectDetail{}, e
	}
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return model.ObjectDetail{}, e
	}
	if snap.policy.Mode == access.Enforced {
		scopes := make([]optionalScope, len(result.ForeignKeys))
		uniqueSet := map[optionalScope]bool{}
		for i, key := range result.ForeignKeys {
			target := key.RefSchema
			if target == nil {
				target = child
			}
			scopes[i] = scopeKey(accessChild(target))
			uniqueSet[scopes[i]] = true
		}
		unique := make([]optionalScope, 0, len(uniqueSet))
		for scope := range uniqueSet {
			unique = append(unique, scope)
		}
		sort.Slice(unique, func(i, j int) bool {
			if unique[i].present != unique[j].present {
				return !unique[i].present
			}
			return unique[i].value < unique[j].value
		})
		children := make([]*string, len(unique))
		for i, scope := range unique {
			children[i] = scope.pointer()
		}
		allowed, e := s.access.checkMany(ctx, snap.connection, snap.policy, user, children, "db_browse")
		if e != nil {
			return model.ObjectDetail{}, e
		}
		decisions := map[optionalScope]bool{}
		for i, scope := range unique {
			decisions[scope] = allowed[i]
		}
		visible := []model.ForeignKey{}
		for i, key := range result.ForeignKeys {
			if decisions[scopes[i]] {
				visible = append(visible, key)
			}
		}
		result.ForeignKeys = visible
		if s.Authorize(ctx, id, user, nil, "db_browse") != nil {
			result.DDL = nil
		}
		if r.config.Engine == model.Mongodb && result.Kind == model.NodeCollection {
			result.Extra = mongoSchemaExtra(result.Extra)
		} else {
			result.Extra = nil
		}
	}
	if e = s.Authorize(ctx, id, user, &path, "db_browse"); e != nil {
		return model.ObjectDetail{}, e
	}
	return result, nil
}
func mongoSchemaExtra(extra any) any {
	object, ok := extra.(map[string]any)
	if !ok {
		return nil
	}
	out := map[string]any{}
	for _, key := range []string{"sampled_fields", "sampled_path_types"} {
		if fields, ok := object[key].(map[string]any); ok {
			types := map[string]any{}
			for name, value := range fields {
				if text, ok := value.(string); ok {
					types[name] = text
				}
			}
			out[key] = types
		}
	}
	if paths, ok := object["sampled_paths"].([]any); ok {
		values := []any{}
		for _, value := range paths {
			if text, ok := value.(string); ok {
				values = append(values, text)
			}
		}
		out["sampled_paths"] = values
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
