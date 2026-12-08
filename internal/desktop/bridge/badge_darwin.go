//go:build darwin && cgo

package bridge

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa
int otto_bridge_set_badge(unsigned int count);
*/
import "C"

import "context"

type nativeBadge struct{}

func NewNativeBadge() BadgeService { return nativeBadge{} }
func (nativeBadge) SetBadgeCount(ctx context.Context, count uint32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if C.otto_bridge_set_badge(C.uint(count)) == 0 {
		return ErrUnavailable
	}
	return nil
}
