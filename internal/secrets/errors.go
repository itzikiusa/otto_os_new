package secrets

import "errors"

var ErrConflict = errors.New("secret store conflict")
var ErrInvalid = errors.New("invalid secret store operation")

type storeError struct {
	kind   error
	detail string
}

func (e *storeError) Error() string { return e.detail }
func (e *storeError) Unwrap() error { return e.kind }
func conflict(detail string) error  { return &storeError{ErrConflict, detail} }
func invalid(detail string) error   { return &storeError{ErrInvalid, detail} }
