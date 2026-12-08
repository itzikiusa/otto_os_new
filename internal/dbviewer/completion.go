package dbviewer

import (
	"context"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/dbdrivers/completion"
	"otto/internal/dbdrivers/model"
)

type completionOutcome struct {
	response model.CompletionResponse
	err      error
}

func (s *Service) Completion(ctx context.Context, id, user string, request model.CompletionContext) (model.CompletionResponse, error) {
	node := request.Database
	if node == nil {
		node = request.Node
	}
	child := accessChild(node)
	r, e := s.resolve(ctx, id, user, child, "db_browse", true)
	if e != nil {
		return model.CompletionResponse{}, e
	}
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		r.release()
		return model.CompletionResponse{}, e
	}
	if snap.policy.Mode == access.Enforced && child == nil {
		r.release()
		return model.CompletionResponse{}, core.Error{Kind: core.Forbidden, Detail: "select an authorized database before requesting completion"}
	}
	// A superseding keystroke stops waiting but never aborts schema cache fill.
	run := auth.CarryRequestCredential(ctx, context.WithoutCancel(ctx))
	done := make(chan completionOutcome, 1)
	go func() {
		defer r.release()
		var result model.CompletionResponse
		var err error
		if snap.policy.Mode == access.Enforced {
			snapshot, buildErr := s.enforcedCompletionSnapshot(run, id, user, *child, r, request)
			err = buildErr
			if err == nil {
				result.Items = r.driver.AssembleCompletion(snapshot, request)
			}
		} else {
			result, err = model.RunWithLifecycle(run, r.config, func(native context.Context) (model.CompletionResponse, error) {
				return r.driver.Completion(native, r.config, request)
			})
		}
		if err == nil {
			completion.Finalize(&result, request.Prefix)
		}
		done <- completionOutcome{result, err}
	}()
	select {
	case <-ctx.Done():
		return model.CompletionResponse{}, ctx.Err()
	case output := <-done:
		return output.response, output.err
	}
}
func (s *Service) enforcedCompletionSnapshot(ctx context.Context, id, user, schema string, r *resolved, request model.CompletionContext) (*model.SchemaSnapshot, error) {
	snapshot, e := s.completions.SnapshotOrBuild(ctx, id, user+"\x00"+schema, func(run context.Context) (*model.SchemaSnapshot, error) {
		graph, err := s.SchemaGraph(run, id, user, schema, 300)
		if err != nil {
			return nil, err
		}
		value := completion.SnapshotFromGraph(graph)
		return &value, nil
	})
	if e != nil {
		return nil, e
	}
	if r.config.Engine != model.Mongodb {
		return snapshot, nil
	}
	collection := mongoCompletionCollection(request)
	if collection == nil {
		return snapshot, nil
	}
	var object *model.ObjectSnap
	for i := range snapshot.Objects {
		if snapshot.Objects[i].Name == *collection {
			object = &snapshot.Objects[i]
			break
		}
	}
	if object == nil {
		return snapshot, nil
	}
	fields, e := s.completions.FieldsOrBuild(ctx, id, user+"\x00"+r.config.CacheKey()+"\x00"+schema, *collection, func(run context.Context) ([]model.FieldSnap, error) {
		path := model.ParseNodePath("db:"+schema).Child("coll", *collection).ID()
		detail, err := s.ObjectDetail(run, id, user, path, false)
		if err != nil {
			return []model.FieldSnap{}, nil
		}
		return mongoCompletionFields(detail), nil
	})
	if e != nil {
		return nil, e
	}
	return &model.SchemaSnapshot{Databases: append([]string{}, snapshot.Databases...), Objects: []model.ObjectSnap{{Name: object.Name, Kind: object.Kind, Fields: fields}}, Routines: []model.RoutineSnap{}}, nil
}
func (s *Service) RefreshCompletionCache(ctx context.Context, id, user string) error {
	r, e := s.resolve(ctx, id, user, nil, "discover", false)
	if e != nil {
		return e
	}
	defer r.release()
	r.driver.InvalidateCompletionCache(ctx, r.config)
	s.completions.Invalidate(id)
	s.graphs.invalidatePrefix(id + "\x00")
	return nil
}
