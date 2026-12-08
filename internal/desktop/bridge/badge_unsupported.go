//go:build !darwin || !cgo

package bridge

import "context"

type unavailableBadge struct{}

func NewNativeBadge() BadgeService                                   { return unavailableBadge{} }
func (unavailableBadge) SetBadgeCount(context.Context, uint32) error { return ErrUnavailable }
