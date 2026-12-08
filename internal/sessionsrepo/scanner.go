package sessionsrepo

import "otto/internal/sessionmodel"

// Columns is the canonical ordered session projection. Query consumers pair it
// with ScanRow so strict enum, JSON and Chrono decoding stays in one place.
func Columns() string { return sessionmodel.Columns() }

// ScanRow decodes the canonical session projection using the repository's
// existing decoder. SQL no-row and scan errors are returned unchanged.
func ScanRow(row interface{ Scan(...any) error }) (Session, error) { return sessionmodel.ScanRow(row) }
