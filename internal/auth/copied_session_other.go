//go:build !darwin && !linux

package auth

import "context"

// The selected inactive-copy reader requires the same Unix ownership/descriptor
// guarantees as the source migration path. Unsupported hosts never authorize it.
func ValidateCopiedInteractiveSession(context.Context, string, string, string, string) error {
	return unauthorized()
}
