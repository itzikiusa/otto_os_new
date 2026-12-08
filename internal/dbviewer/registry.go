package dbviewer

import (
	"fmt"
	"reflect"

	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

// Registry has no implicit engine implementation or fallback. Production
// full composition constructs the five native drivers and passes each explicitly.
type Registry struct {
	drivers        map[model.Engine]model.Driver
	reducedEdition bool
}

func isKnownEngine(e model.Engine) bool {
	switch e {
	case model.Mysql, model.Redis, model.Mongodb, model.Clickhouse, model.Postgres:
		return true
	default:
		return false
	}
}

func newRegistryBase(drivers ...model.Driver) (*Registry, error) {
	r := &Registry{drivers: map[model.Engine]model.Driver{}}
	for _, d := range drivers {
		if d == nil || reflect.ValueOf(d).Kind() == reflect.Pointer && reflect.ValueOf(d).IsNil() {
			return nil, core.Error{Kind: core.Invalid, Detail: "database driver is required"}
		}
		e := d.Engine()
		if !isKnownEngine(e) {
			return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown database engine %q", e)}
		}
		if _, exists := r.drivers[e]; exists {
			return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("duplicate database driver %s", e)}
		}
		r.drivers[e] = d
	}
	return r, nil
}

// NewRegistry enforces the full five-driver edition contract.
func NewRegistry(drivers ...model.Driver) (*Registry, error) {
	r, err := newRegistryBase(drivers...)
	if err != nil {
		return nil, err
	}
	for _, e := range []model.Engine{model.Mysql, model.Redis, model.Mongodb, model.Clickhouse, model.Postgres} {
		if r.drivers[e] == nil {
			return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("missing database driver %s", e)}
		}
	}
	return r, nil
}

// NewEditionRegistry builds a reduced-edition registry containing only the
// explicitly linked drivers (at least one required). Excluded recognized engines
// are omitted from the map so shutdown/close never touch stub drivers and Get
// returns an explicit not-installed error on every route.
func NewEditionRegistry(drivers ...model.Driver) (*Registry, error) {
	r, err := newRegistryBase(drivers...)
	if err != nil {
		return nil, err
	}
	if len(r.drivers) == 0 {
		return nil, core.Error{Kind: core.Invalid, Detail: "at least one database driver is required"}
	}
	r.reducedEdition = true
	return r, nil
}

func (r *Registry) Get(engine model.Engine) (model.Driver, error) {
	if r != nil {
		if d, ok := r.drivers[engine]; ok {
			return d, nil
		}
	}
	if isKnownEngine(engine) {
		return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("database driver %s is not installed in this edition", engine)}
	}
	return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown database engine %q", engine)}
}
