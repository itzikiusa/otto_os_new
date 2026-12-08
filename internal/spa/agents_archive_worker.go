package spa

import "os"

// MaterializeAgentsArchiveWorker installs the checked executable bytes into
// a fresh private execution directory. Check active selection again before use.
func (f *FirstPartyPluginUI) MaterializeAgentsArchiveWorker(destination string) bool {
	const maxBinary = 16 << 20
	selection, ok := f.ResolveActive("agents")
	if !ok || selection.Worker.Path == "" {
		return false
	}
	worker := selection.Worker
	raw, _, err := readCanonicalBoundedRegularStamped(worker.Path, maxBinary, false)
	if err != nil || sha256HexBytes(raw) != worker.SHA256 {
		return false
	}
	current, ok := f.ResolveActive("agents")
	if !ok || current != selection {
		return false
	}
	return os.WriteFile(destination, raw, 0500) == nil
}
