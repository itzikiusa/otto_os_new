package windows

import (
	"context"
	"errors"
	"fmt"
)

// SnipNative extends ordinary registry creation with safe document-start route
// metadata. It must create a real window, then honor the source focus request.
type SnipNative interface {
	CreateSnip(context.Context, Frame, string) error
	Focus(context.Context, string) error
}

func validSnipID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, b := range []byte(id) {
		if !(b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9') {
			return false
		}
	}
	return true
}
func (c *Controller) CreateSnipWindow(ctx context.Context, id string) error {
	if !validSnipID(id) {
		return errors.New("invalid snip id")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.quitting.Load() || c.stopped.Load() {
		return errors.New("desktop window owner is closing")
	}
	native, ok := c.native.(SnipNative)
	if !ok || c.native == nil {
		return errors.New("native snip window factory unavailable")
	}
	live, err := c.native.Windows(ctx)
	if err != nil {
		return err
	}
	// Source create_snip_window uses live_frame, which selects a detached pane
	// host's saved original geometry before consulting its current native frame.
	frame := Frame{X: 120, Y: 120, W: 1160, H: 800}
	found := false
	for _, window := range live {
		if window.Focused && IsRegistry(window.Label) {
			frame = c.frame(window)
			found = true
			break
		}
	}
	if !found {
		for _, window := range live {
			if window.Label == "main" {
				frame = c.frame(window)
				break
			}
		}
	}
	next := max(2, c.registry.NextID)
	c.registry.NextID = next + 1
	frame.Label = fmt.Sprintf("w%d", next)
	frame.X += 48
	frame.Y += 48
	frame.W = min(frame.W, 1160)
	frame.H = min(frame.H, 820)
	frame.Fullscreen = false
	monitors, _ := c.native.Monitors(ctx)
	Clamp(&frame, monitors)
	Fit(&frame, monitors)
	if err := native.CreateSnip(ctx, frame, id); err != nil {
		return fmt.Errorf("could not create snip window: %w", err)
	}
	c.registry.Windows = append(c.registry.Windows, frame)
	// Source persistence and postbuild set_focus are best effort; neither turns
	// an already created real editor into a failed/missing native object.
	_ = c.persist()
	_ = native.Focus(ctx, frame.Label)
	return nil
}
func (f *Factory) CreateSnip(ctx context.Context, frame Frame, id string) error {
	if !validSnipID(id) {
		return errors.New("invalid snip id")
	}
	_, err := f.platform.execute(ctx, "create-snip", struct {
		Frame
		SnipID string `json:"snipID"`
	}{frame, id})
	return err
}
