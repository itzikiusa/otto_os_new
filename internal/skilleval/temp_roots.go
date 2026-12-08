package skilleval

import "otto/internal/transcript"

func (r *Runtime) standardTempDir() string {
	if r.o.TempRoots != nil {
		return r.o.TempRoots.Standard
	}
	return r.o.TempDir
}
func (r *Runtime) outputTempDir() string {
	if r.o.TempRoots != nil {
		return r.o.TempRoots.UTF8
	}
	return r.o.TempDir
}
func (r *Runtime) managedPath(id, stage string) string {
	return transcript.JoinPath(r.standardTempDir(), "otto-skilleval", id, stage)
}
func (r *Runtime) outputPath(id string, iter uint32, slot string) string {
	return outputPath(r.outputTempDir(), id, iter, slot)
}
