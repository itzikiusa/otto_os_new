package brokers

import (
	"context"

	"otto/internal/core"
)

func withServiceRegistry[T any](ctx context.Context, s *Service, id string, fn func(context.Context, *SchemaRegistry) (T, error)) (T, error) {
	return withServiceLease(ctx, s, id, func(ctx context.Context, g *connectionGeneration) (T, error) {
		if g.registry == nil {
			var zero T
			return zero, core.Error{Kind: core.Invalid, Detail: "no schema registry configured for this cluster"}
		}
		return fn(ctx, g.registry)
	})
}
func (s *Service) SchemaSubjects(ctx context.Context, id string) ([]SchemaSubject, error) {
	return withServiceRegistry(ctx, s, id, func(ctx context.Context, registry *SchemaRegistry) ([]SchemaSubject, error) {
		return registry.Subjects(ctx)
	})
}
func (s *Service) SchemaSubjectVersions(ctx context.Context, id, subject string) ([]SchemaVersion, error) {
	return withServiceRegistry(ctx, s, id, func(ctx context.Context, registry *SchemaRegistry) ([]SchemaVersion, error) {
		return registry.SubjectVersions(ctx, subject)
	})
}
func (s *Service) SchemaSubjectVersionDetail(ctx context.Context, id, subject, version string) (SchemaVersionDetail, error) {
	return withServiceRegistry(ctx, s, id, func(ctx context.Context, registry *SchemaRegistry) (SchemaVersionDetail, error) {
		return registry.SubjectVersionDetail(ctx, subject, version)
	})
}
func (s *Service) SchemaCheckCompatibility(ctx context.Context, id, subject string, req CompatCheckReq) (CompatCheckResp, error) {
	return withServiceRegistry(ctx, s, id, func(ctx context.Context, registry *SchemaRegistry) (CompatCheckResp, error) {
		return registry.CheckCompatibility(ctx, subject, req)
	})
}
