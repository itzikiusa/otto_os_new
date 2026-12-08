package spa

import "os"

// MaterializeProductWorker copies the executable selected by the current
// Product attestation into a caller-owned, empty private runtime directory.
// A replacement cannot switch the bytes that will be executed.
func (f *FirstPartyPluginUI) MaterializeProductWorker(destination string) bool {
	const maxProductExecutable = 16 << 20
	selection, ok := f.ResolveActive("product")
	if !ok || selection.Worker.Path == "" {
		return false
	}
	worker := selection.Worker
	raw, _, err := readCanonicalBoundedRegularStamped(worker.Path, maxProductExecutable, false)
	if err != nil || sha256HexBytes(raw) != worker.SHA256 {
		return false
	}
	current, ok := f.ResolveActive("product")
	if !ok || current != selection {
		return false
	}
	return os.WriteFile(destination, raw, 0500) == nil
}
