//go:build darwin || linux

package orchestrator

// UntrustedTrustTarget observes the actual runner's captured home and effective
// scratch root. It performs no filesystem lookup/write and grants no execution
// capability. The unattended caller pre-trusts this exact parent before the
// existing no-tools sandboxed runner creates an owned child below it.
func (o *Orchestrator) UntrustedTrustTarget() (home, root string) {
	if o == nil || o.runner == nil {
		return "", ""
	}
	home = o.runner.options.Home
	root = o.runner.options.ScratchRoot
	if root == "" {
		root = UntrustedScratchRoot()
	}
	return home, root
}
