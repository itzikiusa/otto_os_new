package brokers

import (
	"context"
	"testing"

	"otto/internal/brokersrepo"
)

func TestServiceLagAlertOpsValidationEnrichmentAndScopedDelete(t *testing.T) {
	svc, user, store := brokerServiceFixtureStore(t)
	ctx := context.Background()
	if _, err := svc.ListLagAlerts(ctx, "missing", nil); err == nil || err.Error() != "internal: ops repo not initialised" {
		t.Fatal(err)
	}
	if _, err := svc.CreateLagAlert(ctx, "missing", NewLagAlertReq{Threshold: 0}); err == nil || err.Error() != "invalid: threshold must be > 0" {
		t.Fatal(err)
	}
	svc.options.Ops = brokersrepo.NewOps(store)
	first, second := serviceCluster(t, svc, user, "127.0.0.1:1"), serviceCluster(t, svc, user, "127.0.0.1:2")
	alert, err := svc.CreateLagAlert(ctx, second.ID, NewLagAlertReq{Topic: "topic", GroupName: "group", Threshold: 1000})
	if err != nil || !alert.Enabled || alert.BreachLag != nil {
		t.Fatal(alert, err)
	}
	if err = svc.DeleteLagAlertForCluster(ctx, first.ID, alert.ID); err == nil {
		t.Fatal("URL cluster scope deleted another cluster alert")
	}
	if _, err = svc.options.Ops.GetAlert(ctx, alert.ID); err != nil {
		t.Fatal("other cluster's alert did not survive", err)
	}
	alerts, err := svc.ListLagAlerts(ctx, second.ID, map[string]int64{"group:topic": 1000})
	if err != nil || len(alerts) != 1 || alerts[0].BreachLag == nil || *alerts[0].BreachLag != 1000 {
		t.Fatal(alerts, err)
	}
	if _, err = store.Writer.ExecContext(ctx, "UPDATE broker_lag_alerts SET enabled=0 WHERE id=?", alert.ID); err != nil {
		t.Fatal(err)
	}
	alerts, err = svc.ListLagAlerts(ctx, second.ID, map[string]int64{"group:topic": 2000})
	if err != nil || alerts[0].BreachLag != nil {
		t.Fatal(alerts, err)
	}
	if err = svc.DeleteLagAlertForCluster(ctx, second.ID, alert.ID); err != nil {
		t.Fatal(err)
	}
	alerts, err = svc.ListLagAlerts(ctx, second.ID, nil)
	if err != nil || len(alerts) != 0 {
		t.Fatal(alerts, err)
	}
}
