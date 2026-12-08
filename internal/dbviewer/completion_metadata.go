package dbviewer

import (
	"otto/internal/dbdrivers/completion"
	"otto/internal/dbdrivers/model"
	"sort"
)

func mongoCompletionCollection(ctx model.CompletionContext) *string {
	var node *string
	if ctx.Node != nil {
		if value := model.ParseNodePath(*ctx.Node).Get("coll"); value != nil {
			node = value
		}
	}
	if resolved, isSQL := mongoResolveSQLCollection(ctx.Prefix, ctx.Suffix, node); isSQL {
		return resolved
	}
	parsed := completion.AnalyzeMongo(ctx.Prefix)
	if parsed.Expect != completion.MongoField {
		return nil
	}
	if parsed.Collection != nil {
		return parsed.Collection
	}
	return node
}

func mongoCompletionFields(detail model.ObjectDetail) []model.FieldSnap {
	extra, _ := mongoSchemaExtra(detail.Extra).(map[string]any)
	types := map[string]*string{}
	for _, key := range []string{"sampled_fields", "sampled_path_types"} {
		if fields, ok := extra[key].(map[string]any); ok {
			for name, value := range fields {
				text := value.(string)
				types[name] = &text
			}
		}
	}
	if paths, ok := extra["sampled_paths"].([]any); ok {
		for _, value := range paths {
			name := value.(string)
			if _, exists := types[name]; !exists {
				types[name] = nil
			}
		}
	}
	fields := []model.FieldSnap{}
	seen := map[string]bool{}
	for _, index := range detail.Indexes {
		for _, name := range index.Columns {
			if seen[name] {
				continue
			}
			seen[name] = true
			rank := model.RankIndex
			if name == "_id" {
				rank = model.RankPK
			} else if index.Unique {
				rank = model.RankUnique
			}
			fields = append(fields, model.FieldSnap{Name: name, Type: types[name], Rank: rank})
			delete(types, name)
		}
	}
	names := make([]string, 0, len(types))
	for name := range types {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fields = append(fields, model.FieldSnap{Name: name, Type: types[name], Rank: model.RankPlain})
	}
	return fields
}
