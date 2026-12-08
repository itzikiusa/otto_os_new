package popouts

import "otto/internal/desktop/windows"

// Persistence abstracts loading and remembering popout frames so installed
// Wails runs can inject ownership-gated windowcompat helpers while keeping
// direct path-based store functions unchanged for existing callers.
type Persistence interface {
	LoadFrame(route string) (windows.Frame, bool)
	Remember(route string, frame windows.Frame) error
}
