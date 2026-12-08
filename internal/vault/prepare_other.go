//go:build !darwin && !linux

package vault

import (
	"context"
	"otto/internal/core"
)

func (p *preparation) file(context.Context, string, string) (PreparedNote, error) {
	return PreparedNote{}, core.Error{Kind: core.Internal, Detail: "guarded note preparation is unsupported on this platform"}
}
