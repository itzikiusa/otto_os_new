package dbviewer

import (
	"errors"
	"strings"
	"testing"

	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/redis"
)

func TestStrictFullRegistryAndReducedEditionRegistry(t *testing.T) {
	red, err := redis.New()
	if err != nil {
		t.Fatalf("redis.New failed: %v", err)
	}
	if _, err := NewRegistry(red); err == nil {
		t.Fatal("strict NewRegistry must reject partial (<5) driver sets")
	}

	reg, err := NewEditionRegistry(red)
	if err != nil {
		t.Fatalf("NewEditionRegistry(redis) failed: %v", err)
	}
	if _, err := reg.Get(model.Redis); err != nil {
		t.Fatalf("registered redis driver lookup failed: %v", err)
	}
	for _, missing := range []model.Engine{model.Postgres, model.Mysql, model.Mongodb, model.Clickhouse} {
		_, err := reg.Get(missing)
		var ce core.Error
		if !errors.As(err, &ce) || ce.Kind != core.Invalid || !strings.Contains(ce.Detail, "not installed in this edition") {
			t.Fatalf("missing engine %s: got %v, want core.Invalid not installed in this edition", missing, err)
		}
	}
}
