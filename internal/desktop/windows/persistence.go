package windows

// Persistence abstracts loading and saving the window registry so installed
// Wails runs can inject ownership-gated windowcompat helpers while keeping
// direct path-based Load/Save unchanged for existing callers.
type Persistence interface {
	Load() Registry
	Save(Registry) error
}
