package designhall

import "unicode/utf8"

// Source store.rs opt_col uses try_get::<Option<String>>().ok().flatten().
// SQLx checks SQLite's runtime type before decoding UTF-8. database/sql's
// ordinary *string conversion would coerce BLOB/numbers and retain bad UTF-8.
// These scanners deliberately discard only optional projection decode errors;
// mandatory row fields keep their existing decoding and error behavior.
type nullableTextProjection struct{ value *string }

func (p *nullableTextProjection) Scan(src any) error {
	p.value = nil
	if v, ok := src.(string); ok && utf8.ValidString(v) {
		p.value = &v
	}
	return nil
}

// SQLx i64 is compatible with SQLite integer types, never TEXT/REAL/BLOB.
// Artifact head_seq falls back to None; project artifact_count defaults to0.
type nullableI64Projection struct{ value *int64 }

func (p *nullableI64Projection) Scan(src any) error {
	p.value = nil
	if v, ok := src.(int64); ok {
		p.value = &v
	}
	return nil
}
