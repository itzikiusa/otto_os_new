package contextengine

// UsesLibrary observes the actual shared materialization authority without
// reading files, resolving paths or changing provision/injection behavior.
func (e *Engine) UsesLibrary(library *Library) bool {
	return e != nil && library != nil && e.o.Library == library
}
