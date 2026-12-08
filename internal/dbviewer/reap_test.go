package dbviewer

import (
	"context"
	"otto/internal/dbdrivers/model"
	"reflect"
	"testing"
	"time"
)

type idleBoundary struct {
	*resolutionDriver
	seen *[]model.Engine
	ages *[]time.Duration
}

func (d *idleBoundary) EvictIdle(_ context.Context, age time.Duration) int {
	*d.seen = append(*d.seen, d.engine)
	*d.ages = append(*d.ages, age)
	return 1
}
func TestServiceIdleReaperUsesSourceOrderTTLAndSweepsDerivedGraphs(t *testing.T) {
	s, _, _, _ := resolutionFixture(t)
	var seen []model.Engine
	var ages []time.Duration
	for engine, old := range s.registry.drivers {
		s.registry.drivers[engine] = &idleBoundary{old.(*resolutionDriver), &seen, &ages}
	}
	now := time.Unix(1000, 0)
	s.graphs.now = func() time.Time { return now }
	s.graphs.put("expired", &model.SchemaGraph{})
	now = now.Add(121 * time.Second)
	if n := s.ReapIdleHandles(context.Background()); n != 5 {
		t.Fatal(n)
	}
	want := []model.Engine{model.Mysql, model.Postgres, model.Redis, model.Mongodb, model.Clickhouse}
	if !reflect.DeepEqual(seen, want) {
		t.Fatal(seen)
	}
	for _, age := range ages {
		if age != 30*time.Minute {
			t.Fatal(age)
		}
	}
	if len(s.graphs.entries) != 0 {
		t.Fatal("idle derived graph retained")
	}
	if s.ReapIdle() != 0 {
		t.Fatal("empty tunnel cache")
	}
}
