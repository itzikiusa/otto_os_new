package brokers

import (
	"context"

	"otto/internal/brokersrepo"
	"otto/internal/core"
)

func alertFromRow(row brokersrepo.LagAlertRow, currentLags map[string]int64) LagAlert {
	var breach *int64
	if lag, exists := currentLags[row.GroupName+":"+row.Topic]; exists && row.Enabled && lag >= row.Threshold {
		value := lag
		breach = &value
	}
	return LagAlert{ID: row.ID, ClusterID: row.ClusterID, Topic: row.Topic, GroupName: row.GroupName, Threshold: row.Threshold, Enabled: row.Enabled, CreatedAt: row.CreatedAt, BreachLag: breach}
}
func (s *Service) ListLagAlerts(parent context.Context, id string, currentLags map[string]int64) ([]LagAlert, error) {
	if s.options.Ops == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "ops repo not initialised"}
	}
	ctx, done, err := s.operation(parent)
	if err != nil {
		return nil, err
	}
	defer done()
	rows, err := s.options.Ops.ListAlerts(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]LagAlert, 0, len(rows))
	for _, row := range rows {
		out = append(out, alertFromRow(row, currentLags))
	}
	return out, nil
}
func (s *Service) CreateLagAlert(parent context.Context, id string, req NewLagAlertReq) (LagAlert, error) {
	if req.Threshold <= 0 {
		return LagAlert{}, core.Error{Kind: core.Invalid, Detail: "threshold must be > 0"}
	}
	if s.options.Ops == nil {
		return LagAlert{}, core.Error{Kind: core.Internal, Detail: "ops repo not initialised"}
	}
	ctx, done, err := s.operation(parent)
	if err != nil {
		return LagAlert{}, err
	}
	defer done()
	row, err := s.options.Ops.CreateAlert(ctx, brokersrepo.NewLagAlert{ClusterID: id, Topic: req.Topic, GroupName: req.GroupName, Threshold: req.Threshold})
	if err != nil {
		return LagAlert{}, err
	}
	return alertFromRow(row, nil), nil
}

// DeleteLagAlert retains the source service API for trusted internal callers.
// The HTTP boundary must use DeleteLagAlertForCluster after URL authorization.
func (s *Service) DeleteLagAlert(parent context.Context, alertID string) error {
	if s.options.Ops == nil {
		return core.Error{Kind: core.Internal, Detail: "ops repo not initialised"}
	}
	ctx, done, err := s.operation(parent)
	if err != nil {
		return err
	}
	defer done()
	return s.options.Ops.DeleteAlert(ctx, alertID)
}
func (s *Service) DeleteLagAlertForCluster(parent context.Context, clusterID, alertID string) error {
	if s.options.Ops == nil {
		return core.Error{Kind: core.Internal, Detail: "ops repo not initialised"}
	}
	ctx, done, err := s.operation(parent)
	if err != nil {
		return err
	}
	defer done()
	return s.options.Ops.DeleteAlertForCluster(ctx, clusterID, alertID)
}
