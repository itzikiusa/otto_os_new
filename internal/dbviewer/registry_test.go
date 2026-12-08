package dbviewer

import (
	"otto/internal/dbdrivers/model"
	"testing"
)

// These sentinels only test registry admission and lookup; no operation has a
// fake success implementation and production composition supplies native drivers.
type registrySentinel struct {
	model.Driver
	engine model.Engine
}

func (d *registrySentinel) Engine() model.Engine { return d.engine }
func TestRegistryRequiresFiveDistinctKnownNonNilDrivers(t *testing.T) {
	engines := []model.Engine{model.Mysql, model.Redis, model.Mongodb, model.Clickhouse, model.Postgres}
	drivers := make([]model.Driver, 0, len(engines))
	for _, e := range engines {
		drivers = append(drivers, &registrySentinel{engine: e})
	}
	registry := mustValue(NewRegistry(drivers...))
	for i, e := range engines {
		d := mustValue(registry.Get(e))
		if d != drivers[i] {
			t.Fatal("driver replaced")
		}
	}
	for name, fixture := range map[string][]model.Driver{"empty": nil, "missing": drivers[:4], "duplicate": append(append([]model.Driver{}, drivers...), drivers[0]), "unknown": append(append([]model.Driver{}, drivers[:4]...), &registrySentinel{engine: "other"}), "nil": append(append([]model.Driver{}, drivers[:4]...), nil), "typednil": append(append([]model.Driver{}, drivers[:4]...), (*registrySentinel)(nil))} {
		t.Run(name, func(t *testing.T) {
			if _, e := NewRegistry(fixture...); e == nil {
				t.Fatal("invalid registry accepted")
			}
		})
	}
	if _, e := registry.Get("other"); e == nil {
		t.Fatal("unknown engine silently mapped")
	}
}
