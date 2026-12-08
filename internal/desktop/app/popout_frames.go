package app

import (
	"context"

	"otto/internal/desktop/popouts"
	"otto/internal/desktop/windows"
)

// Popout initial_frame uses the same source windows::live_frame projection as
// registry/snipping windows. Leave Factory.Windows raw for native consumers;
// only this auxiliary-window caller needs a detached host's original geometry.
type popoutFrameSource struct {
	popouts.Native
	frame func(windows.Window) windows.Frame
}

func (s popoutFrameSource) Windows(ctx context.Context) ([]windows.Window, error) {
	live, err := s.Native.Windows(ctx)
	if err != nil {
		return nil, err
	}
	result := append([]windows.Window(nil), live...)
	if s.frame != nil {
		for i := range result {
			result[i].Frame = s.frame(result[i])
		}
	}
	return result, nil
}
