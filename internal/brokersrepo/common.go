// Package brokersrepo persists Kafka cluster configuration, operator workflows,
// and append-only write audit records. It never connects to a broker.
package brokersrepo

import (
	"database/sql"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
)

func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func timestamp(s string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(s)
	if e != nil {
		return v, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", s, e)}
	}
	return v, nil
}
func jsonText(v any) (string, error) {
	b, e := orderedjson.Marshal(v)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "encode broker detail: " + e.Error()}
	}
	return string(b), nil
}

type scanner interface{ Scan(...any) error }
