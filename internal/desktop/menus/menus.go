// Package menus preserves source native menu identifiers and lifecycle routing.
package menus

import (
	"context"
	"errors"
	"fmt"
)

type Item struct {
	ID, Label, Accelerator, Role string
	Separator                    bool
}
type Menu struct {
	Title string
	Items []Item
}

// Catalog returns a fresh value: native menus and tests cannot mutate the
// authoritative identifiers/accelerators for another window or future launch.
func Catalog() []Menu {
	return []Menu{
		{Title: "Otto", Items: []Item{{ID: "about", Label: "About Otto", Role: "about"}, {Separator: true}, {ID: "settings", Label: "Settings…", Accelerator: "Cmd+,"}, {Separator: true}, {ID: "hide", Label: "Hide Otto", Role: "hide", Accelerator: "Cmd+H"}, {ID: "quit", Label: "Quit Otto", Accelerator: "Cmd+Q"}}},
		{Title: "File", Items: []Item{{ID: "new-window", Label: "New Window", Accelerator: "Cmd+Shift+N"}, {Separator: true}, {ID: "new-session", Label: "New Session", Accelerator: "Cmd+T"}, {ID: "new-workspace", Label: "New Workspace…"}, {Separator: true}, {ID: "snip", Label: "Take Snip"}, {Separator: true}, {ID: "close-tab", Label: "Close Tab", Accelerator: "Cmd+W"}, {ID: "close-window", Label: "Close Window", Accelerator: "Cmd+Shift+W"}}},
		{Title: "Edit", Items: []Item{{ID: "undo", Label: "Undo", Role: "undo", Accelerator: "Cmd+Z"}, {ID: "redo", Label: "Redo", Role: "redo", Accelerator: "Cmd+Shift+Z"}, {Separator: true}, {ID: "cut", Label: "Cut", Role: "cut", Accelerator: "Cmd+X"}, {ID: "copy", Label: "Copy", Role: "copy", Accelerator: "Cmd+C"}, {ID: "paste", Label: "Paste", Role: "paste", Accelerator: "Cmd+V"}, {ID: "select-all", Label: "Select All", Accelerator: "Cmd+A"}}},
		{Title: "View", Items: []Item{{ID: "toggle-rail", Label: "Toggle Navigator", Accelerator: "Cmd+1"}, {ID: "toggle-panel", Label: "Toggle Right Panel", Accelerator: "Cmd+J"}, {Separator: true}, {ID: "zoom-in", Label: "Zoom In", Accelerator: "Cmd+="}, {ID: "zoom-out", Label: "Zoom Out", Accelerator: "Cmd+-"}, {ID: "zoom-reset", Label: "Actual Size", Accelerator: "Cmd+0"}, {Separator: true}, {ID: "fullscreen", Label: "Toggle Full Screen", Role: "fullscreen", Accelerator: "Cmd+Ctrl+F"}}},
		{Title: "Session", Items: []Item{{ID: "session-restart", Label: "Restart Session"}, {ID: "session-kill", Label: "End Session…"}}},
		{Title: "Window", Items: []Item{{ID: "minimize", Label: "Minimize", Role: "minimize", Accelerator: "Cmd+M"}, {ID: "maximize", Label: "Zoom", Role: "maximize"}}},
		{Title: "Help", Items: []Item{{ID: "walkthroughs", Label: "Otto Help"}}},
	}
}

type Host interface {
	NewWindow(context.Context) error
	CloseFocused(context.Context) error
	Quit(context.Context) error
	EmitFocused(context.Context, string) error
	Role(context.Context, string) error
}
type Router struct{ host Host }

func New(host Host) *Router { return &Router{host: host} }
func (r *Router) Dispatch(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.host == nil {
		return errors.New("native menu host unavailable")
	}
	switch id {
	case "new-window":
		return r.host.NewWindow(ctx)
	case "close-window":
		return r.host.CloseFocused(ctx)
	case "quit":
		return r.host.Quit(ctx)
	}
	for _, menu := range Catalog() {
		for _, item := range menu.Items {
			if !item.Separator && item.ID == id {
				if item.Role != "" {
					return r.host.Role(ctx, item.Role)
				}
				return r.host.EmitFocused(ctx, id)
			}
		}
	}
	return fmt.Errorf("unknown native menu identifier %q", id)
}
